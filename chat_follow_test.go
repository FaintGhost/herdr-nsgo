package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// followingChat renders a conversation of 36 turns, already at its latest one.
func followingChat(t *testing.T, size nsgotest.Option) (*nsgotest.App, *ChatSessionController) {
	t.Helper()
	var ctrl *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		term := AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: "t1"}}
		ctrl = NewChatSessionController(cx, term.Key, nil, nil, nil)
		for i := range 36 {
			id := fmt.Sprintf("turn-%d", i)
			ctrl.parsedItems = append(ctrl.parsedItems, ChatTurnItem{ID: id, Role: RoleUser, Text: id})
		}
		ctrl.rebuildMergedLocked()
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return term }, nil)
	}, size)
	return h, ctrl
}

func assertAtLatest(t *testing.T, h *nsgotest.App, when string) {
	t.Helper()
	h.Advance(time.Second)
	scroll := h.Find("id:chat-transcript-scroll")
	if left := scroll.Content.Height - scroll.Frame.Size.Height - scroll.Offset.Y; left > 1 {
		t.Fatalf("%s: the conversation stopped following, %v points above the latest turn", when, left)
	}
	if len(h.Query("id:chat-scroll-bottom-fab")) != 0 {
		t.Fatalf("%s: offered a jump to latest while following", when)
	}
}

// The viewport growing (the keyboard going away after a send) pulls the offset back without the reader
// scrolling; the conversation keeps following the next message.
func TestChatKeepsFollowingWhenTheViewportGrows(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 500))
	h.Resize(390, 844)
	h.Advance(50 * time.Millisecond)
	ctrl.AddOptimisticUser("新消息")
	assertAtLatest(t, h, "after the viewport grew")
}

// The platform can report the offset moving back with no finger on the screen: the keyboard closing or the
// composer shrinking after a send changes the layout under the reader. Only the reader's own scrolling pauses
// following; the next message still scrolls into view.
func TestChatKeepsFollowingWhenTheLayoutMovesTheOffset(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 600))
	scroll := h.Find("id:chat-transcript-scroll")
	h.ScrollTo("id:chat-transcript-scroll", core.Point{Y: scroll.Offset.Y - 300})
	h.Advance(50 * time.Millisecond)
	ctrl.AddOptimisticUser("新消息")
	assertAtLatest(t, h, "after the layout moved the offset")
}

// The reader dragging back to older turns pauses following and offers the jump to the latest.
func TestChatReaderScrollingUpPausesFollowing(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 600))
	h.Scroll("id:chat-transcript-scroll", -300)
	at := h.Find("id:chat-transcript-scroll").Offset.Y
	ctrl.AddOptimisticUser("新消息")
	h.Advance(time.Second)
	if got := h.Find("id:chat-transcript-scroll").Offset.Y; got != at {
		t.Fatalf("a new turn moved the reader from y=%v to y=%v", at, got)
	}
	h.Find("id:chat-scroll-bottom-fab")
}

// A search that matches nothing shows the "no match" card; there is nothing to jump to, so the
// jump-to-latest button stays hidden even when the reader had scrolled up before searching.
func TestChatSearchMissHidesJumpToLatest(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 600))
	h.Scroll("id:chat-transcript-scroll", -300)
	h.Advance(time.Second)
	h.Find("id:chat-scroll-bottom-fab")
	h.Post(func() { ctrl.searchQuery.Set("没有这条") })
	h.Settle()
	h.Find("id:chat-search-reset")
	// On the desktop target the platform sends no scroll event when the content shrinks under the
	// viewport, so the scrolled-up flag can stay set; keep it set here the same way.
	h.Post(func() { ctrl.scrolledUp.Set(true) })
	h.Settle()
	if len(h.Query("id:chat-scroll-bottom-fab")) != 0 {
		t.Fatal("offered a jump to latest beside the no-match card")
	}
}
