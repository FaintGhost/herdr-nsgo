package main

import (
	"context"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func openFixtureChat(t *testing.T, f *chatOpenFixture, store *SnapshotStore) *ChatSessionController {
	t.Helper()
	r := NewTranscriptResolver()
	if store != nil {
		r.SetSnapshotStore(store)
	}
	r.SetHome("vps", "", "/home/dev")
	ctrl := NewChatSessionController(nil, f.key, f.backend, r, func() string { return "" })
	t.Cleanup(ctrl.Close)
	if store != nil {
		ctrl.SeedFromSnapshot(store, nil)
	}
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	return ctrl
}

// entrances claims every item's planned entrance, in list order.
func entrances(c *ChatSessionController) (ids []string, delays []time.Duration, arrivals []bool) {
	for _, it := range c.Items() {
		if e, ok := c.claimTurnEntrance(it.ID); ok {
			ids = append(ids, it.ID)
			delays = append(delays, e.Delay)
			arrivals = append(arrivals, e.Arrival)
		}
	}
	return ids, delays, arrivals
}

// A first open without a cache rises newest first: the last eight turns, the newest at once and
// each older one 50 ms after the one below it. Older turns, and every turn a second time, stay still.
func TestFirstLoadEntrancesNewestFirst(t *testing.T) {
	c := openFixtureChat(t, newChatOpenFixture(30), nil)
	items := c.Items()
	ids, delays, arrivals := entrances(c)
	if len(ids) != chatEntranceMax {
		t.Fatalf("%d of %d turns rise, want the newest %d", len(ids), len(items), chatEntranceMax)
	}
	if last := items[len(items)-1].ID; ids[len(ids)-1] != last {
		t.Fatalf("the rising turns end at %q, want the newest %q", ids[len(ids)-1], last)
	}
	for i, d := range delays {
		if want := time.Duration(len(delays)-1-i) * chatEntranceStagger; d != want {
			t.Fatalf("turn %d of the rising ones starts after %v, want %v", i, d, want)
		}
		if arrivals[i] {
			t.Fatalf("turn %d of a first load is marked as arriving: it rises, it is not revealed", i)
		}
	}
	if again, _, _ := entrances(c); len(again) != 0 {
		t.Fatalf("turns rose twice: %v", again)
	}
}

// A reopened chat shows its cached turns as they were.
func TestSnapshotRestoreHasNoEntrance(t *testing.T) {
	f := newChatOpenFixture(30)
	store := NewSnapshotStore(nil)
	openFixtureChat(t, f, store).Close()
	waitFor(t, func() bool { _, ok := store.LoadChat(f.key); return ok })

	again := openFixtureChat(t, f, store)
	if ids, _, _ := entrances(again); len(ids) != 0 {
		t.Fatalf("a cached chat replayed %d entrances", len(ids))
	}
}

// Turns that arrive later rise in reading order while the reader follows the conversation, and stay
// still while the reader is scrolled up reading older turns.
func TestNewTurnRisesOnlyWhenFollowing(t *testing.T) {
	f := newChatOpenFixture(30)
	c := openFixtureChat(t, f, nil)
	entrances(c) // the first load's
	if c.takeGlideToEnd() {
		t.Fatal("a first load glides the list; only arrivals do")
	}

	f.grow(2)
	if err := c.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	ids, delays, arrivals := entrances(c)
	if len(ids) == 0 {
		t.Fatal("arriving turns did not rise")
	}
	for i, d := range delays {
		if want := time.Duration(i) * chatEntranceStagger; d != want {
			t.Fatalf("arriving turn %d starts after %v, want %v", i, d, want)
		}
		if !arrivals[i] {
			t.Fatalf("arriving turn %d is not marked as arriving: it would rise instead of being revealed", i)
		}
	}
	if !c.takeGlideToEnd() || c.takeGlideToEnd() {
		t.Fatal("arrivals glide the next scroll to the end once")
	}
	for _, id := range ids {
		for _, it := range c.Items() {
			if it.ID == id && it.Role == RoleUser {
				t.Fatalf("user turn %q rose: the user's own messages rise when sent", id)
			}
		}
	}

	c.readerScrolling = true // the reader is scrolling through older turns
	f.grow(2)
	if err := c.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ids, _, _ := entrances(c); len(ids) != 0 {
		t.Fatalf("turns rose under a reader scrolled up: %v", ids)
	}
}

// Reader state belongs to the UI thread: a refresh on its own goroutine plans entrances without
// reading it, and whether a planned turn rises is decided when the UI mounts it.
func TestEntrancePlanningLeavesReaderStateToTheUIThread(t *testing.T) {
	f := newChatOpenFixture(30)
	var c *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		r := NewTranscriptResolver()
		r.SetHome("vps", "", "/home/dev")
		c = NewChatSessionController(cx, f.key, f.backend, r, func() string { return "" })
		return core.View{}
	})
	t.Cleanup(c.Close)
	if err := c.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 10; i++ {
			f.grow(1)
			_ = c.RefreshSync(context.Background())
		}
	}()
	for i := 0; ; i++ {
		select {
		case <-done:
			h.Settle()
			return
		default:
		}
		c.readerScrolling = i%2 == 0
		c.scrolledUp.Set(i%2 == 1)
		h.Settle()
	}
}

