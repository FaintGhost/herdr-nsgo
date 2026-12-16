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

// TestE2ERealCoreLifecycle drives a terminal's life from the app against the local hc core:
// interrupt a running command, end the terminal (after the app asks), see the session screen say
// it ended instead of offering keys that cannot work, and remove it. Then the core restarts under
// a live session, and typing into it still works.
//
//	HERDR_TEST_E2E=1 go tool nsgo test -target linux -run TestE2ERealCoreLifecycle
func TestE2ERealCoreLifecycle(t *testing.T) {
	if os.Getenv("HERDR_TEST_E2E") != "1" {
		t.Skip("set HERDR_TEST_E2E=1 to run against the local hc core")
	}
	hcBin, err := exec.LookPath("hc")
	if err != nil {
		t.Skip("hc is not on PATH")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not on PATH")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	dial := func() *hc.Client {
		rw, err := hc.DialLocal()
		if err != nil {
			t.Fatal(err)
		}
		c := hc.NewClient(rw)
		if _, err := c.HelloFramed(ctx); err != nil {
			t.Fatal(err)
		}
		return c
	}
	client := dial()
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
	gamma := shell("gamma")

	var app *App
	var ui *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hosts, _ := json.Marshal([]hc.Host{{ID: "local", Label: "本机", Target: "local"}})
		cx.Storage().SetItem(hostsKey, string(hosts))
		a := NewApp(cx)
		node, ctrl := rootWithController(cx, a)
		app, ui = a, ctrl
		return node
	}, nsgotest.Size(390, 844), nsgotest.PendingAlerts())
	screen := func() string {
		if st := ui.activeTerm.Get(); st != nil {
			return st.Screen().PlainText()
		}
		return ""
	}
	diag := func() string {
		if st := ui.activeTerm.Get(); st != nil {
			return st.diag.Get()
		}
		return ""
	}
	tools := func(row string) {
		h.Press("id:session-tools-btn")
		h.WaitFor("id:"+row, 5*time.Second)
		h.Press("id:" + row)
	}

	// 1. Interrupt a running command from the tools sheet.
	h.WaitFor("id:session-row-local::"+gamma, 20*time.Second)
	h.Press("id:session-row-local::" + gamma)
	h.WaitFor("id:vt-surface", 5*time.Second)
	h.Type("id:session-composer", "sleep 300; echo SLEPT")
	h.Press("id:session-send-btn")
	if !appWaitUntil(h, 10*time.Second, func() bool { return strings.Contains(screen(), "sleep 300") }) {
		t.Fatalf("interrupt: the command never reached the shell; screen:\n%s", screen())
	}
	tools("tool-interrupt")
	if !appWaitUntil(h, 10*time.Second, func() bool { return strings.Contains(screen(), "^C") }) {
		t.Fatalf("interrupt: the shell never got ^C; screen:\n%s", screen())
	}

	// 2. End the terminal: the app asks first, then the screen says it ended and offers no keys.
	tools("tool-kill")
	if n := len(h.Alerts()); n != 1 {
		t.Fatalf("kill: the app asked %d questions before ending the terminal, want 1", n)
	}
	h.Answer(0)
	if !appWaitUntil(h, 10*time.Second, func() bool { return h.Exists("id:session-ended-bar") }) {
		t.Fatal("kill: the session screen never said the terminal ended")
	}
	appWaitUntil(h, 2*time.Second, func() bool { return false })
	if d := diag(); d != "" {
		t.Errorf("kill: the ended terminal shows %q above its last screen", d)
	}
	if h.Exists("id:session-composer") || h.Exists("id:keycap-esc") {
		t.Error("kill: the ended terminal still offers a composer or keys")
	}
	h.Screenshot("e2e-life-1-ended")

	// 3. Remove it from the bar: back home, and the core no longer has it.
	h.Press("id:session-ended-remove")
	h.WaitFor("id:screen-home", 5*time.Second)
	if !appWaitUntil(h, 10*time.Second, func() bool {
		list, err := client.List(ctx, true)
		if err != nil {
			return false
		}
		for _, term := range list.Terminals {
			if term.Address == gamma {
				return false
			}
		}
		return true
	}) {
		t.Error("remove: the core still has the ended terminal")
	}
	delete(mine, gamma)

	// 4. The core restarts under a live session; the session keeps taking input.
	delta := shell("delta")
	h.WaitFor("id:session-row-local::"+delta, 10*time.Second)
	h.Press("id:session-row-local::" + delta)
	h.WaitFor("id:vt-surface", 5*time.Second)
	if out, err := exec.Command(hcBin, "server", "restart").CombinedOutput(); err != nil {
		t.Fatalf("hc server restart: %v\n%s", err, out)
	}
	_ = client.Close()
	client = dial()
	// Right after a restart the link may still be coming back. A command sent then waits for the
	// link and runs by itself; the person does not have to press Send again.
	h.Type("id:session-composer", "echo AFTER_$((4*4))")
	h.Press("id:session-send-btn")
	var toasts []string
	if !appWaitUntil(h, 20*time.Second, func() bool {
		if m := app.toastMsg.Get(); m != "" && (len(toasts) == 0 || toasts[len(toasts)-1] != m) {
			toasts = append(toasts, m)
		}
		return strings.Contains(screen(), "AFTER_16")
	}) {
		key := ui.activeSession.Get().String()
		t.Fatalf("restart: the command sent during the reconnect never ran; draft %q, messages %q, diag %q, screen:\n%s",
			app.Compose(key), toasts, diag(), screen())
	}
	for _, m := range toasts {
		if strings.Contains(m, "检查实例连接") {
			t.Errorf("restart: told the person to check the connection while it was coming back by itself: %q", m)
		}
	}
	t.Logf("restart: messages shown during the reconnect: %q", toasts)
	_ = app
	h.Screenshot("e2e-life-2-after-restart")
}
