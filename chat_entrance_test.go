package main

import (
	"context"
	"testing"
	"time"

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
func entrances(c *ChatSessionController) (ids []string, delays []time.Duration) {
	for _, it := range c.Items() {
		if d, ok := c.claimEntranceDelay(it.ID); ok {
			ids = append(ids, it.ID)
			delays = append(delays, d)
		}
	}
	return ids, delays
}

// A first open without a cache rises newest first: the last eight turns, the newest at once and
// each older one 50 ms after the one below it. Older turns, and every turn a second time, stay still.
func TestFirstLoadEntrancesNewestFirst(t *testing.T) {
	c := openFixtureChat(t, newChatOpenFixture(30), nil)
	items := c.Items()
	ids, delays := entrances(c)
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
	}
	if again, _ := entrances(c); len(again) != 0 {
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
	if ids, _ := entrances(again); len(ids) != 0 {
		t.Fatalf("a cached chat replayed %d entrances", len(ids))
	}
}

// Turns that arrive later rise in reading order while the reader follows the conversation, and stay
// still while the reader is scrolled up reading older turns.
func TestNewTurnRisesOnlyWhenFollowing(t *testing.T) {
	f := newChatOpenFixture(30)
	c := openFixtureChat(t, f, nil)
	entrances(c) // the first load's

	f.grow(2)
	if err := c.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	ids, delays := entrances(c)
	if len(ids) == 0 {
		t.Fatal("arriving turns did not rise")
	}
	for i, d := range delays {
		if want := time.Duration(i) * chatEntranceStagger; d != want {
			t.Fatalf("arriving turn %d starts after %v, want %v", i, d, want)
		}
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
	if ids, _ := entrances(c); len(ids) != 0 {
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
