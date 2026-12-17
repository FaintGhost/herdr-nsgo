package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// weakLink models a cross-border link: a round trip, a shared bandwidth and a
// per-packet loss rate whose cost is one extra round trip (fast retransmit).
// It is a model for relative comparisons, not a measurement of a real phone.
type weakLink struct {
	Name     string
	RTT      time.Duration
	BytesPS  float64 // bytes per second
	LossRate float64 // per 1460-byte packet
}

var (
	weakLinkA = weakLink{Name: "A 250ms/2Mbps/1%", RTT: 250 * time.Millisecond, BytesPS: 2e6 / 8, LossRate: 0.01}
	weakLinkB = weakLink{Name: "B 400ms/1Mbps/3%", RTT: 400 * time.Millisecond, BytesPS: 1e6 / 8, LossRate: 0.03}
)

const weakLinkPacket = 1460

// linkClock serializes transfers on one link so concurrent calls share bandwidth
// while their latencies overlap.
type linkClock struct {
	link   weakLink
	mu     sync.Mutex
	freeAt time.Time
	rng    *rand.Rand
}

func newLinkClock(link weakLink, seed int64) *linkClock {
	return &linkClock{link: link, rng: rand.New(rand.NewSource(seed))}
}

// cost returns how long one request/response exchange of reqBytes and respBytes
// takes when it starts at `start`. Transfer time is queued behind other
// in-flight transfers; propagation (RTT) overlaps freely.
func (c *linkClock) cost(start time.Time, reqBytes, respBytes int) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := reqBytes + respBytes
	xfer := time.Duration(float64(total) / c.link.BytesPS * float64(time.Second))
	arrive := start.Add(c.link.RTT / 2)
	begin := arrive
	if c.freeAt.After(begin) {
		begin = c.freeAt
	}
	c.freeAt = begin.Add(xfer)
	end := c.freeAt.Add(c.link.RTT / 2)
	packets := (total + weakLinkPacket - 1) / weakLinkPacket
	for i := 0; i < packets; i++ {
		if c.rng.Float64() < c.link.LossRate {
			end = end.Add(c.link.RTT)
		}
	}
	return end.Sub(start)
}

// weakTranscriptBackend charges every TranscriptBackend call to a linkClock and
// counts round trips and bytes.
type weakTranscriptBackend struct {
	inner TranscriptBackend
	clock *linkClock

	calls     atomic.Int64
	bytesDown atomic.Int64
	inFlight  atomic.Int64
	maxPar    atomic.Int64
	seqMu     sync.Mutex
	seqRTs    int // round trips that did not overlap another call
	lastEnd   time.Time
}

func newWeakTranscriptBackend(inner TranscriptBackend, link weakLink) *weakTranscriptBackend {
	return &weakTranscriptBackend{inner: inner, clock: newLinkClock(link, 7)}
}

func jsonLen(v any) int {
	b, _ := json.Marshal(v)
	return len(b) + 9 // framed header
}

func (w *weakTranscriptBackend) charge(ctx context.Context, reqBytes, respBytes int) error {
	start := time.Now()
	n := w.inFlight.Add(1)
	defer w.inFlight.Add(-1)
	for {
		m := w.maxPar.Load()
		if n <= m || w.maxPar.CompareAndSwap(m, n) {
			break
		}
	}
	w.calls.Add(1)
	w.bytesDown.Add(int64(respBytes))
	w.seqMu.Lock()
	if !start.Before(w.lastEnd) {
		w.seqRTs++
	}
	w.seqMu.Unlock()
	d := w.clock.cost(start, reqBytes, respBytes)
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
	}
	w.seqMu.Lock()
	if end := time.Now(); end.After(w.lastEnd) {
		w.lastEnd = end
	}
	w.seqMu.Unlock()
	return nil
}

// sequentialRoundTrips counts calls that started only after every earlier call had ended.
func (w *weakTranscriptBackend) sequentialRoundTrips() int {
	w.seqMu.Lock()
	defer w.seqMu.Unlock()
	return w.seqRTs
}

func (w *weakTranscriptBackend) FindTerminal(key TermKey) (AggregatedTerminal, bool) {
	return w.inner.FindTerminal(key)
}

func (w *weakTranscriptBackend) FileRead(ctx context.Context, id string, p hc.FileReadParams) (hc.FileReadResult, error) {
	res, err := w.inner.FileRead(ctx, id, p)
	if cerr := w.charge(ctx, jsonLen(p)+40, len(res.Text)+64); cerr != nil {
		return hc.FileReadResult{}, cerr
	}
	return res, err
}

func (w *weakTranscriptBackend) MachineExec(ctx context.Context, id string, p hc.ExecParams) (hc.ExecResult, error) {
	res, err := w.inner.MachineExec(ctx, id, p)
	if cerr := w.charge(ctx, jsonLen(p)+40, len(res.Stdout)+len(res.Stderr)+96); cerr != nil {
		return hc.ExecResult{}, cerr
	}
	return res, err
}

func (w *weakTranscriptBackend) ReadTerminal(ctx context.Context, key TermKey, lines int) (hc.ReadResult, error) {
	res, err := w.inner.ReadTerminal(ctx, key, lines)
	if cerr := w.charge(ctx, 96, len(res.Text)+64); cerr != nil {
		return hc.ReadResult{}, cerr
	}
	return res, err
}

