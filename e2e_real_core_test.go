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

// TestE2ERealCore drives the whole app, through its own UI, against the hc core on this machine:
// launch, open a session, type into its terminal, start a new shell from the app and see a
// terminal end. It makes its own disposable terminals and removes them; it never types into one
// it did not make. Run it on a desktop target to see real rendering:
//
//	HERDR_TEST_E2E=1 go tool nsgo test -target linux -run TestE2ERealCore
func TestE2ERealCore(t *testing.T) {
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
	live := func() map[string]bool {
		list, err := client.List(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, term := range list.Terminals {
			out[term.Address] = true
		}
		return out
	}

	dir := t.TempDir()
	shell, err := client.Run(ctx, hc.RunParams{Argv: []string{bash, "--norc", "--noprofile", "-i"}, Cwd: dir, Name: fmt.Sprintf("e2e-shell-%d", time.Now().UnixNano()%1e6), NoNotify: true})
	if err != nil {
		t.Fatal(err)
	}
	mine[shell.Address] = true

	var app *App
	var ui *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hosts, _ := json.Marshal([]hc.Host{{ID: "local", Label: "本机", Target: "local"}})
		cx.Storage().SetItem(hostsKey, string(hosts))
		a := NewApp(cx)
		node, ctrl := rootWithController(cx, a)
		app, ui = a, ctrl
		return node
	}, nsgotest.Size(390, 844))

	// 1. Launch: the session shows, and the home never says there are none on the way.
	row := "id:session-row-local::" + shell.Address
	sawEmpty := false
	h.WaitUntil(20*time.Second, func() bool {
		if h.Exists("id:home-empty-new-btn") {
			sawEmpty = true
		}
		return h.Exists(row)
	})
	if sawEmpty {
		t.Error("launch: the home said there were no sessions before the core's sessions showed")
	}
	h.Screenshot("e2e-1-home")

	// 2. Open the session and type into its terminal: the core runs it and the screen shows the answer.
	h.Press(row)
	h.WaitFor("id:screen-session", 5*time.Second)
	if ui.sessionMode.Get() != "vt" {
		h.Press("id:session-mode-vt")
	}
	h.WaitFor("id:vt-surface", 5*time.Second)
	h.Type("id:session-composer", "echo E2E_$((6*7))")
	h.Press("id:session-send-btn")
	screen := func() string {
		if st := ui.activeTerm.Get(); st != nil {
			return st.Screen().PlainText()
		}
		return ""
	}
	if !appWaitUntil(h, 15*time.Second, func() bool { return strings.Contains(screen(), "E2E_42") }) {
		t.Fatalf("terminal: the command's output never showed; screen:\n%s", screen())
	}
	if diag := ui.activeTerm.Get().diag.Get(); diag != "" {
		t.Errorf("terminal: the screen shows output but still says %q", diag)
	}
	h.Screenshot("e2e-2-terminal")
	if c, r := ui.activeTerm.Get().Screen().Size(); !appWaitUntil(h, 3*time.Second, func() bool {
		return h.Exists(fmt.Sprintf("text:%s · %d×%d", shell.Address, c, r))
	}) {
		t.Errorf("terminal: the header does not show the grid's size %d×%d", c, r)
	}

	// 3. Start a new shell from the app: the core gets a new terminal and the home lists it.
	h.Press("id:session-back-btn")
	h.WaitFor("id:screen-home", 5*time.Second)
	before := live()
	h.Press("id:fab-new-session")
	h.Press("id:tpl-chip-shell")
	h.Screenshot("e2e-3-new-session")
	h.Press("id:new-session-submit")
	var added string
	if !appWaitUntil(h, 15*time.Second, func() bool {
		for addr := range live() {
			if !before[addr] {
				added = addr
				return true
			}
		}
		return false
	}) {
		t.Fatal("new session: the core never got a new terminal")
	}
	mine[added] = true
	// The app opens the new session once the core answers.
	if !appWaitUntil(h, 10*time.Second, func() bool { return h.Exists("id:screen-session") }) {
		t.Fatal("new session: the app did not open the session it started")
	}
	h.Screenshot("e2e-3b-new-session-open")
	h.Press("id:session-back-btn")
	h.WaitFor("id:session-row-local::"+added, 10*time.Second)

	// 4. A terminal that ends on the core leaves the app's running list.
	if _, err := client.Kill(ctx, shell.Address); err != nil {
		t.Fatal(err)
	}
	if !appWaitUntil(h, 15*time.Second, func() bool {
		for _, it := range app.aggTerms.Get() {
			if it.Key.Addr == shell.Address && it.Terminal.State == "live" {
				return false
			}
		}
		return true
	}) {
		t.Fatal("kill: the app still shows the ended terminal as running")
	}
	h.Screenshot("e2e-4-after-kill")
}

// appWaitUntil is WaitUntil that reports instead of failing, so a test can say what it saw.
func appWaitUntil(h *nsgotest.App, timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		h.Advance(20 * time.Millisecond)
		time.Sleep(20 * time.Millisecond)
	}
	return true
}
