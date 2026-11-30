package main

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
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
func fakeImageCore(t *testing.T, screen string) (*Client, func() []string) {
	t.Helper()
	cli, srv := net.Pipe()
	var mu sync.Mutex
	var typed []string
	pasted := false
	term := Terminal{Address: "t1", State: "idle", Cols: 100, Rows: 30, Status: &Status{State: "idle", App: "claude"}}
	fakeFramedServer(t, srv, func(method string, _ json.RawMessage, _ func(uint32, FrameKind, []byte)) (any, error) {
		switch method {
		case "terminal.get":
			return term, nil
		case "terminal.attach":
			return AttachResult{Channel: 7, Terminal: term}, nil
		case "terminal.read":
			mu.Lock()
			defer mu.Unlock()
			if pasted {
				return ReadResult{Text: "❯ " + screen}, nil
			}
			return ReadResult{Text: "❯ "}, nil
		}
		return map[string]any{}, nil
	}, func(_ uint32, _ FrameKind, body []byte) {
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
	c := NewClient(cli)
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
	native, err := c.submitChatImage(ctx, "t1", "/tmp/shot.png", "这是什么报错", "claude", chatNormal)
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
	native, err := c.submitChatImage(ctx, "t1", "/tmp/shot.png", "", "claude", chatNormal)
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
	c.beginChatImageSend("这是什么报错", "shot.png", "")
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
	if _, err := c.submitChatImage(ctx, "t1", "/tmp/shot.png", "看看", "claude", chatNormal); err == nil {
		t.Fatal("expected an error when the pasted image is nowhere on screen")
	}
	time.Sleep(100 * time.Millisecond)
	if got := typed(); len(got) != 1 {
		t.Fatalf("typed %q: only the path paste may reach the terminal", got)
	}
}
