package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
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
