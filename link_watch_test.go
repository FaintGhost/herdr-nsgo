package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// badLink is the phone's end of a link that goes bad without the OS noticing: black-holed (what
// it sends vanishes, nothing arrives) or stuck (what it sends blocks, as on a full send buffer).
type badLink struct {
	net.Conn
	mode   atomic.Int32
	closed chan struct{}
	once   sync.Once
}

const (
	linkFine int32 = iota
	linkHole
	linkStuck
)

func newBadLink(c net.Conn) *badLink { return &badLink{Conn: c, closed: make(chan struct{})} }

func (b *badLink) Write(p []byte) (int, error) {
	switch b.mode.Load() {
	case linkHole:
		return len(p), nil
	case linkStuck:
		<-b.closed
		return 0, net.ErrClosed
	}
	return b.Conn.Write(p)
}

func (b *badLink) Read(p []byte) (int, error) {
	for {
		n, err := b.Conn.Read(p)
		if err != nil || b.mode.Load() == linkFine {
			return n, err
		}
	}
}

func (b *badLink) Close() error {
	b.once.Do(func() { close(b.closed) })
	return b.Conn.Close()
}

// slowWrites lets bytes leave at bps, as a phone's uplink does.
type slowWrites struct {
	net.Conn
	bps float64
}

func (s slowWrites) Write(p []byte) (int, error) {
	time.Sleep(time.Duration(float64(len(p)) / s.bps * float64(time.Second)))
	return s.Conn.Write(p)
}

// hcAnswer is what the fake core answers when a test does not say otherwise.
func hcAnswer(method string) (any, error) {
	switch method {
	case "events.subscribe":
		return hc.SubscribeResult{Seq: 1, Terminals: []hc.Terminal{{Address: "t1", State: "idle"}}}, nil
	case "terminal.list":
		return hc.ListResult{Terminals: []hc.Terminal{{Address: "t1", State: "idle"}}}, nil
	case "machine.list":
		return hc.MachineListResult{}, nil
	case "templates.list":
		return hc.TemplatesResult{}, nil
	case "file.read":
		return hc.FileReadResult{Text: "x", First: 1, Last: 1, Lines: 1}, nil
	}
	return map[string]any{}, nil
}

// hcServer answers framed requests as hc does, each in its own goroutine: measured against a
// local hc, server.status came back in 2ms while a 3s machine.exec ran on the same connection.
func hcServer(t *testing.T, srv net.Conn, answer func(method string) (any, error)) {
	t.Helper()
	if answer == nil {
		answer = hcAnswer
	}
	go func() {
		defer srv.Close()
		br := bufio.NewReader(srv)
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var hello struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(line, &hello)
		resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": hello.ID, "result": map[string]any{
			"generation": 1, "framed": true, "core": map[string]any{"id": "core-test-1", "name": "test-core"},
		}})
		if _, err := srv.Write(append(resp, '\n')); err != nil {
			return
		}
		var mu sync.Mutex
		for {
			ch, kind, body, err := hc.ReadRawFrame(br)
			if err != nil {
				return
			}
			if ch != 0 || kind != hc.FrameData {
				continue
			}
			var req struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(body, &req) != nil {
				continue
			}
			go func() {
				msg := map[string]any{"jsonrpc": "2.0", "id": req.ID}
				if res, err := answer(req.Method); err != nil {
					msg["error"] = map[string]any{"code": -32000, "message": err.Error()}
				} else {
					msg["result"] = res
				}
				out, _ := json.Marshal(msg)
				mu.Lock()
				_ = hc.WriteRawFrame(srv, 0, hc.FrameData, out)
				mu.Unlock()
			}()
		}
	}()
}

func instanceState(p *CorePool, id string) string {
	for _, s := range p.Snapshots() {
		if s.InstanceID == id {
			return s.State
		}
	}
	return ""
}

