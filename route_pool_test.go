package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

func routeSnaps() []InstanceSnapshot {
	return []InstanceSnapshot{
		{InstanceID: "mac", InstanceName: "mac", CoreID: "core-mac", Online: true,
			Machines:  []hc.MachineView{{Name: "kr", ID: "core-kr"}},
			Terminals: []hc.Terminal{{Address: "t1", Name: "local", State: "idle"}, {Address: "kr/t7", Name: "wms", State: "idle"}}},
		{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", Online: true,
			Terminals: []hc.Terminal{{Address: "t7", Name: "wms", State: "idle"}}},
	}
}

func keysOf(agg []AggregatedTerminal) string {
	var ks []string
	for _, a := range agg {
		ks = append(ks, a.Key.String())
	}
	return strings.Join(ks, ",")
}

// The chosen carrier serves a machine's terminals, whichever way: a faster relay hides the direct copy.
func TestAggregateFollowsChosenCarrier(t *testing.T) {
	snaps := routeSnaps()
	snaps[0].Carries = map[string]bool{"core-mac": true, "core-kr": true}
	snaps[1].Carries = map[string]bool{"core-kr": false}
	if got := keysOf(AggregateTerminals(snaps)); !strings.Contains(got, "mac::kr/t7") || strings.Contains(got, "kr::t7") {
		t.Fatalf("relay chosen, got %s", got)
	}
	snaps[0].Carries = map[string]bool{"core-mac": true, "core-kr": false}
	snaps[1].Carries = map[string]bool{"core-kr": true}
	if got := keysOf(AggregateTerminals(snaps)); !strings.Contains(got, "kr::t7") || strings.Contains(got, "mac::kr/t7") {
		t.Fatalf("direct chosen, got %s", got)
	}
	// No choice yet (a cold start from cache): the old rule, direct first.
	if got := keysOf(AggregateTerminals(routeSnaps())); !strings.Contains(got, "kr::t7") || strings.Contains(got, "mac::kr/t7") {
		t.Fatalf("no choice, got %s", got)
	}
}

// The pool probes the direct link and the relay, and gives a machine to the faster; when the
// chosen route's connection drops, the other takes over at once.
func TestPoolProbesRoutesAndPicksFaster(t *testing.T) {
	directDelay := 80 * time.Millisecond
	var connsMu sync.Mutex
	conns := map[string]net.Conn{}
	dialer := func(_ context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		cli, srv := net.Pipe()
		connsMu.Lock()
		conns[h.ID] = cli
		connsMu.Unlock()
		core := "core-" + h.ID
		hc.FakeFramedServerAs(t, srv, core, func(method string, params json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
			switch method {
			case "events.subscribe":
				ch := uint32(1)
				if h.ID == "mac" {
					return hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: []hc.Terminal{{Address: "kr/t7", Name: "wms", State: "idle"}}}, nil
				}
				return hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: []hc.Terminal{{Address: "t7", Name: "wms", State: "idle"}}}, nil
			case "machine.list":
				if h.ID == "mac" {
					return hc.MachineListResult{Machines: []hc.MachineView{{Name: "kr", ID: "core-kr", State: "connected"}}}, nil
				}
				return hc.MachineListResult{}, nil
			case "server.status":
				if h.ID == "kr" {
					time.Sleep(directDelay)
				}
				return map[string]any{}, nil
			case "machine.exec":
				code := int32(0)
				return hc.ExecResult{Code: &code, MS: 1}, nil
			}
			return map[string]any{}, nil
		}, nil)
		return cli, nil
	}
	pool := NewCorePool(dialer, func() {})
	pool.probeLoopOff = true
	defer pool.Close()
	pool.SetHosts([]hc.Host{{ID: "mac", Label: "mac", Target: "mac:22"}, {ID: "kr", Label: "kr", Target: "kr:22"}})
	waitFor(t, func() bool {
		n := 0
		for _, s := range pool.Snapshots() {
			if s.Online && s.CoreID != "" && (s.InstanceID != "mac" || len(s.Machines) > 0) {
				n++
			}
		}
		return n == 2
	})

	// Past the direct link's settle time, the old rule would show kr directly: only the measured choice shows the relay.
	time.Sleep(directSettle + 200*time.Millisecond)
	at := t0
	for i := 0; i < 30; i++ { // 150 s of probes
		pool.probeOnce(at)
		at = at.Add(routeProbeEvery)
	}
	if got := keysOf(pool.Terminals()); got != "mac::kr/t7" {
		t.Fatalf("the faster relay should carry kr, got %s", got)
	}
	// The relay's connection drops: kr is served directly at once, without waiting for probes.
	connsMu.Lock()
	conns["mac"].Close()
	connsMu.Unlock()
	waitFor(t, func() bool { return keysOf(pool.Terminals()) == "kr::t7" })
}

// A machine turned off for now is gone from the phone: no other machine relays it either.
func TestPausedMachineNotRelayed(t *testing.T) {
	dialer := func(_ context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		cli, srv := net.Pipe()
		hc.FakeFramedServerAs(t, srv, "core-"+h.ID, func(method string, _ json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
			switch method {
			case "events.subscribe":
				ch := uint32(1)
				return hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: []hc.Terminal{{Address: "t1", Name: "own", State: "idle"}, {Address: "mac-mini/t44", Name: "gemini", State: "idle"}}}, nil
			case "machine.list":
				return hc.MachineListResult{Machines: []hc.MachineView{{Name: "mac-mini", ID: "core-mac", State: "connected"}}}, nil
			}
			return map[string]any{}, nil
		}, nil)
		return cli, nil
	}
	pool := NewCorePool(dialer, func() {})
	pool.probeLoopOff = true
	defer pool.Close()
	off := false
	pool.SetHosts([]hc.Host{{ID: "kr", Target: "kr:22"}, {ID: "mac", CoreID: "core-mac", Target: "mac:22", Enabled: &off}})
	waitFor(t, func() bool {
		for _, s := range pool.Snapshots() {
			if s.InstanceID == "kr" && s.Online {
				return true
			}
		}
		return false
	})
	if got := keysOf(pool.Terminals()); got != "kr::t1" {
		t.Fatalf("terminals %s, want kr's own only", got)
	}
	for _, s := range pool.Snapshots() {
		if len(s.Machines) != 0 {
			t.Fatalf("%s still lists the turned-off machine: %+v", s.InstanceID, s.Machines)
		}
	}
}
