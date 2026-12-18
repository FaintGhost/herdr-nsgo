package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// longChat renders steps at the top of a conversation followed by many turns, opened at the latest.
func longChat(t *testing.T) (*nsgotest.App, *App, *ChatSessionController) {
	t.Helper()
	var ctrl *ChatSessionController
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		app = NewApp(cx)
		term := AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: "t1"}}
		ctrl = NewChatSessionController(cx, term.Key, nil, nil, nil)
		ctrl.parsedItems = append(ctrl.parsedItems,
			ChatTurnItem{ID: "ask", Role: RoleUser, Text: "build the report"},
			ChatTurnItem{ID: "steps", Role: RoleToolGroup, Tools: []ChatToolCall{
				{ID: "c1", Name: "Bash", Target: "go test ./...", HasResult: true},
				{ID: "c2", Name: "Read", Target: "report.go", HasResult: true},
			}},
		)
		for i := range 80 {
			id := fmt.Sprintf("turn-%d", i)
			ctrl.parsedItems = append(ctrl.parsedItems, ChatTurnItem{ID: id, Role: RoleUser, Text: "message " + id})
		}
		ctrl.rebuildMergedLocked()
		return RenderChatSession(cx, app, ctrl, func() AggregatedTerminal { return term }, nil)
	}, nsgotest.Size(390, 600))
	h.Advance(time.Second)
	return h, app, ctrl
}

func scrollUntil(h *nsgotest.App, by core.Points, done func() bool) bool {
	for range 60 {
		if done() {
			return true
		}
		h.Scroll("id:chat-transcript-scroll", by)
		h.Advance(100 * time.Millisecond)
	}
	return done()
}

// The chat builds only the turns near the viewport and reuses what scrolled away for the turns that
// come into view. A list of steps opened before it scrolled away is still open when it comes back.
func TestChatOpenStepsStayOpenAfterScrollingAway(t *testing.T) {
	h, _, _ := longChat(t)
	if !scrollUntil(h, -1500, func() bool { return h.Exists("id:chat-tool-summary-steps") }) {
		t.Fatal("never reached the steps at the top")
	}
	h.Press("id:chat-tool-summary-steps")
	h.Advance(time.Second)
	if !h.Exists("text:go test ./...") {
		t.Fatal("tapping the summary did not list the steps")
	}
	if !scrollUntil(h, 1500, func() bool { return h.Exists("id:chat-user-turn-79") }) {
		t.Fatal("never got back to the latest turn")
	}
	if h.Exists("id:chat-tool-summary-steps") {
		t.Fatal("the steps stayed built far off screen")
	}
	if !scrollUntil(h, -1500, func() bool { return h.Exists("id:chat-tool-summary-steps") }) {
		t.Fatal("never got back to the steps")
	}
	h.Advance(time.Second)
	if !h.Exists("text:go test ./...") {
		t.Fatal("the steps closed after scrolling away and back")
	}
}

// A long press opens the text of the turn pressed, also in a cell that showed another turn before.
func TestChatLongPressCopiesTheTurnInAReusedCell(t *testing.T) {
	h, app, _ := longChat(t)
	if !scrollUntil(h, -1500, func() bool { return h.Exists("id:chat-user-bubble-turn-3") }) {
		t.Fatal("never reached turn-3")
	}
	h.Advance(time.Second)
	h.LongPress("id:chat-user-bubble-turn-3")
	h.Settle()
	var got string
	h.Post(func() { got = app.textPick.Get().text })
	h.Settle()
	if got != "message turn-3" {
		t.Fatalf("a long press on turn-3 opened %q", got)
	}
	// Every turn built shows its own text: a reused cell carries nothing of the turn it showed before.
	for i := range 80 {
		id := fmt.Sprintf("turn-%d", i)
		if h.Exists("id:chat-user-bubble-" + id) {
			h.Find("id:chat-user-bubble-" + id + " >> text:message " + id)
		}
	}
}

// At the latest turn, a long answer arriving glides the conversation up to it; a short message
// moves it at once.
func TestChatGlidesToALongArrival(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 600))
	scroll := h.Find("id:chat-transcript-scroll")
	scroll.Scrolls = nil
	ctrl.AddOptimisticUser("短消息")
	h.Advance(20 * time.Millisecond)
	for _, s := range scroll.Scrolls {
		if s.Animated {
			t.Fatalf("a short message glided the chat: %+v", scroll.Scrolls)
		}
	}
	scroll.Scrolls = nil
	long := ""
	for i := range 40 {
		long += fmt.Sprintf("Line %d of a long answer.\n\n", i)
	}
	ctrl.mu.Lock()
	ctrl.parsedItems = append(ctrl.parsedItems, ChatTurnItem{ID: "long-answer", Role: RoleAssistant, Text: long})
	ctrl.rebuildMergedLocked()
	ctrl.mu.Unlock()
	ctrl.bumpRev(true)
	h.Advance(20 * time.Millisecond)
	glided := false
	for _, s := range scroll.Scrolls {
		if s.Animated {
			glided = true
		}
		if !s.Animated && !s.By {
			t.Fatalf("a jump cut the glide short: %+v", scroll.Scrolls)
		}
	}
	if !glided {
		t.Fatalf("a long answer arriving did not glide the chat: %+v", scroll.Scrolls)
	}
	assertAtLatest(t, h, "after the long answer")
}
