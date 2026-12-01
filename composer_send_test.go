package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSendChatRejectedWhileOneIsInFlight(t *testing.T) {
	var app *App
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, node := testSeededApp(cx)
		app = a
		return node
	}, nsgotest.Size(390, 844))
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	if !app.beginChatSending(key) {
		t.Fatal("the first send must start")
	}
	var got error
	app.sendChatWithMode(key, "second", "claude", chatNormal, func(err error) { got = err })
	if !errors.Is(got, errChatSendInFlight) {
		t.Fatalf("a second send while one is in flight returned %v, want errChatSendInFlight", got)
	}
	app.endChatSending(key)
	if !app.beginChatSending(key) {
		t.Fatal("after the first send ends a new one may start")
	}
}

func TestUIComposerBlocksDoubleSend(t *testing.T) {
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, node := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		app = a
		return node
	}, nsgotest.Size(390, 844))
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	h.Press("id:session-row-mac::t1")
	app.beginChatSending(key) // the previous message is still on its way
	h.Type("id:session-composer", "第二条消息")
	h.Press("id:session-send-btn")
	h.Settle()
	if got := app.Compose(key.String()); got != "第二条消息" {
		t.Fatalf("the draft was taken (%q) while the previous send was in flight", got)
	}
	if msg := app.toastMsg.Get(); !strings.Contains(msg, "还在发送") {
		t.Fatalf("toast %q does not say the previous message is still sending", msg)
	}
}
