package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// The end-to-end suite (docs/e2e.md) runs the whole app, through its own UI, against the real
// things it meets in use: a real hc core, the real Claude Code and Codex programs in terminals
// of that core, and stand-in model servers on this machine that a test scripts. Nothing is
// faked between the tap and the agent, so a change in an agent's screen, timing or files shows
// up here as a failing test instead of on a phone.
//
// Everything lives under a home directory of its own: the core, the agents' settings and their
// session files. The suite never touches the core or the agent sessions of the person running it.
//
//	HERDR_TEST_E2E=1 go test -count=1 -run '^TestE2E' .
//	HERDR_TEST_E2E=1 go tool nsgo test -target linux -run '^TestE2E'   # in a real window
//
// With HERDR_TEST_E2E_STRICT=1 a missing program fails the test instead of skipping it, which
// is how CI runs it: a skipped test must never read as a passing one. scripts/e2e.sh sets both
// and sums up the run.

// e2eRig is what every end-to-end test shares in one process: the home, the core and the model
// stand-ins.
type e2eRig struct {
	home     string
	env      []string // the environment the core, and so every terminal, runs in
	claude   *claudeMock
	codex    *codexMock
	versions map[string]string // program -> its version line
}

var (
	e2eOnce   sync.Once
	e2eShared *e2eRig
	e2eErr    error
)

// e2eStart returns the shared rig, skipping the test when the suite is off or a program it
// needs is not installed. needs names agents: "claude", "codex".
func e2eStart(t *testing.T, needs ...string) *e2eRig {
	t.Helper()
	if os.Getenv("HERDR_TEST_E2E") != "1" {
		t.Skip("set HERDR_TEST_E2E=1 to run the end-to-end suite (docs/e2e.md)")
	}
	if _, known := e2eKnown.Load(t.Name()); !known && os.Getenv("HERDR_TEST_E2E_KNOWN") == "only" {
		t.Skip("HERDR_TEST_E2E_KNOWN=only runs the known-issue tests alone")
	}
	strict := os.Getenv("HERDR_TEST_E2E_STRICT") == "1"
	for _, bin := range append([]string{"hc", "bash"}, needs...) {
		if _, err := exec.LookPath(bin); err != nil {
			if strict {
				t.Fatalf("%s is not on PATH, and HERDR_TEST_E2E_STRICT=1 does not let the test skip", bin)
			}
			t.Skipf("%s is not on PATH", bin)
		}
	}
	e2eOnce.Do(func() { e2eShared, e2eErr = newE2ERig() })
	if e2eErr != nil {
		t.Fatalf("end-to-end rig: %v", e2eErr)
	}
	return e2eShared
}

