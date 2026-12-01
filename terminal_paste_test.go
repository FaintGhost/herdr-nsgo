package main

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUnsafeTerminalTextNeedsConfirm(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"ls -la", false},
		{"git status && git diff", false},
		{"rm -rf build\nmake", true},
		{"echo hi\r\n", true},
		{"printf 'a\x1b[2J'", true},
		{"中文命令 测试", false},
	}
	for _, c := range cases {
		if got := unsafeTerminalText(c.text); got != c.want {
			t.Errorf("unsafeTerminalText(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestTerminalSendConfirmArms(t *testing.T) {
	var g terminalSendGuard
	if g.allow("make\nmake install", 1000) {
		t.Fatal("the first press of multi-line text must ask for confirmation")
	}
	if !strings.Contains(g.notice("make\nmake install"), "2 行") {
		t.Fatalf("notice %q does not say how many lines will run", g.notice("make\nmake install"))
	}
	if !g.allow("make\nmake install", 2500) {
		t.Fatal("a second press of the same text within the window sends it")
	}
	if g.allow("make\nmake install", 3000) {
		t.Fatal("confirmation is spent once used")
	}
	if g.allow("make\nmake install", 9000) == true {
		t.Fatal("a press long after asks again")
	}
	if !g.allow("ls", 9100) {
		t.Fatal("a single plain line never asks")
	}
}

func TestUITerminalMultiLineSendAsksFirst(t *testing.T) {
	var app *App
	var ui *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		app = a
		node, ctrl := rootWithController(cx, a)
		ui = ctrl
		return node
	}, nsgotest.Size(390, 844))
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	h.Press("id:session-row-mac::t1")
	ui.setSessionMode("vt")
	h.Settle()
	app.SetCompose(key.String(), "make\nmake install")
	h.Press("id:session-send-btn")
	h.Settle()
	if msg := app.toastMsg.Get(); !strings.Contains(msg, "2 行") {
		t.Fatalf("first press: toast %q, want a confirmation that 2 lines will run", msg)
	}
	if got := app.Compose(key.String()); got != "make\nmake install" {
		t.Fatalf("first press sent the text (draft now %q)", got)
	}
	h.Press("id:session-send-btn")
	h.Settle()
	if msg := app.toastMsg.Get(); strings.Contains(msg, "再按一次") {
		t.Fatalf("second press asked again: %q", msg)
	}
}
