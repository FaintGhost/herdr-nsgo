package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestE2ERealCoreChatAndSwitcher drives the app against the local hc core through a shell's chat
// view and the session switcher: a command sent from chat reaches the shell and says so, its output
// is one tap away, and after a switch the composer types into the session on screen, not the last one.
//
//	HERDR_TEST_E2E=1 go tool nsgo test -target linux -run TestE2ERealCoreChatAndSwitcher
func TestE2ERealCoreChatAndSwitcher(t *testing.T) {
	if os.Getenv("HERDR_TEST_E2E") != "1" {
		t.Skip("set HERDR_TEST_E2E=1 to run against the local hc core")
	}
	if _, err := exec.LookPath("hc"); err != nil {
		t.Skip("hc is not on PATH")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not on PATH")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	rw, err := hc.DialLocal()
	if err != nil {
		t.Fatal(err)
	}
	client := hc.NewClient(rw)
	if _, err := client.HelloFramed(ctx); err != nil {
		t.Fatal(err)
	}
	mine := map[string]bool{}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		for addr := range mine {
			_, _ = client.Kill(cctx, addr)
			_ = client.Rm(cctx, addr)
		}
		_ = client.Close()
	})
	dir := t.TempDir()
	tag := time.Now().UnixNano() % 1e6
	shell := func(name string) string {
		r, err := client.Run(ctx, hc.RunParams{Argv: []string{bash, "--norc", "--noprofile", "-i"}, Cwd: dir, Name: fmt.Sprintf("e2e-%s-%d", name, tag), NoNotify: true})
		if err != nil {
			t.Fatal(err)
		}
		mine[r.Address] = true
		return r.Address
	}
	alpha, beta := shell("alpha"), shell("beta")

	var ui *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hosts, _ := json.Marshal([]hc.Host{{ID: "local", Label: "本机", Target: "local"}})
		cx.Storage().SetItem(hostsKey, string(hosts))
		node, ctrl := rootWithController(cx, NewApp(cx))
		ui = ctrl
		return node
	}, nsgotest.Size(390, 844))
	screen := func() string {
		if st := ui.activeTerm.Get(); st != nil {
			return st.Screen().PlainText()
		}
		return ""
	}

	// 1. A shell opens on its terminal; its chat view says where the output goes.
	h.WaitFor("id:session-row-local::"+alpha, 20*time.Second)
	h.Press("id:session-row-local::" + alpha)
	h.WaitFor("id:screen-session", 5*time.Second)
	if got := ui.sessionMode.Get(); got != "vt" {
		t.Errorf("open: a shell opened in %q, want the terminal", got)
	}
	h.Press("id:session-mode-chat")
	if !appWaitUntil(h, 5*time.Second, func() bool {
		return h.Exists("text:Shell 不记对话，发出的命令和输出都在「终端」里。")
	}) {
		t.Error("chat: a shell's empty chat does not say its output is on the terminal")
	}
	h.Screenshot("e2e-chat-1-empty")

	// 2. Send from chat: the shell runs it, the bubble says it went to the terminal, and one tap shows the output.
	h.Type("id:session-composer", "echo CHAT_$((5*5))")
	h.Press("id:session-send-btn")
	if !appWaitUntil(h, 10*time.Second, func() bool { return strings.Contains(screen(), "CHAT_25") }) {
		t.Fatalf("chat: the shell never ran the command; screen:\n%s", screen())
	}
	if !appWaitUntil(h, 5*time.Second, func() bool { return h.Exists("text:已发到终端") }) {
		t.Error("chat: the sent command does not say it went to the terminal")
	}
	if h.Exists("text:等待确认") || h.Exists("text:尚未确认送达") {
		t.Error("chat: a shell's command waits for a confirmation that can never come")
	}
	h.Screenshot("e2e-chat-2-sent")
	h.Press("text:看输出")
	if !appWaitUntil(h, 5*time.Second, func() bool { return ui.sessionMode.Get() == "vt" && h.Exists("id:vt-surface") }) {
		t.Fatal("chat: 看输出 did not open the terminal")
	}

	// 3. Switch sessions from the header: the screen and the composer now belong to beta.
	h.Press("id:session-switcher-btn")
	h.WaitFor("id:switcher-item-local::"+beta, 5*time.Second)
	h.Screenshot("e2e-chat-3-switcher")
	h.Press("id:switcher-item-local::" + beta)
	if !appWaitUntil(h, 5*time.Second, func() bool { return ui.activeSession.Get().Addr == beta && h.Exists("id:vt-surface") }) {
		t.Fatal("switcher: the app did not open beta")
	}
	h.Type("id:session-composer", "echo BETA_$((7*6))")
	h.Press("id:session-send-btn")
	if !appWaitUntil(h, 10*time.Second, func() bool { return strings.Contains(screen(), "BETA_42") }) {
		t.Fatalf("switcher: beta never ran the command; screen:\n%s", screen())
	}
	if r, err := client.Read(ctx, alpha, 200); err != nil {
		t.Fatal(err)
	} else if strings.Contains(r.Text, "BETA_") {
		t.Error("switcher: the command typed after switching reached alpha too")
	}
	h.Screenshot("e2e-chat-4-beta")

	// Leaving a shell and coming back opens its terminal again, not an empty chat view.
	h.Press("id:session-back-btn")
	h.WaitFor("id:screen-home", 5*time.Second)
	h.Press("id:session-row-local::" + beta)
	h.WaitFor("id:screen-session", 5*time.Second)
	if !appWaitUntil(h, 3*time.Second, func() bool { return ui.sessionMode.Get() == "vt" && h.Exists("id:vt-surface") }) {
		t.Errorf("reopen: a shell came back in %q mode instead of its terminal", ui.sessionMode.Get())
	}
}