func newE2ERig() (*e2eRig, error) {
	// A short, fixed path: the core's socket lives under it, and a socket's path is limited to
	// about a hundred bytes. Not under the temporary directory, where Codex refuses to keep its
	// helper programs.
	home := os.Getenv("HERDR_TEST_E2E_HOME")
	if home == "" {
		real, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = filepath.Join(real, ".herdr-e2e")
	}
	rig := &e2eRig{home: home, versions: map[string]string{}}
	hcPath, err := exec.LookPath("hc")
	if err != nil {
		return nil, err
	}
	// The core starts with an environment of the suite's own, which every terminal inherits:
	// an agent must see what it sees on a person's machine, not whatever the test runner
	// exports. The XDG folders are named outright, at their usual places under the home. Where
	// there is a service manager (systemd, launchd) hc starts the core through it, and the core
	// then also gets the login environment, whose XDG_CONFIG_HOME would point the core at
	// another folder's templates.
	xdg := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"XDG_DATA_HOME":   filepath.Join(home, ".local", "share"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
	}
	rig.env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "TERM=xterm-256color"}
	for name, dir := range xdg {
		rig.env = append(rig.env, name+"="+dir)
	}
	hcRun := func(args ...string) (string, error) {
		cmd := exec.Command(hcPath, args...)
		cmd.Env = rig.env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// A core left by an earlier run may hold that run's settings: start afresh.
	if _, err := os.Stat(home); err == nil {
		_, _ = hcRun("server", "stop")
	}
	for _, dir := range []string{"work", ".claude", ".codex", ".config/herdr-core/templates"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"projects", "sessions"} {
		_ = os.RemoveAll(filepath.Join(home, ".claude", name))
		_ = os.RemoveAll(filepath.Join(home, ".codex", name))
	}

	// The templates the app's "new session" sheet offers, as a person's core would have them.
	// Not by the programs' own names: `hc run claude ...` would then start the template.
	_ = os.RemoveAll(filepath.Join(home, ".config/herdr-core/templates"))
	_ = os.MkdirAll(filepath.Join(home, ".config/herdr-core/templates"), 0o700)
	for name, command := range map[string]string{"e2e-claude": "claude --model claude-sonnet-4-6", "e2e-codex": "codex --no-daemon -a on-request"} {
		body := fmt.Sprintf("---\nname: %s\ndescription: %s for the end-to-end suite\ncommand: %s\n---\n", name, name, command)
		if err := os.WriteFile(filepath.Join(home, ".config/herdr-core/templates", name+".md"), []byte(body), 0o600); err != nil {
			return nil, err
		}
	}
	rig.claude = newClaudeMock()
	rig.codex = newCodexMock()
	if err := rig.writeClaudeSettings(); err != nil {
		return nil, err
	}
	if err := rig.writeCodexConfig(nil); err != nil {
		return nil, err
	}

	// From here on this process is in the rig's home too: `hc connect`, which the app runs to
	// reach a local core, finds the core by it.
	_ = os.Unsetenv("XDG_RUNTIME_DIR")
	if err := os.Setenv("HOME", home); err != nil {
		return nil, err
	}
	for name, dir := range xdg {
		if err := os.Setenv(name, dir); err != nil {
			return nil, err
		}
	}
	if out, err := hcRun("server", "start"); err != nil && !strings.Contains(out, "already") {
		// `start` complains where there is no service manager and starts the core all the same.
		if _, statusErr := hcRun("server", "status"); statusErr != nil {
			return nil, fmt.Errorf("hc server start: %v\n%s", err, out)
		}
	}
	// The core must be the suite's own: one that reads another folder's settings would run the
	// scenarios against whatever is there.
	if out, _ := hcRun("templates"); !strings.Contains(out, "e2e-claude") {
		env, _ := hcRun("exec", "env")
		var where []string
		for _, line := range strings.Split(env, "\n") {
			if strings.HasPrefix(line, "HOME=") || strings.HasPrefix(line, "XDG_") {
				where = append(where, line)
			}
		}
		return nil, fmt.Errorf("the core does not list the suite's templates, so it does not read %s. It lists %q; its environment has %q", filepath.Join(home, ".config/herdr-core/templates"), strings.TrimSpace(out), where)
	}
	for _, bin := range []string{"hc", "claude", "codex"} {
		if path, err := exec.LookPath(bin); err == nil {
			cmd := exec.Command(path, "--version")
			cmd.Env = rig.env
			if out, err := cmd.Output(); err == nil {
				rig.versions[bin] = strings.TrimSpace(string(out))
			}
		}
	}
	return rig, nil
}

// writeClaudeSettings points Claude Code at the stand-in model and answers ahead of time what
// it would ask a new user, so that it starts on its prompt.
func (r *e2eRig) writeClaudeSettings() error {
	state := map[string]any{
		"hasCompletedOnboarding":        true,
		"hasSeenAutoDefaultNudge":       true,
		"theme":                         "dark",
		"projects":                      map[string]any{filepath.Join(r.home, "work"): map[string]any{"hasTrustDialogAccepted": true}},
		"bypassPermissionsModeAccepted": true,
	}
	b, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(r.home, ".claude.json"), b, 0o600); err != nil {
		return err
	}
	settings := map[string]any{
		"env": map[string]string{
			"ANTHROPIC_BASE_URL":                       r.claude.URL(),
			"ANTHROPIC_AUTH_TOKEN":                     "local-test",
			"DISABLE_AUTOUPDATER":                      "1",
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		},
		// Claude Code asks before it runs a tool: the mode the permission cards exist for.
		"permissions": map[string]any{"defaultMode": "default"},
	}
	b, _ = json.Marshal(settings)
	return os.WriteFile(filepath.Join(r.home, ".claude", "settings.json"), b, 0o600)
}

// e2eRun is one test's view of the rig: its own control connection to the core, the terminals
// it made, and the app under test.
type e2eRun struct {
	t      *testing.T
	rig    *e2eRig
	ctx    context.Context
	client *hc.Client
	mine   []string
	seq    int

	h   *nsgotest.App
	app *App
	ui  *uiController

	began  time.Time
	toasts []string // every notice the app showed, with when: they are gone by the time a test fails
	toast  string
}

