package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// weakClaudeFixture is a Claude pane whose transcript the backend finds with one folder listing.
func weakClaudeFixture() (TermKey, *flakyClaudeBackend) {
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	path := "/Users/dev/.claude/projects/-repo/sess-1.jsonl"
	fb := &flakyClaudeBackend{
		term: AggregatedTerminal{Key: key, Terminal: hc.Terminal{
			Address: "t1", Cwd: "/repo", Argv: []string{"claude"}, CreatedMS: 1796090000 * 1000,
			Foreground: &hc.Foreground{PID: 501, Name: "bash", Cwd: "/repo"},
		}},
		files: map[string][]string{path: {
			`{"type":"user","uuid":"u1","message":{"role":"user","content":"hi"}}`,
			`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
		}},
	}
	fb.execHook = func(p hc.ExecParams) (hc.ExecResult, error) {
		if strings.Contains(p.Line, "$HOME") && strings.Contains(p.Line, "printf %s") {
			return hc.ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte("/Users/dev"))}, nil
		}
		return hc.ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("M\t%d\t%s\n", 1796090100, path)))}, nil
	}
	return key, fb
}

// heldReads holds every file read while hold is set, like a slow link, and reports each one it holds.
type heldReads struct {
	*flakyClaudeBackend
	mu      sync.Mutex
	hold    chan struct{}
	waiting chan struct{}
}

func (h *heldReads) holdNext() {
	h.mu.Lock()
	h.hold = make(chan struct{})
	h.waiting = make(chan struct{}, 8)
	h.mu.Unlock()
}

func (h *heldReads) release() {
	h.mu.Lock()
	close(h.hold)
	h.hold = nil
	h.mu.Unlock()
}

func (h *heldReads) FileRead(ctx context.Context, id string, p hc.FileReadParams) (hc.FileReadResult, error) {
	h.mu.Lock()
	hold, waiting := h.hold, h.waiting
	h.mu.Unlock()
	if hold != nil {
		waiting <- struct{}{}
		select {
		case <-hold:
		case <-ctx.Done():
			return hc.FileReadResult{}, ctx.Err()
		}
	}
	return h.flakyClaudeBackend.FileRead(ctx, id, p)
}

// A refresh press that lands while a background refresh is still reading shows the spinner, and the
// spinner stops once the refreshes are done.
func TestRefreshPressDuringSlowRefreshStopsSpinning(t *testing.T) {
	key, fb := weakClaudeFixture()
	be := &heldReads{flakyClaudeBackend: fb}
	ctrl := NewChatSessionController(nil, key, be, NewTranscriptResolver(), func() string { return "vt" })
	defer ctrl.Close()
	if err := ctrl.RefreshSync(context.Background()); err != nil || ctrl.Source() != SourceJSONL {
		t.Fatalf("first load: err=%v source=%q", err, ctrl.Source())
	}
	if ctrl.IsActivelySyncing() {
		t.Fatal("a loaded chat spins before any refresh")
	}

	be.holdNext()
	ctrl.RefreshAsync() // the working poll, stuck on a slow link
	select {
	case <-be.waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("the background refresh never read")
	}
	// The agent moves to a new transcript (`/clear`); only the press looks for it.
	rotated := "/Users/dev/.claude/projects/-repo/sess-2.jsonl"
	fb.mu.Lock()
	fb.files[rotated] = []string{`{"type":"user","uuid":"u2","message":{"role":"user","content":"after clear"}}`}
	fb.execHook = func(p hc.ExecParams) (hc.ExecResult, error) {
		return hc.ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("M\t%d\t%s\n", 1796090200, rotated)))}, nil
	}
	fb.mu.Unlock()
	ctrl.ManualRefreshAsync()
	if !ctrl.IsActivelySyncing() {
		t.Fatal("a refresh press does not show the spinner")
	}
	be.release()

	deadline := time.Now().Add(3 * time.Second)
	for ctrl.IsActivelySyncing() {
		if time.Now().After(deadline) {
			t.Fatalf("still spinning 3s after the slow read answered (source=%q)", ctrl.Source())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if items := ctrl.Items(); len(items) == 0 || items[len(items)-1].Text != "after clear" {
		t.Fatalf("the press was not served: the chat shows %+v, want the rotated transcript", items)
	}
}

// attachCore is a core whose terminal.attach answers with answer(n), n counting attaches from 1.
type attachCore struct {
	attaches atomic.Int64
	answer   func(n int64) (any, error)
}

func (c *attachCore) dial(t *testing.T) *hc.Client {
	t.Helper()
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close() })
	hc.FakeFramedServer(t, srv, func(method string, _ json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
		if method == "terminal.attach" {
			return c.answer(c.attaches.Add(1))
		}
		return map[string]any{}, nil
	}, nil)
	client := hc.NewClient(cli)
	if _, err := client.HelloFramed(context.Background()); err != nil {
		t.Fatal(err)
	}
	return client
}

func attachOK() (any, error) {
	return hc.AttachResult{Channel: 7, Terminal: hc.Terminal{Address: "t1", Cols: 100, Rows: 32}}, nil
}

// chatPane is the Claude pane mac::t1 opened in chat mode, so its terminal attach is deferred.
type chatPane struct {
	h   *nsgotest.App
	ui  *uiController
	app *App
}

// openChatPane opens the pane with client serving the mac machine; a nil client is a machine still offline.
func openChatPane(t *testing.T, client *hc.Client) *chatPane {
	t.Helper()
	p := &chatPane{}
	p.h = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{terms: map[TermKey]AggregatedTerminal{}, files: map[string][]string{}})
		a.pool = NewCorePool(nil, nil)
		node, ctrl := rootWithController(cx, a)
		p.ui, p.app = ctrl, a
		return node
	}, nsgotest.Size(390, 844))
	if client != nil {
		p.connect(client)
	}
	p.ui.openSession(p.app.cx, TermKey{InstanceID: "mac", Addr: "t1"})
	p.h.Settle()
	if mode := p.ui.sessionMode.Get(); mode != "chat" {
		t.Fatalf("the Claude pane opened in %q mode, want chat", mode)
	}
	return p
}

func (p *chatPane) connect(client *hc.Client) {
	done := make(chan struct{})
	close(done)
	p.app.pool.mu.Lock()
	p.app.pool.workers = map[string]*coreWorker{"mac": {host: hc.Host{ID: "mac"}, client: client, cancel: func() {}, done: done}}
	p.app.pool.mu.Unlock()
}

// poolSync is what the app runs on every pool snapshot or event.
func (p *chatPane) poolSync() {
	p.app.mu.Lock()
	sync := p.app.onPoolSync
	p.app.mu.Unlock()
	sync()
	p.h.Settle()
}

func (p *chatPane) attached() bool { return p.ui.activeTerm.Get().Attached() }

func (p *chatPane) diag() string { return p.ui.activeTerm.Get().diag.Get() }

// until settles the UI until cond holds, for at most 3s.
func (p *chatPane) until(cond func() bool) bool {
	deadline := time.Now().Add(3 * time.Second)
	for {
		p.h.Settle()
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A chat session whose first terminal attach failed attaches again as pool updates keep coming.
func TestChatPaneTerminalReattachesAfterFailedFirstAttach(t *testing.T) {
	c := &attachCore{answer: func(n int64) (any, error) {
		if n == 1 {
			return nil, errors.New("attach timed out")
		}
		return attachOK()
	}}
	p := openChatPane(t, c.dial(t))
	if !p.until(func() bool { return strings.Contains(p.diag(), "无法接入终端流") }) {
		t.Fatalf("the first attach never failed: attaches=%d diag=%q", c.attaches.Load(), p.diag())
	}
	if !p.until(func() bool { p.poolSync(); return p.attached() }) {
		t.Fatalf("terminal still detached after 3s of pool updates: attaches=%d", c.attaches.Load())
	}
}

// Switching a chat session whose first attach failed to its terminal attaches the terminal.
func TestChatPaneTerminalAttachesOnSwitchAfterFailedFirstAttach(t *testing.T) {
	c := &attachCore{answer: func(n int64) (any, error) {
		if n == 1 {
			return nil, errors.New("attach timed out")
		}
		return attachOK()
	}}
	p := openChatPane(t, c.dial(t))
	if !p.until(func() bool { return strings.Contains(p.diag(), "无法接入终端流") }) {
		t.Fatalf("the first attach never failed: attaches=%d diag=%q", c.attaches.Load(), p.diag())
	}
	p.ui.setSessionMode("vt")
	if !p.until(p.attached) {
		t.Fatalf("switched to the terminal, still detached after 3s: attaches=%d", c.attaches.Load())
	}
}

// A chat session opened while its machine was offline attaches its terminal once the machine is back.
func TestChatPaneOpenedOfflineAttachesWhenMachineReturns(t *testing.T) {
	p := openChatPane(t, nil)
	if !p.until(func() bool { return strings.Contains(p.diag(), "实例未在线") }) {
		t.Fatalf("the deferred attach never ran: diag=%q", p.diag())
	}
	c := &attachCore{answer: func(int64) (any, error) { return attachOK() }}
	p.connect(c.dial(t))
	if !p.until(func() bool { p.poolSync(); return p.attached() }) {
		t.Fatalf("machine back, terminal still detached after 3s of pool updates: attaches=%d", c.attaches.Load())
	}
}

// Pool updates that arrive while an attach is on its way do not start it over.
func TestChatPaneSlowAttachIsNotRestartedByPoolUpdates(t *testing.T) {
	for _, tc := range []struct {
		name      string
		offline   bool // the pane opens while its machine is offline
		failFirst bool
		want      int64 // attaches sent, the held one last
	}{
		{name: "first attach", want: 1},
		{name: "reattach after a failed first attach", failFirst: true, want: 2},
		{name: "first attach once the machine is back", offline: true, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			c := &attachCore{answer: func(n int64) (any, error) {
				if tc.failFirst && n == 1 {
					return nil, errors.New("attach timed out")
				}
				<-release
				return attachOK()
			}}
			var p *chatPane
			if tc.offline {
				p = openChatPane(t, nil)
				if !p.until(func() bool { return strings.Contains(p.diag(), "实例未在线") }) {
					t.Fatalf("the deferred attach never ran: diag=%q", p.diag())
				}
				p.connect(c.dial(t))
			} else {
				p = openChatPane(t, c.dial(t))
			}
			if !p.until(func() bool {
				if c.attaches.Load() < tc.want {
					p.poolSync()
				}
				return c.attaches.Load() == tc.want
			}) {
				t.Fatalf("attaches=%d, want the held attach number %d on its way", c.attaches.Load(), tc.want)
			}
			p.poolSync()
			p.poolSync()
			close(release)
			if !p.until(p.attached) {
				t.Fatalf("terminal still detached 3s after the slow attach answered: attaches=%d", c.attaches.Load())
			}
			time.Sleep(200 * time.Millisecond)
			p.h.Settle()
			if n := c.attaches.Load(); n != tc.want {
				t.Fatalf("attaches=%d, want %d: pool updates restarted an attach that was on its way", n, tc.want)
			}
		})
	}
}

// linkBackend is a pane's machine whose link can drop file reads, commands, or both.
type linkBackend struct {
	mu        sync.Mutex
	term      AggregatedTerminal
	path      string
	listing   string // what the transcript search prints
	pidFile   string // ~/.claude/sessions/<pid>.json, when the pane has one
	pidText   string
	readsDown bool
	execDown  bool
	execHangs bool  // commands wait out the call's deadline
	downErr   error // what a dropped read or command returns, when not the link's own error
}

func (b *linkBackend) up() {
	b.mu.Lock()
	b.readsDown, b.execDown, b.execHangs = false, false, false
	b.mu.Unlock()
}

func (b *linkBackend) FindTerminal(key TermKey) (AggregatedTerminal, bool) {
	return b.term, key == b.term.Key
}

func (b *linkBackend) FileRead(_ context.Context, _ string, p hc.FileReadParams) (hc.FileReadResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.readsDown && b.downErr != nil {
		return hc.FileReadResult{}, b.downErr
	}
	if b.readsDown {
		return hc.FileReadResult{}, errors.New("instance offline")
	}
	if p.Path == b.pidFile && b.pidFile != "" {
		return hc.FileReadResult{Text: b.pidText, First: 1, Last: 1, Lines: 1}, nil
	}
	if p.Path != b.path {
		return hc.FileReadResult{}, makeRPCError(-32004, "not_found", "not found")
	}
	lines := []string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"hi"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
	}
	return hc.FileReadResult{Text: strings.Join(lines, "\n"), First: 1, Last: len(lines), Lines: len(lines)}, nil
}

func (b *linkBackend) MachineExec(ctx context.Context, _ string, p hc.ExecParams) (hc.ExecResult, error) {
	b.mu.Lock()
	down, hangs, listing, downErr := b.execDown, b.execHangs, b.listing, b.downErr
	b.mu.Unlock()
	switch {
	case hangs:
		<-ctx.Done()
		return hc.ExecResult{}, ctx.Err()
	case down && downErr != nil:
		return hc.ExecResult{}, downErr
	case down:
		return hc.ExecResult{}, errors.New("connection lost: EOF")
	case strings.Contains(p.Line, `printf %s "$HOME"`):
		return hc.ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte("/home/dev"))}, nil
	}
	return hc.ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte(listing))}, nil
}

func (b *linkBackend) ReadTerminal(context.Context, TermKey, int) (hc.ReadResult, error) {
	return hc.ReadResult{}, nil
}

// linkPane is a pane running app whose transcript is at path, found by a search that prints listing.
func linkPane(app, path, listing string) (TermKey, *linkBackend) {
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	return key, &linkBackend{
		term: AggregatedTerminal{Key: key, Terminal: hc.Terminal{
			Address: "t1", Cwd: "/repo", Argv: []string{app}, CreatedMS: 1796090000 * 1000,
			Foreground: &hc.Foreground{PID: 501, Name: app, Cwd: "/repo"},
		}},
		path:    path,
		listing: listing,
	}
}

// A transcript search the link could not finish is not "no transcript": the chat keeps syncing, and shows
// the transcript as soon as the link answers.
func TestTranscriptSearchOnDroppedLinkKeepsSyncing(t *testing.T) {
	const (
		claudePath = "/home/dev/.claude/projects/-repo/s1.jsonl"
		codexPath  = "/home/dev/.codex/sessions/2026/12/06/rollout-s1.jsonl"
		piPath     = "/home/dev/.pi/agent/sessions/--repo--/2026-12-06_s1.jsonl"
		ompPath    = "/home/dev/.omp/agent/sessions/-repo/2026-12-06_s1.jsonl"
		agyPath    = "/home/dev/.gemini/antigravity/brain/s1/transcript.jsonl"
	)
	for _, tc := range []struct {
		name, app, path, listing       string
		readsDown, execDown, execHangs bool
		homeKnown                      bool  // $HOME is cached, so the pid file is the first read
		downErr                        error // what the relay answers for a machine it lost
	}{
		{name: "claude offline", app: "claude", path: claudePath, listing: "S\t" + claudePath + "\n", readsDown: true, execDown: true},
		{name: "claude commands fail", app: "claude", path: claudePath, listing: "S\t" + claudePath + "\n", execDown: true},
		{name: "claude pid-file read fails", app: "claude", path: claudePath, readsDown: true, homeKnown: true,
			listing: "M\t1796090100\t/home/dev/.claude/projects/-repo/a.jsonl\nM\t1796090100\t/home/dev/.claude/projects/-repo/b.jsonl\n"},
		{name: "claude search times out", app: "claude", path: claudePath, listing: "S\t" + claudePath + "\n", execHangs: true},
		{name: "codex commands fail", app: "codex", path: codexPath, listing: "S\t" + codexPath + "\n", execDown: true},
		{name: "pi commands fail", app: "pi", path: piPath, listing: "D\t1796090100\t" + piPath + "\n", execDown: true},
		{name: "omp commands fail", app: "omp", path: ompPath, listing: "D\t1796090100\t" + ompPath + "\n", execDown: true},
		{name: "antigravity commands fail", app: "agy", path: agyPath, listing: "S\t" + agyPath + "\n", execDown: true},
		{name: "claude, relay lost the machine", app: "claude", path: claudePath, listing: "S\t" + claudePath + "\n",
			readsDown: true, execDown: true, downErr: makeRPCError(-32000, "machine_unknown", `unknown machine "mac-mini"`)},
		{name: "claude, relay's machine unavailable", app: "claude", path: claudePath, listing: "S\t" + claudePath + "\n",
			readsDown: true, execDown: true, downErr: makeRPCError(-32000, "unavailable", "unavailable")},
		{name: "claude reads, relay lost the machine", app: "claude", path: claudePath, listing: "S\t" + claudePath + "\n",
			readsDown: true, homeKnown: true, downErr: makeRPCError(-32000, "machine_unknown", `unknown machine "mac-mini"`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, be := linkPane(tc.app, tc.path, tc.listing)
			be.readsDown, be.execDown, be.execHangs, be.downErr = tc.readsDown, tc.execDown, tc.execHangs, tc.downErr
			resolver := NewTranscriptResolver()
			if tc.homeKnown {
				resolver.SetHome("mac", "", "/home/dev")
				be.pidFile, be.pidText = "/home/dev/.claude/sessions/501.json", `{"sessionId":"s1","cwd":"/repo"}`
			}
			ctrl := NewChatSessionController(nil, key, be, resolver, func() string { return "vt" })
			defer ctrl.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			_ = ctrl.RefreshSync(ctx)
			cancel()
			if src := ctrl.Source(); src != SourceLoading {
				t.Fatalf("link down: source=%q reason=%q, want it still syncing", src, ctrl.NoTranscriptReason())
			}

			be.up()
			_ = ctrl.RefreshSync(context.Background())
			if src := ctrl.Source(); src != SourceJSONL {
				t.Fatalf("link back: source=%q reason=%q, want the transcript at once", src, ctrl.NoTranscriptReason())
			}
		})
	}
}

// A chat showing its transcript keeps it while the relay has lost the machine, and reads on once it is back.
func TestTranscriptKeptWhileRelayLostTheMachine(t *testing.T) {
	for _, kind := range []string{"machine_unknown", "unavailable"} {
		t.Run(kind, func(t *testing.T) {
			key, be := linkPane("claude", "/home/dev/.claude/projects/-repo/s1.jsonl", "S\t/home/dev/.claude/projects/-repo/s1.jsonl\n")
			ctrl := NewChatSessionController(nil, key, be, NewTranscriptResolver(), func() string { return "vt" })
			defer ctrl.Close()
			if _ = ctrl.RefreshSync(context.Background()); ctrl.Source() != SourceJSONL {
				t.Fatalf("open: source=%q", ctrl.Source())
			}
			be.mu.Lock()
			be.readsDown, be.execDown, be.downErr = true, true, makeRPCError(-32000, kind, kind)
			be.mu.Unlock()
			_ = ctrl.recheckLatestPathIfChanged(context.Background()) // a refresh press looks for a newer transcript first
			_ = ctrl.RefreshSync(context.Background())
			if src, n := ctrl.Source(), len(ctrl.Items()); src != SourceJSONL || n == 0 {
				t.Fatalf("machine lost: source=%q items=%d, want the transcript kept", src, n)
			}
			be.up()
			_ = ctrl.RefreshSync(context.Background())
			if src, n := ctrl.Source(), len(ctrl.Items()); src != SourceJSONL || n == 0 {
				t.Fatalf("machine back: source=%q items=%d", src, n)
			}
		})
	}
}

// A search that answers and finds no transcript still shows the terminal and says why.
func TestTranscriptSearchDefiniteMissShowsTerminal(t *testing.T) {
	key, be := linkPane("claude", "/home/dev/.claude/projects/-repo/s1.jsonl", "")
	ctrl := NewChatSessionController(nil, key, be, NewTranscriptResolver(), func() string { return "vt" })
	defer ctrl.Close()
	_ = ctrl.RefreshSync(context.Background())
	if src, reason := ctrl.Source(), ctrl.NoTranscriptReason(); src != SourceVTFallback || reason == "" {
		t.Fatalf("definite miss: source=%q reason=%q, want the terminal and a reason", src, reason)
	}
}

// The subagents and background tasks core reports working for a session show in its chat by title,
// and leave it once they stop.
func TestChatShowsWorkingRecords(t *testing.T) {
	p := openChatPane(t, nil)
	setRecords := func(recs map[string]hc.Status) {
		terms := slices.Clone(p.app.aggTerms.Get())
		for i := range terms {
			if terms[i].Key == (TermKey{InstanceID: "mac", Addr: "t1"}) {
				terms[i].Terminal.Records = recs
			}
		}
		p.app.aggTerms.Set(terms)
		p.h.Settle()
	}
	setRecords(map[string]hc.Status{
		"a3bf65574d9663d2c": {App: "claude-code", State: "working", Title: "Fix RBAC follow-ups and login rate limit"},
		"b9uwq9wvj":         {App: "claude-code", State: "done", Title: "Run full test suite in background"},
	})
	p.h.Find("id:chat-subagent-pill")
	p.h.Find("text:Fix RBAC follow-ups and login rate limit")
	if p.h.Exists("text:Run full test suite in background") {
		t.Fatal("a finished record still shows as working")
	}
	setRecords(nil)
	if p.h.Exists("id:chat-subagent-pill") {
		t.Fatal("the working pill stayed after every record stopped")
	}
}

// While Claude Code works, the chat's activity line shows its working line from the terminal: the
// verb it picked, the turn's time and what core says it is doing, and follows the line as it ticks.
func TestChatActivityShowsClaudeSpinner(t *testing.T) {
	p := openChatPane(t, nil)
	st := p.ui.activeTerm.Get()
	show := func(line, want string) {
		t.Helper()
		st.Screen().Write([]byte("\x1b[2J\x1b[H⏺ Running 1 shell command…\r\n\r\n" + line + "\r\n\r\n❯ "))
		st.bumpRevImmediate()
		if !p.until(func() bool { return p.h.Exists("text:" + want) }) {
			t.Fatalf("after %q the activity line never read %q", line, want)
		}
	}
	show("· Tinkering… (1m 46s · ↓ 6.1k tokens)", "Tinkering… · 1m 46s · Running go test -race ./...")
	show("✻ Brewing… (1m 47s · ↓ 6.2k tokens)", "Brewing… · 1m 47s · Running go test -race ./...")
}
