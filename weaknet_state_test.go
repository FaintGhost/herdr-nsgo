package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// weakClaudeFixture is a Claude pane whose transcript the backend finds with one folder listing.
func weakClaudeFixture() (TermKey, *flakyClaudeBackend) {
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	path := "/Users/dev/.claude/projects/-repo/sess-1.jsonl"
	fb := &flakyClaudeBackend{
		term: AggregatedTerminal{Key: key, Terminal: Terminal{
			Address: "t1", Cwd: "/repo", Argv: []string{"claude"}, CreatedMS: 1796090000 * 1000,
			Foreground: &Foreground{PID: 501, Name: "bash", Cwd: "/repo"},
		}},
		files: map[string][]string{path: {
			`{"type":"user","uuid":"u1","message":{"role":"user","content":"hi"}}`,
			`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
		}},
	}
	fb.execHook = func(p ExecParams) (ExecResult, error) {
		if strings.Contains(p.Line, "$HOME") && strings.Contains(p.Line, "printf %s") {
			return ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte("/Users/dev"))}, nil
		}
		return ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("M\t%d\t%s\n", 1796090100, path)))}, nil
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

func (h *heldReads) FileRead(ctx context.Context, id string, p FileReadParams) (FileReadResult, error) {
	h.mu.Lock()
	hold, waiting := h.hold, h.waiting
	h.mu.Unlock()
	if hold != nil {
		waiting <- struct{}{}
		select {
		case <-hold:
		case <-ctx.Done():
			return FileReadResult{}, ctx.Err()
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
}

// attachCore is a core whose terminal.attach answers with answer(n), n counting attaches from 1.
type attachCore struct {
	attaches atomic.Int64
	answer   func(n int64) (any, error)
}

func (c *attachCore) dial(t *testing.T) *Client {
	t.Helper()
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close() })
	fakeFramedServer(t, srv, func(method string, _ json.RawMessage, _ func(uint32, FrameKind, []byte)) (any, error) {
		if method == "terminal.attach" {
			return c.answer(c.attaches.Add(1))
		}
		return map[string]any{}, nil
	}, nil)
	client := NewClient(cli)
	if _, err := client.HelloFramed(context.Background()); err != nil {
		t.Fatal(err)
	}
	return client
}

func attachOK() (any, error) {
	return AttachResult{Channel: 7, Terminal: Terminal{Address: "t1", Cols: 100, Rows: 32}}, nil
}

// chatPane is the Claude pane mac::t1 opened in chat mode, so its terminal attach is deferred.
type chatPane struct {
	h   *nsgotest.App
	ui  *uiController
	app *App
}

// openChatPane opens the pane with client serving the mac machine; a nil client is a machine still offline.
func openChatPane(t *testing.T, client *Client) *chatPane {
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

func (p *chatPane) connect(client *Client) {
	done := make(chan struct{})
	close(done)
	p.app.pool.mu.Lock()
	p.app.pool.workers = map[string]*coreWorker{"mac": {host: Host{ID: "mac"}, client: client, cancel: func() {}, done: done}}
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

// Pool updates that arrive while the first attach is still on its way do not start it over.
func TestChatPaneSlowFirstAttachIsNotRestartedByPoolUpdates(t *testing.T) {
	release := make(chan struct{})
	c := &attachCore{answer: func(int64) (any, error) {
		<-release
		return attachOK()
	}}
	p := openChatPane(t, c.dial(t))
	if !p.until(func() bool { return c.attaches.Load() == 1 }) {
		t.Fatal("the first attach was never sent")
	}
	p.poolSync()
	p.poolSync()
	close(release)
	if !p.until(p.attached) {
		t.Fatalf("terminal still detached 3s after the slow attach answered: attaches=%d", c.attaches.Load())
	}
	time.Sleep(200 * time.Millisecond)
	p.h.Settle()
	if n := c.attaches.Load(); n != 1 {
		t.Fatalf("attaches=%d, want 1: pool updates restarted an attach that was on its way", n)
	}
}
