package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Reading back through a long chat pages earlier turns in as the reader nears the top, with no
// button to press, and what the reader was looking at stays on screen.
func TestChatScrollingUpPagesInEarlierTurns(t *testing.T) {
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
	if h.Exists("id:chat-user-turn-83") {
		t.Fatal("the chat opened with more than its first window")
	}
	// The reader scrolls up to the top of what is shown.
	h.Scroll("id:chat-transcript-scroll", -100000)
	h.Advance(time.Second)
	if !h.Exists("id:chat-user-turn-70") {
		t.Fatal("scrolling up to the top did not page in earlier turns")
	}
	// The turn they reached is still in view, not thrown away by the new turns above it.
	scroll := h.Find("id:chat-transcript-scroll")
	top := h.Find("id:chat-user-turn-84").Bounds()
	if top.Origin.Y > scroll.Bounds().Origin.Y+scroll.Bounds().Size.Height || top.Origin.Y+top.Size.Height < scroll.Bounds().Origin.Y {
		t.Fatalf("the reader lost their place: the turn they reached is at %v, the chat at %v", top, scroll.Bounds())
	}
}