func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting for %s after %v", what, d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// linkPool runs one instance over the links dial makes, the nth for the nth dial, with the
// pool's watchdog window set to deadAfter and no route probes, and waits until it is online.
func linkPool(t *testing.T, deadAfter time.Duration, dial func(n int32) io.ReadWriteCloser) (*CorePool, *atomic.Int32) {
	t.Helper()
	dials := new(atomic.Int32)
	pool := NewCorePool(func(context.Context, hc.Host) (io.ReadWriteCloser, error) {
		return dial(dials.Add(1)), nil
	}, nil)
	pool.linkDeadAfter = deadAfter
	pool.probeLoopOff = true
	t.Cleanup(pool.Close)
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: "kr:22", User: "root"}})
	waitUntil(t, 5*time.Second, "the instance to come online", func() bool { return instanceState(pool, "kr") == stateOnline })
	return pool, dials
}

// badLinks dials pipes to a default hcServer and hands each phone end to the test.
func badLinks(t *testing.T) (func(int32) io.ReadWriteCloser, chan *badLink) {
	links := make(chan *badLink, 8)
	return func(int32) io.ReadWriteCloser {
		cli, srv := net.Pipe()
		hcServer(t, srv, nil)
		l := newBadLink(cli)
		links <- l
		return l
	}, links
}

// A link that goes silent without an error (a dead route, a socket left half-open by sleep) must
// not keep the phone "connected". A read that gives up still leaves the link owing an answer; the
// pool drops the link within the window and dials again.
func TestSilentLinkIsDroppedAndRedialed(t *testing.T) {
	dial, links := badLinks(t)
	pool, dials := linkPool(t, 500*time.Millisecond, dial)
	(<-links).mode.Store(linkHole)
	went := time.Now()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, err := pool.ClientFor("kr").FileRead(ctx, hc.FileReadParams{Path: "/x", Limit: 1})
	cancel()
	if err == nil {
		t.Fatal("a read over a silent link succeeded")
	}
	waitUntil(t, 3*time.Second, "the pool to drop the silent link", func() bool { return instanceState(pool, "kr") != stateOnline })
	t.Logf("dropped %v after the link went silent", time.Since(went).Round(10*time.Millisecond))
	waitUntil(t, 5*time.Second, "a fresh link", func() bool { return instanceState(pool, "kr") == stateOnline && dials.Load() == 2 })
}

// A link that stops taking our bytes blocks the write that holds the connection, and its call's
// deadline cannot reach a blocked write. The call must still end within the window and the pool
// must dial again.
func TestStuckWriteIsDroppedAndRedialed(t *testing.T) {
	dial, links := badLinks(t)
	pool, dials := linkPool(t, 500*time.Millisecond, dial)
	(<-links).mode.Store(linkStuck)
	went := time.Now()

	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := pool.ClientFor("kr").FileRead(ctx, hc.FileReadParams{Path: "/x", Limit: 1})
		done <- err
	}()
	select {
	case err := <-done:
		t.Logf("the stuck read ended %v after the link stuck: %v", time.Since(went).Round(10*time.Millisecond), err)
	case <-time.After(3 * time.Second):
		t.Fatal("a read stuck in its write was still waiting 3s later")
	}
	waitUntil(t, 5*time.Second, "a fresh link", func() bool { return instanceState(pool, "kr") == stateOnline && dials.Load() == 2 })
}

// keepsLink fails when the instance left its first link.
func keepsLink(t *testing.T, pool *CorePool, dials *atomic.Int32, c *hc.Client) {
	t.Helper()
	if s := instanceState(pool, "kr"); s != stateOnline || dials.Load() != 1 || pool.ClientFor("kr") != c {
		t.Fatalf("a healthy slow link was dropped: state=%q dials=%d same client=%v", s, dials.Load(), pool.ClientFor("kr") == c)
	}
}

// An answer the core takes several windows to give must not cost a link that answers everything else.
func TestSlowAnswerKeepsTheLink(t *testing.T) {
	pool, dials := linkPool(t, 500*time.Millisecond, func(int32) io.ReadWriteCloser {
		cli, srv := net.Pipe()
		hcServer(t, srv, func(method string) (any, error) {
			if method == "file.read" {
				time.Sleep(1500 * time.Millisecond)
			}
			return hcAnswer(method)
		})
		return cli
	})
	c := pool.ClientFor("kr")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.FileRead(ctx, hc.FileReadParams{Path: "/x", Limit: 1}); err != nil {
		t.Fatalf("a slow answer failed: %v", err)
	}
	keepsLink(t, pool, dials, c)
}