// begin gives the test its control connection and cleans up after it. When the test fails, what
// each of its terminals showed and what the app showed are written down first (artifacts).
func (r *e2eRig) begin(t *testing.T, timeout time.Duration) *e2eRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	rw, err := hc.DialLocal()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	client := hc.NewClient(rw)
	if _, err := client.HelloFramed(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	run := &e2eRun{t: t, rig: r, ctx: ctx, client: client, began: time.Now()}
	t.Cleanup(func() {
		if t.Failed() {
			run.writeFailure()
		}
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		for _, addr := range run.mine {
			_, _ = client.Kill(cctx, addr)
			_ = client.Rm(cctx, addr)
		}
		_ = client.Close()
		cancel()
	})
	for bin, v := range r.versions {
		t.Logf("%s: %s", bin, v)
	}
	return run
}

// workdir makes a fresh project folder under the rig's trusted work folder.
func (e *e2eRun) workdir(name string) string {
	e.t.Helper()
	e.seq++
	dir := filepath.Join(e.rig.home, "work", fmt.Sprintf("%s-%d-%d", name, time.Now().UnixNano()%1e9, e.seq))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		e.t.Fatal(err)
	}
	return dir
}

// terminal runs argv in a new terminal of the core, as `hc run` does, and returns its address.
func (e *e2eRun) terminal(name, cwd string, cols, rows int, argv ...string) string {
	e.t.Helper()
	res, err := e.client.Run(e.ctx, hc.RunParams{
		Argv: argv, Cwd: cwd, NoNotify: true,
		Name: fmt.Sprintf("e2e-%s-%d", name, time.Now().UnixNano()%1e6),
		Size: &hc.InitialSize{Cols: cols, Rows: rows},
	})
	if err != nil {
		e.t.Fatalf("run %v: %v", argv, err)
	}
	e.mine = append(e.mine, res.Address)
	return res.Address
}

// claude starts the real Claude Code in a new terminal and waits until it is on its prompt.
func (e *e2eRun) claude(cwd string, cols, rows int, args ...string) string {
	e.t.Helper()
	addr := e.terminal("claude", cwd, cols, rows, append([]string{"claude", "--model", "claude-sonnet-4-6"}, args...)...)
	if !e.wait(30*time.Second, func() bool {
		return e.rests(addr) && strings.Contains(e.coreScreen(addr), "❯")
	}) {
		e.t.Fatalf("Claude Code did not reach its prompt. It may be asking something this suite does not know to answer (a new start-up dialog?). Its screen:\n%s", e.coreScreen(addr))
	}
	return addr
}

// codex starts the real Codex in cwd, asking before it runs anything outside its sandbox, and
// waits for its prompt.
func (e *e2eRun) codex(cwd string, cols, rows int, args ...string) string {
	e.t.Helper()
	addr := e.terminal("codex", cwd, cols, rows, append([]string{"codex", "--no-daemon", "-a", "on-request"}, args...)...)
	if !e.wait(30*time.Second, func() bool {
		return e.rests(addr) && strings.Contains(e.coreScreen(addr), "›")
	}) {
		e.t.Fatalf("Codex did not reach its prompt. It may be asking something this suite does not know to answer (a new start-up dialog?). Its screen:\n%s", e.coreScreen(addr))
	}
	return addr
}

// mustOfferTemplate waits until the new-session sheet offers the core's template name. When it
// never does, the failure says what the core itself answers, so that a core that lists no
// templates can be told from an app that does not show them.
func (e *e2eRun) mustOfferTemplate(name string) {
	e.t.Helper()
	if e.wait(15*time.Second, func() bool { return e.h.Exists("id:tpl-chip-" + name) }) {
		return
	}
	began := time.Now()
	machines, machinesErr := e.client.Machines(e.ctx)
	machinesTook := time.Since(began).Round(time.Millisecond)
	began = time.Now()
	templates, templatesErr := e.client.Templates(e.ctx)
	templatesTook := time.Since(began).Round(time.Millisecond)
	var names []string
	for _, tpl := range templates {
		names = append(names, tpl.Name)
	}
	files, _ := filepath.Glob(filepath.Join(e.rig.home, ".config/herdr-core/templates", "*"))
	// Where the core looks for templates follows from its own environment.
	var where []string
	if hcPath, err := exec.LookPath("hc"); err == nil {
		cmd := exec.Command(hcPath, "exec", "env")
		cmd.Env = e.rig.env
		out, _ := cmd.Output()
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "HOME=") || strings.HasPrefix(line, "XDG_") {
				where = append(where, line)
			}
		}
	}
	e.t.Fatalf("the new-session sheet never offered the template %q.\nAsked directly, the core lists %d machine(s) in %v (error: %v) and the templates %q in %v (error: %v).\nTemplate files of the suite: %q\nThe core's own environment: %q", name, len(machines), machinesTook, machinesErr, names, templatesTook, templatesErr, files, where)
}

