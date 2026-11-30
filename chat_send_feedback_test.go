package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// waitSendSettled waits out the send button's fly-off, after which a working agent's composer shows Stop.
func waitSendSettled(h *nsgotest.App) {
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); {
		h.Settle()
		if len(h.Query("id:session-interrupt-btn")) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestChatSendFeedback(t *testing.T) {
	// Hold Send long enough that a slow target window still sees it after the tap's step.
	prev := sendHold
	sendHold = 2 * time.Second
	t.Cleanup(func() { sendHold = prev })
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, node := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return node
	}, nsgotest.Size(390, 844))
	h.Press("id:session-row-mac::t1")
	h.Type("id:session-composer", "帮我检查一下测试为什么失败")
	h.Press("id:session-send-btn")

	// The sent message shows at once, and the send button stays to play its fly-off
	// instead of being swapped for Stop under the finger in the same frame.
	h.Find("text:帮我检查一下测试为什么失败")
	h.Find("id:session-send-btn")
	if len(h.Query("id:session-interrupt-btn")) != 0 {
		t.Fatal("Stop replaced Send in the frame of the tap")
	}

	// What the agent is doing reads in the conversation, above the composer, never inside it.
	row := h.Find("id:chat-activity-row").Bounds()
	composer := h.Find("id:chat-glass-composer").Bounds()
	if row.Origin.Y+row.Size.Height > composer.Origin.Y {
		t.Fatalf("activity row %+v overlaps the composer %+v", row, composer)
	}
	if len(h.Query("id:chat-delivery-status")) != 0 {
		t.Fatal("composer still carries a delivery indicator")
	}
	h.Screenshot("shots/after-send.png")

	waitSendSettled(h)
	h.Find("id:session-interrupt-btn")
	h.Screenshot("shots/after-send-settled.png")
}

// TestChatComposerSingleRow pins layout B: one row of attach, editor, voice and send inside the glass,
// with model, effort and context as a strip just above it.
func TestChatComposerSingleRow(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, node := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return node
	}, nsgotest.Size(390, 844))
	h.Press("id:session-row-mac::t1")
	glass := h.Find("id:chat-glass-composer").Bounds()
	if glass.Size.Height > 60 {
		t.Fatalf("empty composer should be a single row, got height %v", glass.Size.Height)
	}
	editor := h.Find("id:session-composer").Bounds()
	primary := "id:session-send-btn"
	if len(h.Query("id:session-interrupt-btn")) == 1 { // a working agent with an empty draft offers Stop
		primary = "id:session-interrupt-btn"
	}
	for _, id := range []string{"id:session-upload-btn", "id:composer-voice-btn", primary} {
		b := h.Find(id).Bounds()
		if b.Origin.Y < glass.Origin.Y || b.Origin.Y+b.Size.Height > glass.Origin.Y+glass.Size.Height {
			t.Fatalf("%s %+v is not inside the composer row %+v", id, b, glass)
		}
	}
	if up, voice := h.Find("id:session-upload-btn").Bounds(), h.Find("id:composer-voice-btn").Bounds(); !(up.Origin.X < editor.Origin.X && editor.Origin.X+editor.Size.Width <= voice.Origin.X) {
		t.Fatalf("expected + | editor | voice order, got + %+v editor %+v voice %+v", up, editor, voice)
	}
	meta := h.Find("id:chat-composer-meta").Bounds()
	if meta.Origin.Y+meta.Size.Height > glass.Origin.Y {
		t.Fatalf("model strip %+v must sit above the composer %+v", meta, glass)
	}
	model := h.Find("id:chat-model-selector").Bounds()
	if model.Origin.Y < meta.Origin.Y || model.Origin.Y+model.Size.Height > meta.Origin.Y+meta.Size.Height {
		t.Fatalf("model selector %+v is not in the strip %+v", model, meta)
	}
	h.Find("id:chat-effort-selector")
	if len(h.Query("id:chat-context-ring")) != 0 {
		t.Fatal("the context ring reads as a spinner; it is a text chip now")
	}
	h.Screenshot("shots/composer-empty.png")
	h.Type("id:session-composer", "先别改测试，帮我看看保留时长能不能做成可配置的参数，顺便把真机窗口那次失败复现一下")
	h.Screenshot("shots/composer-typing.png")
	h.Press("id:chat-model-selector")
	h.Find("id:chat-model-sheet")
}

// TestUserBubbleRowSpansConversation keeps a sent bubble's row as wide as the conversation, so the
// bubble's 540pt cap can never exceed a phone screen whatever the platform's text measurement does.
func TestUserBubbleRowSpansConversation(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, node := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return node
	}, nsgotest.Size(390, 844))
	h.Press("id:session-row-mac::t1")
	h.Type("id:session-composer", "短消息")
	h.Press("id:session-send-btn")
	row := h.Find("id:chat-user-opt-1").Bounds()
	surface := h.Find("id:chat-surface").Bounds()
	if row.Size.Width < surface.Size.Width-2*Tokens.PagePadX-1 {
		t.Fatalf("bubble row %+v must span the conversation width (surface %+v), not shrink to its text", row, surface)
	}
}