// A reply still arriving over a slow link proves the link alive for as long as it takes.
func TestLongReplyKeepsTheLink(t *testing.T) {
	text := strings.Repeat("x", 400_000)
	pool, dials := linkPool(t, 500*time.Millisecond, func(int32) io.ReadWriteCloser {
		cli, srv := weakPipe(weakLink{RTT: 20 * time.Millisecond, BytesPS: 200_000})
		hcServer(t, srv, func(method string) (any, error) {
			if method == "file.read" {
				return hc.FileReadResult{Text: text, First: 1, Last: 1, Lines: 1}, nil
			}
			return hcAnswer(method)
		})
		return cli
	})
	c := pool.ClientFor("kr")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	res, err := c.FileRead(ctx, hc.FileReadParams{Path: "/x", Limit: 1})
	if err != nil || len(res.Text) != len(text) {
		t.Fatalf("a long reply failed: %d bytes, %v", len(res.Text), err)
	}
	if took := time.Since(start); took < 1500*time.Millisecond {
		t.Fatalf("the reply took %v, too short to outlast the window", took)
	}
	keepsLink(t, pool, dials, c)
}

// An upload still leaving over a slow uplink proves the link alive for as long as it takes.
func TestLongUploadKeepsTheLink(t *testing.T) {
	data := make([]byte, 300_000)
	pool, dials := linkPool(t, 500*time.Millisecond, func(int32) io.ReadWriteCloser {
		cli, srv := net.Pipe()
		hcServer(t, srv, func(method string) (any, error) {
			if method == "terminal.put" {
				return hc.PutResult{Path: "/tmp/a.png", Bytes: len(data)}, nil
			}
			return hcAnswer(method)
		})
		return slowWrites{Conn: cli, bps: 200_000}
	})
	c := pool.ClientFor("kr")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	// A relayed terminal takes the whole file in one terminal.put.
	if _, err := c.PutFile(ctx, "mac/t1", "a.png", data); err != nil {
		t.Fatalf("a long upload failed: %v", err)
	}
	if took := time.Since(start); took < 1500*time.Millisecond {
		t.Fatalf("the upload took %v, too short to outlast the window", took)
	}
	keepsLink(t, pool, dials, c)
}

// A wake (resume, a network change, pull to refresh) must not close a link that is slow but
// answers: on a 600ms link, a read in flight when the wake comes completes over the same link.
func TestWakeKeepsASlowLink(t *testing.T) {
	pool, dials := linkPool(t, hc.DefaultLinkDeadAfter, func(int32) io.ReadWriteCloser {
		cli, srv := weakPipe(weakLink{RTT: 600 * time.Millisecond, BytesPS: 1e8})
		hcServer(t, srv, nil)
		return cli
	})
	c := pool.ClientFor("kr")
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := c.FileRead(ctx, hc.FileReadParams{Path: "/x", Limit: 1})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	pool.WakeAll()
	if err := <-done; err != nil {
		t.Fatalf("a read in flight on a 600ms link failed after a wake: %v", err)
	}
	keepsLink(t, pool, dials, c)
}

// A wake still drops a link that went silent while the phone slept: the resync it sends leaves
// the link owing an answer.
func TestWakeDropsASilentLink(t *testing.T) {
	dial, links := badLinks(t)
	pool, dials := linkPool(t, 500*time.Millisecond, dial)
	(<-links).mode.Store(linkHole)
	pool.WakeAll()
	waitUntil(t, 3*time.Second, "the wake to drop the silent link and dial again", func() bool {
		return instanceState(pool, "kr") == stateOnline && dials.Load() == 2
	})
}

// A hello slower than half the window must not bring the watchdog's ping onto the line before the
// link has switched to frames: the link must come up and carry a call.
func TestSlowHelloComesUp(t *testing.T) {
	pool, dials := linkPool(t, 500*time.Millisecond, func(int32) io.ReadWriteCloser {
		cli, srv := weakPipe(weakLink{RTT: 400 * time.Millisecond, BytesPS: 1e8})
		hcServer(t, srv, nil)
		return cli
	})
	c := pool.ClientFor("kr")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.FileRead(ctx, hc.FileReadParams{Path: "/x", Limit: 1}); err != nil {
		t.Fatalf("a read after a slow hello failed: %v", err)
	}
	keepsLink(t, pool, dials, c)
}
