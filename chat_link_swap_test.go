package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A chat whose link dies mid-session picks the transcript up again over the link the pool dials in
// its place: the refresh after the swap asks the pool for the instance's client anew.
func TestChatRefreshReadsOverTheSwappedLink(t *testing.T) {
	const path = "/home/dev/.claude/projects/-repo/s1.jsonl"
	var mu sync.Mutex
	lines := []string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"hi"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"first"}]}}`,
	}
	answer := func(method string, params json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
		switch method {
		case "machine.exec":
			return hc.ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte("S\t" + path + "\n"))}, nil
		case "file.read":
			var p hc.FileReadParams
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			defer mu.Unlock()
			if p.Path != path {
				return hc.FileReadResult{Text: "{}", First: 1, Last: 1, Lines: 1}, nil
			}
			first := max(p.Offset, 1)
			last := min(first+p.Limit-1, len(lines))
			return hc.FileReadResult{Text: strings.Join(lines[first-1:last], "\n"), First: first, Last: last, Lines: len(lines)}, nil
		}
		return hcAnswer(method)
	}
	links := make(chan *badLink, 4)
	pool, dials := linkPool(t, 500*time.Millisecond, func(int32) io.ReadWriteCloser {
		cli, srv := net.Pipe()
		hc.FakeFramedServerAs(t, srv, "core-test-1", answer, nil)
		l := newBadLink(cli)
		links <- l
		return l
	})
	first := <-links

	var a *App
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a = NewApp(cx)
		return core.View{}
	}, nsgotest.Size(390, 844))
	a.pool = pool
	key := TermKey{InstanceID: "kr", Addr: "t1"}
	a.SeedSnapshots([]InstanceSnapshot{{InstanceID: "kr", InstanceName: "kr", CoreID: "core-test-1", Online: true,
		Terminals: []hc.Terminal{{Address: "t1", Cwd: "/repo", Argv: []string{"claude"}, CreatedMS: 1796090000 * 1000, State: "idle",
			Foreground: &hc.Foreground{PID: 501, Name: "claude", Cwd: "/repo"}}}}})
	resolver := NewTranscriptResolver()
	resolver.SetHome("kr", "", "/home/dev")
	ctrl := NewChatSessionController(nil, key, &appTranscriptBackend{app: a}, resolver, func() string { return "vt" })
	defer ctrl.Close()

	refresh := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return ctrl.RefreshSync(ctx)
	}
	lastText := func() string {
		items := ctrl.Items()
		if len(items) == 0 {
			return ""
		}
		return items[len(items)-1].Text
	}
	if err := refresh(); err != nil || ctrl.Source() != SourceJSONL || lastText() != "first" {
		t.Fatalf("first open: err=%v source=%q last=%q", err, ctrl.Source(), lastText())
	}

	pending := ctrl.beginChatSend("again", "")
	ctrl.confirmSubmission(pending)
	first.mode.Store(linkHole)
	mu.Lock()
	lines = append(lines,
		`{"type":"user","uuid":"u2","message":{"role":"user","content":"again"}}`,
		`{"type":"assistant","uuid":"a2","message":{"role":"assistant","content":[{"type":"text","text":"second"}]}}`)
	mu.Unlock()
	err := refresh()
	t.Logf("refresh on the dead link: %v", err)
	if ctrl.Source() != SourceJSONL || lastText() != "again" || len(ctrl.Items()) != 3 || !ctrl.Items()[2].Optimistic || ctrl.Items()[1].Text != "first" {
		t.Fatalf("dead link: source=%q last=%q, want the transcript kept", ctrl.Source(), lastText())
	}
	waitUntil(t, 5*time.Second, "the pool to dial a new link", func() bool { return dials.Load() == 2 && instanceState(pool, "kr") == stateOnline })

	if err := refresh(); err != nil || lastText() != "second" || len(ctrl.Items()) != 4 || ctrl.Items()[2].Optimistic || ctrl.Items()[2].Text != "again" {
		t.Fatalf("refresh after the swap: err=%v last=%q, want the new reply", err, lastText())
	}
}