// startApp starts the app with the rig's core as its one machine, as a phone-sized window
// unless opts say otherwise.
func (e *e2eRun) startApp(opts ...nsgotest.Option) {
	e.t.Helper()
	opts = append([]nsgotest.Option{nsgotest.Size(390, 844)}, opts...)
	e.h = nsgotest.Start(e.t, func(cx *core.Scope) core.Node {
		hosts, _ := json.Marshal([]hc.Host{{ID: "local", Label: "本机", Target: "local"}})
		cx.Storage().SetItem(hostsKey, string(hosts))
		e.app = NewApp(cx)
		node, ctrl := rootWithController(cx, e.app)
		e.ui = ctrl
		return node
	}, opts...)
}

// key is the app's name for one of the rig's terminals.
func e2eKey(addr string) string { return "local::" + addr }

// openSession opens a terminal's session page from the home list: by its row, or, when the
// session is waiting for the person, by the card that stands in for the row.
func (e *e2eRun) openSession(addr string) {
	e.t.Helper()
	key := e2eKey(addr)
	ways := []string{"id:session-row-" + key, "id:attention-open-" + key, "id:approve-open-" + key}
	way := ""
	e.must(20*time.Second, "the home list shows the session "+addr, func() bool {
		for _, w := range ways {
			if e.h.Exists(w) {
				way = w
				return true
			}
		}
		return false
	})
	e.h.Press(way)
	e.must(5*time.Second, "the session page opens", func() bool { return e.h.Exists("id:screen-session") })
}

// knownIssue marks a test that shows a problem the app still has. The suite skips it, so
// that a red run always means something new broke; HERDR_TEST_E2E_KNOWN=1 runs these tests
// too, and HERDR_TEST_E2E_KNOWN=only runs nothing else. Once the problem is fixed the test
// passes there: delete the knownIssue line and it guards the fix from then on.
func knownIssue(t *testing.T, what string) {
	t.Helper()
	e2eKnown.Store(t.Name(), true)
	if os.Getenv("HERDR_TEST_E2E") != "1" {
		return // e2eStart skips the test
	}
	if os.Getenv("HERDR_TEST_E2E_KNOWN") == "" {
		t.Skip("KNOWN ISSUE, not yet fixed: " + what + " (HERDR_TEST_E2E_KNOWN=1 runs this test)")
	}
	t.Logf("KNOWN ISSUE: %s", what)
	t.Cleanup(func() {
		if !t.Failed() && !t.Skipped() {
			t.Logf("KNOWN ISSUE NO LONGER SHOWS: %s. Delete the knownIssue line of %s so that the test guards the fix.", what, t.Name())
		}
	})
}

// e2eKnown holds the names of the tests that called knownIssue.
var e2eKnown sync.Map