// realisticClaudeTranscript builds a Claude JSONL of n turns whose sizes follow
// real sessions: most lines are a few hundred bytes, every fifth turn runs a
// tool with a long output, and one line near the end carries a base64 image.
func realisticClaudeTranscript(turns int) []string {
	out := make([]string, 0, turns*3)
	big := strings.Repeat("ok  \tgithub.com/x/y\t0.412s coverage: 81.2% of statements\n", 260) // ~14 KB
	img := strings.Repeat("iVBORw0KGgo", 6000)                                                 // ~66 KB
	ts := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	stamp := func() string { ts = ts.Add(7 * time.Second); return ts.Format(time.RFC3339Nano) }
	for i := 1; i <= turns; i++ {
		user := fmt.Sprintf(`{"type":"user","uuid":"u%d","timestamp":%q,"message":{"role":"user","content":"please look at step %d"}}`, i, stamp(), i)
		if i == turns-2 {
			user = fmt.Sprintf(`{"type":"user","uuid":"u%d","timestamp":%q,"message":{"role":"user","content":[{"type":"text","text":"see screenshot"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":%q}}]}}`, i, stamp(), img)
		}
		out = append(out, user)
		if i%5 == 0 {
			out = append(out,
				fmt.Sprintf(`{"type":"assistant","uuid":"a%dt","timestamp":%q,"message":{"id":"m%dt","model":"claude-opus-4-7","role":"assistant","content":[{"type":"tool_use","id":"tu%d","name":"Bash","input":{"command":"go test ./...","description":"run tests"}}]}}`, i, stamp(), i, i),
				fmt.Sprintf(`{"type":"user","uuid":"r%d","timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu%d","content":%q}]}}`, i, stamp(), i, big),
			)
		}
		out = append(out, fmt.Sprintf(`{"type":"assistant","uuid":"a%d","timestamp":%q,"message":{"id":"m%d","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"Step %d is done. I changed the parser so that it keeps the reading position and added a test for the empty case."}]}}`, i, stamp(), i, i))
	}
	return out
}

func TestWeakLinkChargesRoundTripAndBandwidth(t *testing.T) {
	lossless := weakLink{RTT: 200 * time.Millisecond, BytesPS: 100_000}
	c := newLinkClock(lossless, 1)
	t0 := time.Unix(0, 0)
	// 50 KB at 100 KB/s = 500 ms transfer + 200 ms round trip.
	if got := c.cost(t0, 0, 50_000); got != 700*time.Millisecond {
		t.Fatalf("single exchange: got %v, want 700ms", got)
	}
	// A second exchange started at the same instant queues behind the first
	// transfer (which ends at t0+600ms) but still overlaps its propagation.
	c2 := newLinkClock(lossless, 1)
	_ = c2.cost(t0, 0, 50_000)
	if got := c2.cost(t0, 0, 50_000); got != 1200*time.Millisecond {
		t.Fatalf("concurrent exchange: got %v, want 1.2s", got)
	}
	// Every lost packet costs one extra round trip.
	lossy := newLinkClock(weakLink{RTT: 200 * time.Millisecond, BytesPS: 1e15, LossRate: 1}, 1)
	if got := lossy.cost(t0, 0, 3*weakLinkPacket); got != 800*time.Millisecond {
		t.Fatalf("lossy exchange: got %v, want 800ms (1 RTT + 3 retransmits)", got)
	}
}

// weakPipe returns two connected ends whose traffic crosses `link` in both
// directions: each chunk is delivered after half a round trip plus its
// transfer time (queued per direction), plus one round trip per lost packet.
// Delivery is pipelined, so later chunks do not wait for earlier sleeps.
func weakPipe(link weakLink) (client, server net.Conn) {
	cA, cB := net.Pipe() // client <-> relay
	sA, sB := net.Pipe() // relay <-> server
	relay := func(src, dst net.Conn, seed int64) {
		type chunk struct {
			at   time.Time
			data []byte
		}
		q := make(chan chunk, 1024)
		go func() {
			defer dst.Close()
			for c := range q {
				if d := time.Until(c.at); d > 0 {
					time.Sleep(d)
				}
				if _, err := dst.Write(c.data); err != nil {
					return
				}
			}
		}()
		rng := rand.New(rand.NewSource(seed))
		var freeAt time.Time
		buf := make([]byte, 32*1024)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				now := time.Now()
				xfer := time.Duration(float64(n) / link.BytesPS * float64(time.Second))
				begin := now
				if freeAt.After(begin) {
					begin = freeAt
				}
				freeAt = begin.Add(xfer)
				at := freeAt.Add(link.RTT / 2)
				for i := 0; i < (n+weakLinkPacket-1)/weakLinkPacket; i++ {
					if rng.Float64() < link.LossRate {
						at = at.Add(link.RTT)
					}
				}
				q <- chunk{at: at, data: append([]byte(nil), buf[:n]...)}
			}
			if err != nil {
				close(q)
				return
			}
		}
	}
	go relay(cB, sA, 11)
	go relay(sA, cB, 13)
	return cA, sB
}

func TestWeakPipeDelaysByHalfRoundTripPlusTransfer(t *testing.T) {
	cli, srv := weakPipe(weakLink{RTT: 200 * time.Millisecond, BytesPS: 100_000})
	defer cli.Close()
	defer srv.Close()
	payload := make([]byte, 20_000) // 200 ms at 100 KB/s
	go func() { _, _ = srv.Write(payload) }()
	start := time.Now()
	got := 0
	buf := make([]byte, 64*1024)
	for got < len(payload) {
		n, err := cli.Read(buf)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		got += n
	}
	// One way: 100 ms propagation + 200 ms transfer.
	if el := time.Since(start); el < 290*time.Millisecond || el > 420*time.Millisecond {
		t.Fatalf("one-way delivery took %v, want about 300ms", el)
	}
}
