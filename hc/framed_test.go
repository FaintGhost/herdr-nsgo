package hc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"
)

func TestFramedEventLinesAndCredit(t *testing.T) {
	conn, srv := net.Pipe()
	client := NewClient(conn)
	defer client.Close()
	const channel = 7
	credits := make(chan uint32, 4)
	FakeFramedServer(t, srv, func(_ string, _ json.RawMessage, write func(uint32, FrameKind, []byte)) (any, error) {
		// Arrival before the subscribe reply, one split status and two events in one DATA frame.
		write(channel, FrameData, []byte(`{"method":"event","params":{"type":"sta`))
		batch := []byte("tus\",\"terminal\":\"mac/t1\"}}\n{\"method\":\"event\",\"params\":{\"type\":\"removed\",\"terminal\":\"mac/t2\"}}\n")
		write(channel, FrameData, append(batch, bytes.Repeat([]byte{'\n'}, 32<<10)...))
		return map[string]any{"channel": channel}, nil
	}, func(ch uint32, kind FrameKind, body []byte) {
		if ch == channel && kind == FrameCredit {
			credits <- binary.LittleEndian.Uint32(body)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	events := make(chan Event, 4)
	client.OnEvent(func(ev Event) { events <- ev })
	if _, err := client.HelloFramed(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Subscribe(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"status:mac/t1", "removed:mac/t2"} {
		select {
		case ev := <-events:
			if ev.Type+":"+ev.Terminal != want {
				t.Fatalf("event = %+v, want %s", ev, want)
			}
		case <-ctx.Done():
			t.Fatal("missing event", want)
		}
	}
	for range 2 {
		select {
		case n := <-credits:
			if n < 32<<10 {
				t.Fatalf("credit = %d", n)
			}
		case <-ctx.Done():
			t.Fatal("missing event channel credit")
		}
	}
}

func TestFramedMuxRoundTripAndAttach(t *testing.T) {
	cliConn, srvConn := net.Pipe()
	defer cliConn.Close()

	gotInput := make(chan []byte, 4)
	gotResize := make(chan [2]uint16, 4)
	gotClose := make(chan uint32, 4)

	FakeFramedServer(t, srvConn, func(method string, params json.RawMessage, writeFrame func(uint32, FrameKind, []byte)) (any, error) {
		switch method {
		case "terminal.attach":
			go func() {
				time.Sleep(10 * time.Millisecond)
				var sz [4]byte
				binary.LittleEndian.PutUint16(sz[0:2], 80)
				binary.LittleEndian.PutUint16(sz[2:4], 24)
				writeFrame(1, FrameResize, sz[:])
				writeFrame(1, FrameData, []byte("\x1b[32mhello-vt\x1b[0m"))
			}()
			return AttachResult{
				Channel:             1,
				ResizeNotifications: true,
				AutomaticInput:      true,
				Terminal:            Terminal{Address: "t1", Name: "dev", Cols: 80, Rows: 24},
			}, nil
		case "events.subscribe":
			ch := uint32(2)
			go func() {
				time.Sleep(15 * time.Millisecond)
				ev, _ := json.Marshal(Event{Type: "status", Terminal: "t1", Seq: 2})
				writeFrame(ch, FrameData, ev)
			}()
			return SubscribeResult{
				Channel:   &ch,
				Seq:       1,
				Terminals: []Terminal{{Address: "t1", Name: "dev"}},
			}, nil
		}
		return map[string]any{}, nil
	}, func(ch uint32, kind FrameKind, body []byte) {
		switch kind {
		case FrameData:
			gotInput <- append([]byte(nil), body...)
		case FrameResize:
			if len(body) == 4 {
				gotResize <- [2]uint16{binary.LittleEndian.Uint16(body[0:2]), binary.LittleEndian.Uint16(body[2:4])}
			}
		case FrameClose:
			gotClose <- ch
		}
	})

	c := NewClient(cliConn)
	defer c.Close()

	evCh := make(chan Event, 4)
	c.OnEvent(func(ev Event) { evCh <- ev })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hello, err := c.HelloFramed(ctx)
	if err != nil {
		t.Fatalf("HelloFramed: %v", err)
	}
	if !hello.Framed || hello.Core.ID != "core-test-1" {
		t.Fatalf("unexpected hello: %+v", hello)
	}

	sub, err := c.Subscribe(ctx)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if len(sub.Terminals) != 1 {
		t.Fatalf("want 1 terminal in snapshot, got %d", len(sub.Terminals))
	}

	stream, _, err := c.Attach(ctx, AttachParams{
		Terminal:            "t1",
		Cols:                58,
		Rows:                32,
		History:             100,
		Observe:             true,
		ResizeNotifications: true,
	})
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}

	resizedCh := make(chan [2]int, 2)
	stream.OnResize(func(cols, rows int) { resizedCh <- [2]int{cols, rows} })

	readBuf := make([]byte, 64)
	n, err := stream.Read(readBuf)
	if err != nil {
		t.Fatalf("stream.Read: %v", err)
	}
	if string(readBuf[:n]) != "\x1b[32mhello-vt\x1b[0m" {
		t.Fatalf("got VT %q", string(readBuf[:n]))
	}

	if _, err := stream.Write([]byte("ls\r")); err != nil {
		t.Fatalf("stream.Write: %v", err)
	}
	if err := stream.Resize(60, 30); err != nil {
		t.Fatalf("stream.Resize: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("stream.Close: %v", err)
	}

	select {
	case in := <-gotInput:
		if string(in) != "ls\r" {
			t.Errorf("server got input %q, want ls\\r", in)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for input frame")
	}
	select {
	case sz := <-gotResize:
		if sz != [2]uint16{60, 30} {
			t.Errorf("server got resize %v, want [60 30]", sz)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for resize frame")
	}
	select {
	case ch := <-gotClose:
		if ch != 1 {
			t.Errorf("server got close on ch %d, want 1", ch)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for close frame")
	}
	select {
	case ev := <-evCh:
		if ev.Type != "status" || ev.Terminal != "t1" {
			t.Errorf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for subscribed framed event")
	}
}

func TestPutFileChunked(t *testing.T) {
	cliConn, srvConn := net.Pipe()
	defer cliConn.Close()

	var received bytes.Buffer
	var chunks int
	var transferID string

	FakeFramedServer(t, srvConn, func(method string, params json.RawMessage, _ func(uint32, FrameKind, []byte)) (any, error) {
		switch method {
		case "terminal.put_begin":
			var p struct {
				Terminal string `json:"terminal"`
				Name     string `json:"name"`
				Bytes    int    `json:"bytes"`
				Transfer string `json:"transfer"`
			}
			_ = json.Unmarshal(params, &p)
			transferID = p.Transfer
			if len(transferID) < 16 || len(transferID) > 64 {
				t.Errorf("invalid transfer id len: %d", len(transferID))
			}
			return map[string]any{"transfer": transferID}, nil
		case "terminal.put_chunk":
			var p struct {
				Transfer string `json:"transfer"`
				Offset   int    `json:"offset"`
				Data     string `json:"data"`
			}
			_ = json.Unmarshal(params, &p)
			if p.Offset != received.Len() {
				t.Errorf("chunk offset = %d, want %d", p.Offset, received.Len())
			}
			raw, err := base64.StdEncoding.DecodeString(p.Data)
			if err != nil {
				t.Errorf("bad base64: %v", err)
			}
			received.Write(raw)
			chunks++
			return map[string]any{"received": received.Len()}, nil
		case "terminal.put_finish":
			return PutResult{Path: "/tmp/herdr-put/shot.png", Bytes: received.Len()}, nil
		}
		return map[string]any{}, nil
	}, nil)

	c := NewClient(cliConn)
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.HelloFramed(ctx); err != nil {
		t.Fatalf("HelloFramed: %v", err)
	}

	payload := bytes.Repeat([]byte("ABCD"), 40*1024) // 160 KiB -> 3 chunks (64 + 64 + 32)
	res, err := c.PutFile(ctx, "t1", "shot.png", payload)
	if err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	if chunks != 3 {
		t.Errorf("chunks = %d, want 3", chunks)
	}
	if !bytes.Equal(received.Bytes(), payload) {
		t.Errorf("reassembled payload mismatch: got %d bytes, want %d", received.Len(), len(payload))
	}
	if res.Path != "/tmp/herdr-put/shot.png" || res.Bytes != len(payload) {
		t.Errorf("unexpected PutResult: %+v", res)
	}
}

// A stream closed while its link dies does not hang either side: the stream's CLOSE write fails and
// ends the link, while the link's end closes that same stream.
func TestStreamCloseRacingLinkEndDoesNotHang(t *testing.T) {
	for i := 0; i < 500; i++ {
		cli, srv := net.Pipe()
		c := NewClientDeadAfter(cli, time.Hour)
		st := newAttachStream(c, 7)
		c.mu.Lock()
		c.streams[7] = st
		c.mu.Unlock()
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); <-start; st.Close() }()
		go func() { defer wg.Done(); <-start; srv.Close() }()
		close(start)
		done := make(chan struct{})
		go func() { wg.Wait(); c.Close(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d: closing a stream while its link ended hung", i)
		}
	}
}
