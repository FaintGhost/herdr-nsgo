package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"
)

// A terminal can end before Attach has read its own reply: the core's DATA and CLOSE then wait
// among the early frames. Attach must hand out the bytes and the end, and leave the link usable.
func TestAttachWithEarlyCloseReturnsAndKeepsTheLink(t *testing.T) {
	cliConn, srvConn := net.Pipe()
	defer cliConn.Close()
	fakeFramedServer(t, srvConn, func(method string, params json.RawMessage, writeFrame func(uint32, FrameKind, []byte)) (any, error) {
		if method == "terminal.attach" {
			writeFrame(7, FrameData, []byte("bye"))
			writeFrame(7, FrameClose, nil)
			return AttachResult{Channel: 7, Terminal: Terminal{Address: "t1", Cols: 80, Rows: 24}}, nil
		}
		return map[string]any{}, nil
	}, nil)
	c := NewClient(cliConn)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.HelloFramed(ctx); err != nil {
		t.Fatal(err)
	}
	type attached struct {
		stream *AttachStream
		err    error
	}
	done := make(chan attached, 1)
	go func() {
		stream, _, err := c.Attach(ctx, AttachParams{Terminal: "t1"})
		done <- attached{stream, err}
	}()
	var got attached
	select {
	case got = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Attach never returned")
	}
	if got.err != nil {
		t.Fatalf("Attach: %v", got.err)
	}
	text, err := io.ReadAll(got.stream)
	if err != nil || string(text) != "bye" {
		t.Fatalf("stream = %q, %v; want the early bytes, then its end", text, err)
	}
	c.mu.Lock()
	_, registered := c.streams[7]
	c.mu.Unlock()
	if registered {
		t.Fatal("an ended stream stayed registered")
	}
	if err := c.Call(ctx, "ping", nil, nil); err != nil {
		t.Fatalf("the link is unusable after the early close: %v", err)
	}
}

// Frames that keep coming for a stream closed here are dropped once no call can still claim them.
func TestUnclaimedEarlyFramesAreDropped(t *testing.T) {
	cliConn, srvConn := net.Pipe()
	defer cliConn.Close()
	defer srvConn.Close()
	c := NewClient(cliConn)
	defer c.Close()
	c.dispatchStreamFrame(5, FrameData, []byte("late"))
	c.mu.Lock()
	c.earlySince[5] = time.Now().Add(-2 * earlyFrameWait)
	c.mu.Unlock()
	c.dispatchStreamFrame(6, FrameData, []byte("new"))
	c.mu.Lock()
	_, stale := c.earlyFrames[5]
	fresh := len(c.earlyFrames[6])
	c.mu.Unlock()
	if stale || fresh != 1 {
		t.Fatalf("stale kept = %v, fresh frames = %d; want the stale channel dropped and the new one kept", stale, fresh)
	}
}
