package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Every turn already read is a scroll away: a long chat builds only the turns near the viewport,
// and reading back reaches the first one with no button to press.
func TestChatScrollingUpReachesTheFirstTurn(t *testing.T) {
	var ctrl *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		term := AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: "t1"}}
		ctrl = NewChatSessionController(cx, term.Key, nil, nil, nil)
		for i := range 120 {
			id := fmt.Sprintf("turn-%d", i)
			ctrl.parsedItems = append(ctrl.parsedItems, ChatTurnItem{ID: id, Role: RoleUser, Text: id})
		}
		ctrl.rebuildMergedLocked()
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return term }, nil)
	}, nsgotest.Size(390, 600))
	h.Advance(time.Second)
	if !h.Exists("id:chat-user-turn-119") || h.Exists("id:chat-user-turn-60") {
		t.Fatal("the chat did not open at its latest turn with only the turns near it built")
	}
	if h.Exists("id:chat-load-older-btn") {
		t.Fatal("turns already read wait behind a button")
	}
	for range 40 {
		if h.Exists("id:chat-user-turn-0") {
			break
		}
		h.Scroll("id:chat-transcript-scroll", -2000)
		h.Advance(100 * time.Millisecond)
	}
	if !h.Exists("id:chat-user-turn-0") {
		t.Fatal("scrolling up never reached the first turn")
	}
	if h.Exists("id:chat-user-turn-119") {
		t.Fatal("the latest turn stayed built at the top of the chat")
	}
}

// Reading back to the first turn read so far fetches older lines of the transcript on its own, and
// the turn the reader reached stays where it was on screen.
func TestChatScrollingUpLoadsOlderLines(t *testing.T) {
	f := newChatOpenFixture(200)
	var ctrl *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		r := NewTranscriptResolver()
		r.SetHome("vps", "", "/home/dev")
		ctrl = NewChatSessionController(cx, f.key, f.backend, r, func() string { return "" })
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return f.backend.terms[f.key] }, nil)
	}, nsgotest.Size(390, 600))
	t.Cleanup(ctrl.Close)
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.Advance(time.Second)
	if !ctrl.HasOlder() {
		t.Fatal("the fixture opened with its whole transcript; the test needs older lines")
	}
	first := len(ctrl.Items())
	firstID := ctrl.Items()[0].ID
	h.Advance(time.Second)
	if len(ctrl.Items()) != first {
		t.Fatal("older lines loaded before the reader scrolled; a slow network pays for them at once")
	}
	// The reader drags back until the first turn read is on screen.
	for range 60 {
		if len(ctrl.Items()) > first {
			break
		}
		h.Scroll("id:chat-transcript-scroll", -400)
		h.Advance(100 * time.Millisecond)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(ctrl.Items()) <= first && time.Now().Before(deadline) {
		h.Advance(50 * time.Millisecond)
	}
	if len(ctrl.Items()) <= first {
		t.Fatal("reaching the top did not load older lines")
	}
	h.Advance(time.Second)
	// What was the first turn is still built: the older turns came in above it, not in its place.
	found := false
	for _, it := range ctrl.Items() {
		if it.ID == firstID {
			found = true
		}
	}
	if !found {
		t.Fatalf("turn %s went missing when older lines loaded", firstID)
	}
	scroll := h.Find("id:chat-transcript-scroll")
	if scroll.Offset.Y < 200 {
		t.Fatalf("older lines loaded above the reader but the chat sits at y=%v, as if they had been put in view", scroll.Offset.Y)
	}
}
