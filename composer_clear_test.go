package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestComposerPlainSendKeepsEditor(t *testing.T) {
	const editor = "id:session-composer"
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(360, 740))
	h.Press("id:session-row-mac::t1")
	h.Type(editor, "普通消息")
	id := h.Find(editor).ID
	h.Submit(editor)
	h.Find("text:普通消息")
	if v := h.Find(editor); v.ID != id || !v.Focused || v.Text != "" {
		t.Errorf("ordinary submit should clear the same focused editor, id %v -> %v, focused %v, text %q", id, v.ID, v.Focused, v.Text)
	}
}

func TestComposerTerminalRPCDuringComposition(t *testing.T) {
	const editor = "id:session-composer"
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(360, 740))
	h.Press("id:session-row-mac::t1")
	h.Press("id:session-mode-vt")
	client, _ := fakeImageCore(t, "")
	app.pool.mu.Lock()
	app.pool.workers["mac"] = &coreWorker{client: client, cancel: func() {}}
	app.pool.mu.Unlock()
	h.Type(editor, "echo ")
	h.Compose(editor, "hello")
	h.Press("id:session-send-btn")
	waitUntil(t, 2*time.Second, "terminal send to clear the draft", func() bool {
		h.Settle()
		return app.Compose("mac::t1") == ""
	})
	if v := h.Find(editor); v.Composing != "" || v.Text != "" {
		t.Errorf("terminal send kept text %q composition %q, toast %q", v.Text, v.Composing, app.toastMsg.Get())
	}
}

func TestComposerSendDuringComposition(t *testing.T) {
	const editor = "id:session-composer"
	const message = "请你帮我修复这个"
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(360, 740))
	h.Press("id:session-row-mac::t1")
	h.Type(editor, message)
	// A prediction can still be marked when the user taps the send arrow.
	h.Compose(editor, "bug")
	sent := app.Compose("mac::t1")
	h.Press("id:session-send-btn")
	h.Settle()
	h.Screenshot("composer-sent")
	h.Find("id:chat-user-opt-1")
	h.Find("text:" + sent)
	if !h.Find(editor).Focused {
		t.Error("editor lost focus after sending")
	}
	if h.Find(editor).Composing != "" {
		t.Error("old composition survived send")
	}
	if got := h.Find(editor).Text; got != "" {
		t.Errorf("editor still shows %q after send", got)
	}
	h.Type(editor, "下一条")
	h.Advance(time.Second)
	h.Screenshot("composer-next")
	if got := app.Compose("mac::t1"); got != "下一条" {
		t.Errorf("next draft contains %q", got)
	}
	if got := h.Find(editor).Text; got != "下一条" {
		t.Errorf("editor appended the next message to the old text: %q", got)
	}
}
