package main

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

func TestNativeImageMarker(t *testing.T) {
	for kind, want := range map[string]string{
		"claude":      "[Image #",
		"codex":       "[Image #",
		"antigravity": "media attached",
		"pi":          "",
		"omp":         "",
		"":            "",
	} {
		if got := nativeImageMarker(kind); got != want {
			t.Errorf("nativeImageMarker(%q) = %q, want %q", kind, got, want)
		}
	}
}

// fakeImageCore is a core whose claude terminal shows screen once a pasted image path arrives.
func fakeImageCore(t *testing.T, screen string) (*hc.Client, func() []string) {
	return imageCoreWithState(t, screen, func(term hc.Terminal, pasted bool) hc.Terminal { return term })
}

func imageCoreWithState(t *testing.T, screen string, state func(hc.Terminal, bool) hc.Terminal) (*hc.Client, func() []string) {
	t.Helper()
	cli, srv := net.Pipe()
	var mu sync.Mutex
	var typed []string
	pasted := false
	term := hc.Terminal{Address: "t1", State: "idle", Cols: 100, Rows: 30, Status: &hc.Status{State: "idle", App: "claude"}}
	hc.FakeFramedServer(t, srv, func(method string, _ json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
		switch method {
		case "terminal.get":
			return state(term, pasted), nil
		case "terminal.attach":
			return hc.AttachResult{Channel: 7, Terminal: state(term, pasted)}, nil
		case "terminal.read":
			mu.Lock()
			defer mu.Unlock()
			if pasted {
				return hc.ReadResult{Text: "❯ " + screen}, nil
			}
			return hc.ReadResult{Text: "❯ "}, nil
		}
		return map[string]any{}, nil
	}, func(_ uint32, _ hc.FrameKind, body []byte) {
		if len(body) == 0 {
			return // the stream closing, not input
		}
		mu.Lock()
		defer mu.Unlock()
		typed = append(typed, string(body))
		if strings.Contains(string(body), ".png") {
			pasted = true
		}
	})
	c := hc.NewClient(cli)
	t.Cleanup(func() { c.Close() })
	if _, err := c.HelloFramed(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), typed...)
	}
}

func TestImageReceiptBeforeCallback(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.lastLine = 10
	before := c.sendBoundary()
	c.lastLine = 11
	c.parsedItems = []ChatTurnItem{{ID: "u11", Role: RoleUser, SourceLine: 11, Text: "[图片附件]\n确认图片"}}
	id := c.recordAttachment(before, "确认图片", 1, "")
	c.confirmSubmission(id)
	if len(c.Items()) != 1 || c.Items()[0].Optimistic {
		t.Fatal("fast image echo left a duplicate")
	}
}

func TestImageReceiptRequiresExactCaption(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.lastLine = 11
	c.parsedItems = []ChatTurnItem{{ID: "u11", Role: RoleUser, SourceLine: 11, Text: "[图片附件]\n这是新图片"}}
	c.recordAttachment(c.sendBoundary(), "新图片", 1, "")
	c.parsedItems = append(c.parsedItems, ChatTurnItem{ID: "u12", Role: RoleUser, SourceLine: 12, Text: "[图片附件]\n这是另一张新图片"})
	c.rebuildMergedLocked()
	if len(c.optimistic) != 1 {
		t.Fatal("a caption substring acknowledged an unrelated image")
	}
}

func TestSubmitChatImageStartup(t *testing.T) {
	c, typed := imageCoreWithState(t, "probe.png", func(term hc.Terminal, _ bool) hc.Terminal {
		term.Status = nil
		term.State = "live"
		term.Argv = []string{"codex"}
		return term
	})
	if _, err := submitChatImage(t.Context(), c, "t1", "/tmp/probe.png", "text", "codex", chatNormal); err == nil || len(typed()) != 0 {
		t.Fatal("typed into the startup screen")
	}
}

func TestSubmitChatImageChangedDialog(t *testing.T) {
	c, typed := imageCoreWithState(t, "[Image #1]", func(term hc.Terminal, pasted bool) hc.Terminal {
		if pasted {
			term.Status = &hc.Status{State: "blocked", Kind: "permission", App: "claude"}
		}
		return term
	})
	_, err := submitChatImage(t.Context(), c, "t1", "/tmp/probe.png", "text", "claude", chatNormal)
	if _, e := c.Get(t.Context(), "t1"); e != nil {
		t.Fatal(e)
	}
	if err == nil || len(typed()) != 1 {
		t.Fatalf("must not confirm permission after paste, sent %q, err=%v", typed(), err)
	}
}

func waitTyped(t *testing.T, typed func() []string, n int) []string {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if got := typed(); len(got) >= n {
			return got
		}
	}
	return typed()
}

// The path goes in alone so the TUI turns it into an attachment; the words and the submit key follow.
func TestSubmitChatImagePastesPathThenText(t *testing.T) {
	c, typed := fakeImageCore(t, "[Image #1]")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	native, err := submitChatImage(ctx, c, "t1", "/tmp/shot.png", "这是什么报错", "claude", chatNormal)
	if err != nil || !native {
		t.Fatalf("native=%v err=%v", native, err)
	}
	got := waitTyped(t, typed, 2)
	want := []string{"\x1b[200~/tmp/shot.png\x1b[201~", "\x1b[200~这是什么报错\x1b[201~\r"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// Without the attachment marker the path stays in the message as text, which the agent can still read.
func TestSubmitChatImageFallsBackToPathText(t *testing.T) {
	prev := nativeImageWait
	nativeImageWait = 150 * time.Millisecond
	t.Cleanup(func() { nativeImageWait = prev })
	c, typed := fakeImageCore(t, "/tmp/shot.png")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	native, err := submitChatImage(ctx, c, "t1", "/tmp/shot.png", "", "claude", chatNormal)
	if err != nil || native {
		t.Fatalf("native=%v err=%v", native, err)
	}
	if got := waitTyped(t, typed, 2); len(got) != 2 || got[1] != "\r" {
		t.Fatalf("typed %q: an empty prompt still submits after the path", got)
	}
}

// A sent image matches its transcript echo, which shows the image as [图片附件] next to the words.
func TestOptimisticImageMessageMatchesTranscriptEcho(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.lastLine = 10
	c.recordAttachment(c.sendBoundary(), "这是什么报错", 1, "")
	c.parsedItems = []ChatTurnItem{{ID: "u11", Role: RoleUser, Text: "[Image #1] 这是什么报错\n[图片附件]", SourceLine: 11}}
	c.rebuildMergedLocked()
	if len(c.optimistic) != 0 {
		t.Fatal("optimistic image message did not match its transcript echo")
	}
}

// When the paste lands nowhere visible (a dialog took the input), nothing is submitted: Enter would answer
// the dialog instead of sending the message.
func TestSubmitChatImageStopsWhenInputWentElsewhere(t *testing.T) {
	prev := nativeImageWait
	nativeImageWait = 150 * time.Millisecond
	t.Cleanup(func() { nativeImageWait = prev })
	c, typed := fakeImageCore(t, "Hooks need review · enter confirm · esc skip")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := submitChatImage(ctx, c, "t1", "/tmp/shot.png", "看看", "claude", chatNormal); err == nil {
		t.Fatal("expected an error when the pasted image is nowhere on screen")
	}
	time.Sleep(100 * time.Millisecond)
	if got := typed(); len(got) != 1 {
		t.Fatalf("typed %q: only the path paste may reach the terminal", got)
	}
}