// wait steps the app until cond holds, and says whether it did.
func (e *e2eRun) wait(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		if e.h != nil {
			e.h.Advance(20 * time.Millisecond)
			e.noteToast()
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

// noteToast writes down the notice the app shows, once per notice.
func (e *e2eRun) noteToast() {
	if e.app == nil {
		return
	}
	msg := e.app.toastMsg.GetUntracked()
	if msg != e.toast && msg != "" {
		e.toasts = append(e.toasts, fmt.Sprintf("+%s %s", time.Since(e.began).Round(10*time.Millisecond), msg))
	}
	e.toast = msg
}

// must is wait that ends the test, naming what never happened.
func (e *e2eRun) must(timeout time.Duration, what string, cond func() bool) {
	e.t.Helper()
	if !e.wait(timeout, cond) {
		e.t.Fatalf("never happened within %s: %s", timeout, what)
	}
}

// state is the core's word for what a terminal's program is doing: idle, working, blocked...
func (e *e2eRun) state(addr string) string {
	term, err := e.client.Get(e.ctx, addr)
	if err != nil {
		return "?" + err.Error()
	}
	return term.StateWord()
}

// rests reports that the terminal's agent has nothing in hand: it is idle, or done with a turn.
func (e *e2eRun) rests(addr string) bool {
	s := e.state(addr)
	return s == "idle" || s == "done"
}

func (e *e2eRun) term(addr string) hc.Terminal {
	term, _ := e.client.Get(e.ctx, addr)
	return term
}

// appTerm is the app's own copy of one of the rig's terminals, which it keeps up from the
// core's events.
func (e *e2eRun) appTerm(addr string) hc.Terminal {
	at, _ := NewAppTranscriptBackend(e.app).FindTerminal(TermKey{InstanceID: "local", Addr: addr})
	return at.Terminal
}

// coreScreen is what the core says the terminal shows now.
func (e *e2eRun) coreScreen(addr string) string {
	res, err := e.client.Read(e.ctx, addr, 0)
	if err != nil {
		return "(read failed: " + err.Error() + ")"
	}
	return res.Text
}

// sees reports whether the app shows a text containing s.
func (e *e2eRun) sees(s string) bool { return e.h.Exists("text:" + s) }

// send types a message into the session's composer and presses send, as a person does.
func (e *e2eRun) send(text string) {
	e.t.Helper()
	if mode := e.ui.sessionMode.GetUntracked(); mode != "chat" {
		e.t.Fatalf("send is for the chat, and the session page shows %q. The app's notices so far: %q", mode, e.toasts)
	}
	e.h.Type("id:session-composer", text)
	e.h.Press("id:session-send-btn")
}

// toChat brings the session page to the chat for a pane whose agent has no conversation yet.
// For such a pane the app shows the terminal, at once or a few seconds after the page opens,
// and says so; a person who wants the chat then presses 聊天, and the page stays there.
func (e *e2eRun) toChat() {
	e.t.Helper()
	e.must(10*time.Second, "the session page shows", func() bool { return e.h.Exists("id:session-mode-chat") })
	if e.wait(8*time.Second, func() bool { return e.ui.sessionMode.GetUntracked() == "vt" }) {
		e.pause()
		e.h.Press("id:session-mode-chat")
	}
	e.must(5*time.Second, "the page shows the chat", func() bool { return e.ui.sessionMode.GetUntracked() == "chat" })
}

// sendFromTerminal types a line into the terminal page's input bar and presses send.
func (e *e2eRun) sendFromTerminal(text string) {
	e.t.Helper()
	e.must(10*time.Second, "the session page shows", func() bool { return e.h.Exists("id:session-mode-vt") })
	if e.ui.sessionMode.GetUntracked() != "vt" {
		e.h.Press("id:session-mode-vt")
	}
	e.must(5*time.Second, "the page shows the terminal", func() bool { return e.ui.sessionMode.GetUntracked() == "vt" })
	e.pause()
	e.h.Type("id:session-composer", text)
	e.h.Press("id:session-send-btn")
}

// card is the selector of the prompt card the chat shows for a blocked session.
func e2eCard(addr string) string { return "id:chat-prompt-card-" + e2eKey(addr) }

// waitCard waits until the agent is blocked and the app shows its prompt card. It keeps the
// agent's screen at that moment as evidence, and logs how long the card took and whether the
// "could not read the dialog" fallback showed first: the card is what a person waits for.
func (e *e2eRun) waitCard(addr, agent, label string) {
	e.t.Helper()
	e.must(30*time.Second, "the agent stops to ask ("+label+")", func() bool { return e.state(addr) == "blocked" })
	e.capture(addr, agent, label)
	start := time.Now()
	var fallback time.Duration
	shown := e.wait(20*time.Second, func() bool {
		if fallback == 0 && e.h.Exists("id:chat-prompt-fallback-"+e2eKey(addr)) {
			fallback = time.Since(start)
		}
		return e.h.Exists(e2eCard(addr))
	})
	if !shown {
		e.t.Fatalf("the app never showed a card for the agent's dialog (%s). The agent's screen:\n%s", label, e.coreScreen(addr))
	}
	if fallback > 0 {
		e.t.Logf("%s: card after %s; the fallback card showed first, from %s", label, time.Since(start).Round(10*time.Millisecond), fallback.Round(10*time.Millisecond))
	} else {
		e.t.Logf("%s: card after %s", label, time.Since(start).Round(10*time.Millisecond))
	}
}

// dialogRead waits until the card holds what the app read off the agent's own dialog, beyond
// what the agent's status report alone gives it, and then as long as the quickest person takes
// to press. A press that lands in the first fifth of a second after an agent draws a dialog is
// thrown away by the agent, and no finger is that fast.
func (e *e2eRun) dialogRead(addr string) {
	e.t.Helper()
	e.must(20*time.Second, "the card shows the dialog's own choices", func() bool {
		return e.h.Exists(fmt.Sprintf("id:prompt-opt-%s-2", e2eKey(addr)))
	})
	e.pause()
}

// pause is the quickest a person presses after something appears.
func (e *e2eRun) pause() { e.wait(400*time.Millisecond, func() bool { return false }) }

// choose presses the card's button that shows label.
func (e *e2eRun) choose(addr, label string) {
	e.t.Helper()
	e.h.Press(e2eCard(addr) + " >> role:button " + label)
}

// answerReview confirms the answers on the review page a question dialog ends with, when the
// agent shows one.
func (e *e2eRun) answerReview(addr, agent string) {
	e.t.Helper()
	review := e2eCard(addr) + " >> text:" + tr().AgentPromptReviewTitle()
	if !e.wait(15*time.Second, func() bool { return e.h.Exists(review) || e.state(addr) != "blocked" }) {
		e.t.Fatalf("after the last answer the card neither went away nor showed the review page. The agent's screen:\n%s", e.coreScreen(addr))
	}
	if !e.h.Exists(review) {
		return
	}
	e.capture(addr, agent, "question-review")
	e.h.Press(e2eCard(addr) + " >> nth=0 >> role:button >> nth=0")
}

// cardGone waits until the prompt card has left the chat.
func (e *e2eRun) cardGone(addr string) {
	e.t.Helper()
	e.must(15*time.Second, "the prompt card goes away", func() bool { return !e.h.Exists(e2eCard(addr)) })
}

// fileExists reports whether a file is there, which is how a test knows a tool really ran.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

var artifactName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// artifactDir is where this test's evidence goes: HERDR_TEST_E2E_ARTIFACTS, or .nsgo/e2e.
func (e *e2eRun) artifactDir() string {
	base := os.Getenv("HERDR_TEST_E2E_ARTIFACTS")
	if base == "" {
		base = filepath.Join(".nsgo", "e2e")
	}
	dir := filepath.Join(base, artifactName.ReplaceAllString(e.t.Name(), "_"))
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// capture keeps what a real agent's terminal shows at a moment worth keeping (a permission
// dialog, a question), named by the agent's version. These are the raw material for the
// screen fixtures in testdata/: when an agent changes its screen, the new one is already here.
func (e *e2eRun) capture(addr, agent, label string) {
	version := "unknown"
	if fields := strings.Fields(e.rig.versions[agent]); len(fields) > 0 {
		version = fields[0]
		if agent == "codex" && len(fields) > 1 {
			version = fields[1]
		}
	}
	name := fmt.Sprintf("%s-%s-%s.screen.txt", agent, version, artifactName.ReplaceAllString(label, "-"))
	_ = os.WriteFile(filepath.Join(e.artifactDir(), name), []byte(e.coreScreen(addr)), 0o644)
}

// writeFailure writes down what a failed test would otherwise take with it: each terminal's
// screen and status, the app's view tree, and what the agents asked the model.
func (e *e2eRun) writeFailure() {
	dir := e.artifactDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, addr := range e.mine {
		var b strings.Builder
		if term, err := e.client.Get(ctx, addr); err == nil {
			status, _ := json.Marshal(term.Status)
			fmt.Fprintf(&b, "address %s  state %s  status %s  title %q\n\n", addr, term.StateWord(), status, term.Title)
		}
		if res, err := e.client.Read(ctx, addr, 0); err == nil {
			b.WriteString(res.Text)
		}
		_ = os.WriteFile(filepath.Join(dir, "failed-"+addr+".screen.txt"), []byte(b.String()), 0o644)
		e.t.Logf("terminal %s at the failure:\n%s", addr, b.String())
	}
	if e.h != nil {
		_ = os.WriteFile(filepath.Join(dir, "failed-app-views.txt"), []byte(e.h.Dump()), 0o644)
		e.t.Logf("notices the app showed: %q", e.toasts)
	}
	if reqs, err := json.MarshalIndent(e.rig.claude.all(), "", " "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "failed-claude-requests.json"), reqs, 0o644)
	}
	if reqs, err := json.MarshalIndent(e.rig.codex.all(), "", " "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "failed-codex-requests.json"), reqs, 0o644)
	}
	e.t.Logf("evidence written to %s", dir)
}
