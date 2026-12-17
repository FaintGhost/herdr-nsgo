package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// TestChatOpenMeetsTargetWeakLinkA holds the design's target on the A cross-border
// profile: a reopened chat shows its newest turn within 1.5 s, and so does a cold open.
func TestChatOpenMeetsTargetWeakLinkA(t *testing.T) {
	if testing.Short() {
		t.Skip("weak-link measurement sleeps for real")
	}
	cold, warm := runChatOpenScenarios(t, weakLinkA)
	t.Logf("A cold: %s", cold)
	t.Logf("A warm: %s", warm)
	if warm.Snapshot <= 0 || warm.Snapshot > 100*time.Millisecond {
		t.Errorf("reopen: cached turns took %v to show, want ≤100ms", warm.Snapshot)
	}
	if warm.Fresh > 1500*time.Millisecond {
		t.Errorf("reopen: newest turn after %v, want ≤1.5s", warm.Fresh)
	}
	// A reopen carries the new lines plus the re-read last line and the session check (a few KB).
	if limit := int64(warm.NewBytes) + 24*1024; warm.BytesDown > limit {
		t.Errorf("reopen downloaded %.1f KB for %.1f KB of new lines", float64(warm.BytesDown)/1024, float64(warm.NewBytes)/1024)
	}
	if cold.Fresh > 1500*time.Millisecond {
		t.Errorf("cold open: newest turn after %v, want ≤1.5s", cold.Fresh)
	}
}

func TestInitialWindowByteBudget(t *testing.T) {
	f := newChatOpenFixture(120)
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	ctrl := NewChatSessionController(nil, f.key, f.backend, r, func() string { return "" })
	defer ctrl.Close()
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	maxLimit := 0
	for _, p := range f.backend.fileReads {
		if p.Path == f.path && p.Limit > maxLimit {
			maxLimit = p.Limit
		}
	}
	if maxLimit > 40 {
		t.Fatalf("first open read %d transcript lines at once, want at most 40", maxLimit)
	}
	if n := len(ctrl.Items()); n < 10 {
		t.Fatalf("first screen shows %d items, want at least 10", n)
	}
}

func TestInitialWindowWidensWhenTailHasFewTurns(t *testing.T) {
	f := newChatOpenFixture(30)
	// The newest 50 lines are bookkeeping that shows nothing in the conversation.
	for i := 0; i < 50; i++ {
		f.lines = append(f.lines, fmt.Sprintf(`{"type":"file-history-snapshot","messageId":"fh%d","snapshot":{"trackedFileBackups":{}}}`, i))
	}
	f.backend.files["::"+f.path] = f.lines
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	ctrl := NewChatSessionController(nil, f.key, f.backend, r, func() string { return "" })
	defer ctrl.Close()
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(ctrl.Items()); n < 10 {
		t.Fatalf("a tail of bookkeeping lines left %d items on screen, want the read widened to at least 10", n)
	}
}

// Claude writes hundreds of data-flow-records in a row while a subagent works (kr/t5n: 282 of its last
// 400 lines). The first read keeps widening past such a run until the turns before it show.
func TestInitialWindowWidensPastLongBookkeepingRun(t *testing.T) {
	f := newChatOpenFixture(30)
	for i := 0; i < 300; i++ {
		f.lines = append(f.lines, fmt.Sprintf(`{"type":"data-flow-records","records":[{"id":"r%d"}]}`, i))
	}
	f.backend.files["::"+f.path] = f.lines
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	ctrl := NewChatSessionController(nil, f.key, f.backend, r, func() string { return "" })
	defer ctrl.Close()
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(ctrl.Items()); n < chatMinInitialItems {
		t.Fatalf("300 bookkeeping lines at the tail left %d items on screen, want at least %d", n, chatMinInitialItems)
	}
}

// failWideReads fails every read wider than the first windows while fail is set, as a link that
// drops or swaps routes in the middle of the first open would.
type failWideReads struct {
	*fakeTranscriptBackend
	fail atomic.Bool
}