// In the chat, a turn arriving while the reader follows is revealed: a veil of the background
// covers it, slides off downward, and is gone once it has. A first load's turns rise instead.
func TestArrivingTurnIsRevealedTopToBottom(t *testing.T) {
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	path := "/Users/dev/.claude/projects/-Volumes-ExternalSSD-workspace-herdr-nsgo/sess-1.jsonl"
	lines := realisticClaudeTranscript(12)
	var fb *fakeTranscriptBackend
	var u *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		snaps := a.instances.Get()
		for i := range snaps {
			if snaps[i].InstanceID == "mac" {
				snaps[i].Terminals[0].Foreground = &hc.Foreground{PID: 34488, Name: "2.1.330", Cwd: "/Volumes/ExternalSSD/workspace/herdr-nsgo", Argv: []string{"claude"}}
			}
		}
		a.SeedSnapshots(snaps)
		fb = &fakeTranscriptBackend{
			terms: map[TermKey]AggregatedTerminal{key: {Key: key, Terminal: snaps[1].Terminals[0]}},
			files: map[string][]string{
				"::/Users/dev/.claude/sessions/34488.json": {`{"pid":34488,"sessionId":"sess-1","cwd":"/Volumes/ExternalSSD/workspace/herdr-nsgo"}`},
				"::" + path: append([]string(nil), lines...),
			},
		}
		a.transcriptResolver.SetHome("mac", "", "/Users/dev")
		a.SetTranscriptBackend(fb)
		root, ctrl := rootWithController(cx, a)
		u = ctrl
		return root
	}, nsgotest.Size(390, 844), nsgotest.ManualFrames())
	h.Advance(time.Second)
	h.Press("id:session-row-mac::t1")
	if err := u.activeChat.Get().RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.Advance(2 * time.Second)
	if n := len(h.Query("id:/^chat-reveal-/")); n != 0 {
		t.Fatalf("a first load revealed %d turns, want them rising", n)
	}

	fb.mu.Lock()
	fb.files["::"+path] = append(fb.files["::"+path], `{"type":"assistant","uuid":"late-1","message":{"id":"late","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"刚到的一条回复"}]}}`)
	fb.mu.Unlock()
	if err := u.activeChat.Get().RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.Settle()
	items := u.activeChat.Get().Items()
	id := items[len(items)-1].ID
	veil := h.Find("id:chat-reveal-" + id)
	if y := h.Animated("id:chat-reveal-" + id).Transform.TranslateY; y > 0 {
		t.Fatalf("the veil starts %v pt down, want it covering the turn", y)
	}
	if veil.Frame.Size.Height <= 0 {
		t.Fatal("the veil has no height")
	}
	h.Advance(2 * time.Second)
	if n := len(h.Query("id:chat-reveal-" + id)); n != 0 {
		t.Fatal("the veil is still there after the reveal")
	}
	h.Find("text:/刚到的一条回复/")
}
