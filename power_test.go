package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func setAway(t *testing.T, v bool) {
	t.Helper()
	prev := appAway.Swap(v)
	t.Cleanup(func() { appAway.Store(prev) })
}

// Away, the main links are pinged on the first tick and then once a minute, not every 5 s.
func TestAwayPingsOncePerMinute(t *testing.T) {
	var last time.Time
	pings := 0
	at := t0
	for i := 0; i < 36; i++ { // three minutes of 5 s ticks
		if awayPingDue(last, at) {
			last = at
			pings++
		}
		at = at.Add(routeProbeEvery)
	}
	if pings != 3 {
		t.Fatalf("%d pings in three minutes away, want 3", pings)
	}
}

// countingServers serves a fake core per address and counts, per address, the pings it answers
// and the links that closed.
type countingServers struct {
	mu     sync.Mutex
	pings  map[string]int
	closed map[string]int
}

func (s *countingServers) dial(t *testing.T) DialFunc {
	return func(_ context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		cli, srv := net.Pipe()
		target := h.Target
		hc.FakeFramedServerAs(t, srv, "core-kr", func(method string, _ json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
			switch method {
			case "events.subscribe":
				ch := uint32(1)
				return hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: []hc.Terminal{{Address: "t7", Name: "wms", State: "idle"}}}, nil
			case "machine.list":
				return hc.MachineListResult{}, nil
			case "server.status":
				s.mu.Lock()
				s.pings[target]++
				s.mu.Unlock()
			}
			return map[string]any{}, nil
		}, nil)
		return &closeCounter{ReadWriteCloser: cli, onClose: func() {
			s.mu.Lock()
			s.closed[target]++
			s.mu.Unlock()
		}}, nil
	}
}

type closeCounter struct {
	io.ReadWriteCloser
	once    sync.Once
	onClose func()
}

func (c *closeCounter) Close() error {
	c.once.Do(c.onClose)
	return c.ReadWriteCloser.Close()
}

func (s *countingServers) count(m map[string]int, k string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return m[k]
}

func soleWorker(p *CorePool) *coreWorker {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.workers {
		return w
	}
	return nil
}

func altCount(w *coreWorker) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.alts)
}

// Away, only the machine's main link is pinged, and the spare link to its other address closes
// while the machine stays online.
func TestAwayKeepsOnlyTheMainLink(t *testing.T) {
	srv := &countingServers{pings: map[string]int{}, closed: map[string]int{}}
	pool := NewCorePool(srv.dial(t), func() {})
	pool.probeLoopOff = true
	defer pool.Close()
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: "a:22", AltTargets: "b:22"}})
	waitFor(t, func() bool { return activeAddress(pool, "kr") != "" })
	w := soleWorker(pool)
	waitFor(t, func() bool { return altCount(w) == 1 })
	main := activeAddress(pool, "kr")
	spare := "b:22"
	if main == "b:22" {
		spare = "a:22"
	}

	before := map[string]int{main: srv.count(srv.pings, main), spare: srv.count(srv.pings, spare)}
	pool.pingMainLinks()
	waitFor(t, func() bool { return srv.count(srv.pings, main) == before[main]+1 })
	time.Sleep(50 * time.Millisecond)
	if got := srv.count(srv.pings, spare); got != before[spare] {
		t.Fatalf("spare link pinged %d times away, want none", got-before[spare])
	}

	closedBefore := srv.count(srv.closed, spare)
	mainClosed := srv.count(srv.closed, main)
	w.closeAlts()
	waitFor(t, func() bool { return srv.count(srv.closed, spare) == closedBefore+1 })
	if altCount(w) != 0 || activeAddress(pool, "kr") != main {
		t.Fatal("closing the spare link must leave the main link online")
	}
	if srv.count(srv.closed, main) != mainClosed {
		t.Fatal("the main link closed")
	}
}

// Away, an open chat stops polling even while its agent works.
func TestAwayChatStopsPolling(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.lastLine = 40
	c.beginChatSend("看这里", string(chatQueue))
	if !c.shouldPollWorking() {
		t.Fatal("a chat waiting on its reply polls in the front")
	}
	setAway(t, true)
	if c.shouldPollWorking() {
		t.Fatal("a chat polled while the app was away")
	}
}

// Going away closes the open terminal's stream and keeps its screen; coming back attaches again.
func TestAwayDetachesTerminalAndComesBack(t *testing.T) {
	cli, srv := net.Pipe()
	hc.FakeFramedServer(t, srv, func(method string, _ json.RawMessage, writeFrame func(uint32, hc.FrameKind, []byte)) (any, error) {
		if method == "terminal.attach" {
			go func() {
				time.Sleep(10 * time.Millisecond)
				writeFrame(1, hc.FrameData, []byte("bash-5.2# "))
			}()
			return hc.AttachResult{Channel: 1, Terminal: hc.Terminal{Address: "t1", Cols: 80, Rows: 24}}, nil
		}
		return map[string]any{}, nil
	}, nil)
	client := hc.NewClient(cli)
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := client.HelloFramed(ctx); err != nil {
		t.Fatal(err)
	}

	var st *SessionTerminal
	var u *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		st = NewSessionTerminal(cx, TermKey{InstanceID: "kr", Addr: "t1"}, 80, 24, false, nil, false)
		u = &uiController{activeTerm: core.NewSignal(cx, st)}
		return core.View{}
	})
	defer st.Close()
	setAway(t, false)
	reattached := 0
	st.SetReattach(func(bool, int, int) { reattached++ })

	stream, res, err := client.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	st.Attach(stream, res.Terminal.Cols, res.Terminal.Rows)
	h.WaitUntil(3*time.Second, func() bool { return st.HasReceivedBytes() })

	h.Post(func() { u.goAway() })
	h.Settle()
	if !isAway() || st.Attached() || !st.HasReceivedBytes() {
		t.Fatal("away must close the terminal's stream and keep its screen")
	}
	h.Post(func() { u.comeBack(13) })
	h.Settle()
	if isAway() || reattached != 1 {
		t.Fatalf("coming back: away=%v, reattached %d times, want once", isAway(), reattached)
	}
}

// A machine connected while away gets no spare link: the race at dial time picks one address and
// nothing dials the other again until the app is back.
func TestAwayDialsNoSpareLink(t *testing.T) {
	setAway(t, true)
	srv := &countingServers{pings: map[string]int{}, closed: map[string]int{}}
	pool := NewCorePool(srv.dial(t), func() {})
	pool.probeLoopOff = true
	defer pool.Close()
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: "a:22", AltTargets: "b:22"}})
	waitFor(t, func() bool { return activeAddress(pool, "kr") != "" })
	w := soleWorker(pool)
	time.Sleep(300 * time.Millisecond)
	if n := altCount(w); n != 0 {
		t.Fatalf("%d spare links while away, want none", n)
	}
}