func (b *failWideReads) FileRead(ctx context.Context, id string, p hc.FileReadParams) (hc.FileReadResult, error) {
	if b.fail.Load() && p.Limit > 72 {
		return hc.FileReadResult{}, errors.New("connection lost: link closed")
	}
	return b.fakeTranscriptBackend.FileRead(ctx, id, p)
}

// A first open whose widening was cut short shows only bookkeeping; later refreshes reach back until
// the turns before it show, instead of following the tail of an empty window for good.
func TestSparseWindowFillsOnLaterRefreshes(t *testing.T) {
	f := newChatOpenFixture(30)
	for i := 0; i < 300; i++ {
		f.lines = append(f.lines, fmt.Sprintf(`{"type":"data-flow-records","records":[{"id":"r%d"}]}`, i))
	}
	f.backend.files["::"+f.path] = f.lines
	be := &failWideReads{fakeTranscriptBackend: f.backend}
	be.fail.Store(true)
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	ctrl := NewChatSessionController(nil, f.key, be, r, func() string { return "" })
	defer ctrl.Close()
	_ = ctrl.RefreshSync(context.Background())
	if n := len(ctrl.Items()); n != 0 {
		t.Fatalf("the cut-short first open shows %d items, want the empty window this test starts from", n)
	}
	be.fail.Store(false)
	for i := 0; i < 4 && len(ctrl.Items()) < chatMinInitialItems; i++ {
		if err := ctrl.RefreshSync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(ctrl.Items()); n < chatMinInitialItems {
		t.Fatalf("after 4 refreshes the window shows %d items, want at least %d", n, chatMinInitialItems)
	}
}

func TestReopenSwitchesWhenPaneSessionChanged(t *testing.T) {
	f := newChatOpenFixture(40)
	store := NewSnapshotStore(nil)
	r := NewTranscriptResolver()
	r.SetSnapshotStore(store)
	r.SetHome("vps", "", "/home/dev")
	first := NewChatSessionController(nil, f.key, f.backend, r, func() string { return "" })
	first.SeedFromSnapshot(store, nil)
	if err := first.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	first.Close()
	waitFor(t, func() bool { _, ok := store.LoadChat(f.key); return ok })

	// The pane now runs another session (claude --resume other): its pid file says so.
	otherPath := "/home/dev/.claude/projects/-home-dev-app/sess-other.jsonl"
	f.backend.mu.Lock()
	f.backend.files["::/home/dev/.claude/sessions/4242.json"] = []string{`{"pid":4242,"sessionId":"sess-other","cwd":"/home/dev/app"}`}
	f.backend.files["::"+otherPath] = []string{
		`{"type":"assistant","uuid":"o1","message":{"id":"om1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"the other session"}]}}`,
	}
	f.backend.mu.Unlock()

	again := NewChatSessionController(nil, f.key, f.backend, r, func() string { return "" })
	defer again.Close()
	again.SeedFromSnapshot(store, nil)
	if err := again.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !itemsContain(again.Items(), "the other session") || itemsContain(again.Items(), "Step 40 is done.") {
		t.Fatalf("reopen kept the old session's turns: %d items, last %q", len(again.Items()), again.Items()[len(again.Items())-1].Text)
	}
}

// slowBackend answers every read after a delay, like a slow link.
type slowBackend struct {
	*fakeTranscriptBackend
	delay time.Duration
}

func (b *slowBackend) FileRead(ctx context.Context, id string, p hc.FileReadParams) (hc.FileReadResult, error) {
	time.Sleep(b.delay)
	return b.fakeTranscriptBackend.FileRead(ctx, id, p)
}

func TestSingleRefreshInFlight(t *testing.T) {
	f := newChatOpenFixture(20)
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	be := &slowBackend{fakeTranscriptBackend: f.backend, delay: 80 * time.Millisecond}
	ctrl := NewChatSessionController(nil, f.key, be, r, func() string { return "" })
	defer ctrl.Close()
	// Polls on a slow link must not pile up: further refreshes while one runs are dropped.
	for range 5 {
		ctrl.RefreshAsync()
	}
	waitFor(t, func() bool { return itemsContain(ctrl.Items(), f.lastMsg) })
	time.Sleep(600 * time.Millisecond) // let any queued refresh run
	transcriptReads := 0
	f.backend.mu.Lock()
	for _, p := range f.backend.fileReads {
		if p.Path == f.path {
			transcriptReads++
		}
	}
	f.backend.mu.Unlock()
	// One open: a line-count probe and the tail window. Queued refreshes would tail again.
	if transcriptReads > 2 {
		t.Fatalf("5 refresh requests read the transcript %d times, want one refresh (2 reads)", transcriptReads)
	}
}

func TestSnapshotRawLinesStayWithinByteBudget(t *testing.T) {
	f := newChatOpenFixture(30)
	big := `{"type":"user","uuid":"big%d","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"x","content":"` + strings.Repeat("y", 200*1024) + `"}]}}`
	for i := 0; i < 3; i++ {
		f.lines = append(f.lines, fmt.Sprintf(big, i))
	}
	f.lines = append(f.lines, `{"type":"assistant","uuid":"last","message":{"id":"ml","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"done"}]}}`)
	f.backend.files["::"+f.path] = f.lines
	store := NewSnapshotStore(nil)
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	ctrl := NewChatSessionController(nil, f.key, f.backend, r, func() string { return "" })
	ctrl.SeedFromSnapshot(store, nil)
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctrl.Close()
	var snap ChatSnapshot
	waitFor(t, func() bool { s, ok := store.LoadChat(f.key); snap = s; return ok })
	total := 0
	for _, l := range snap.RawLines {
		total += len(l)
	}
	if total > chatSnapshotRawBytes {
		t.Fatalf("snapshot keeps %d KB of raw lines, want ≤ %d KB", total/1024, chatSnapshotRawBytes/1024)
	}
	if len(snap.RawLines) > 0 && snap.LastLine != snap.FirstLine+len(snap.RawLines)-1 {
		t.Fatalf("raw window %d..%d does not match %d lines", snap.FirstLine, snap.LastLine, len(snap.RawLines))
	}
}

// holdWideReads blocks transcript reads wider than the first window until released.
type holdWideReads struct {
	*fakeTranscriptBackend
	path    string
	release chan struct{}
}

func (b *holdWideReads) FileRead(ctx context.Context, id string, p hc.FileReadParams) (hc.FileReadResult, error) {
	if p.Path == b.path && p.Limit > chatInitialTailLines {
		select {
		case <-b.release:
		case <-ctx.Done():
			return hc.FileReadResult{}, ctx.Err()
		}
	}
	return b.fakeTranscriptBackend.FileRead(ctx, id, p)
}

func TestFirstWindowShowsBeforeWidening(t *testing.T) {
	f := newChatOpenFixture(30)
	for i := 0; i < 50; i++ { // a tail of bookkeeping lines: the first window holds few turns
		f.lines = append(f.lines, fmt.Sprintf(`{"type":"file-history-snapshot","messageId":"fh%d","snapshot":{}}`, i))
	}
	f.lines = append(f.lines, `{"type":"assistant","uuid":"newest","message":{"id":"mn","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"the newest turn"}]}}`)
	f.backend.files["::"+f.path] = f.lines
	be := &holdWideReads{fakeTranscriptBackend: f.backend, path: f.path, release: make(chan struct{})}
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	ctrl := NewChatSessionController(nil, f.key, be, r, func() string { return "" })
	defer ctrl.Close()
	done := make(chan error, 1)
	go func() { done <- ctrl.RefreshSync(context.Background()) }()
	waitFor(t, func() bool { return itemsContain(ctrl.Items(), "the newest turn") })
	close(be.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := len(ctrl.Items()); n < chatMinInitialItems {
		t.Fatalf("after widening %d items, want at least %d", n, chatMinInitialItems)
	}
}
