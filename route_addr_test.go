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
)

// Old host records, with one address, read as before; several addresses keep their order.
func TestHostAltTargetsCompat(t *testing.T) {
	var old hc.Host
	if err := json.Unmarshal([]byte(`{"id":"kr","label":"kr","target":"100.97.151.80:22","user":"root"}`), &old); err != nil {
		t.Fatal(err)
	}
	if got := old.Addresses(); len(got) != 1 || got[0] != "100.97.151.80:22" {
		t.Fatalf("old record addresses %v", got)
	}
	h := hc.Host{Target: "192.168.1.5:22", AltTargets: "100.97.151.80:22, 192.168.1.5:22 "}
	raw, _ := json.Marshal(h)
	var back hc.Host
	_ = json.Unmarshal(raw, &back)
	if got := back.Addresses(); len(got) != 2 || got[0] != "192.168.1.5:22" || got[1] != "100.97.151.80:22" {
		t.Fatalf("addresses %v, want the first and the other, once each", got)
	}
}

// addrServers serves one fake core per address; dialDelay holds a dial back, pingDelay a round trip.
func addrServers(t *testing.T, dialDelay, pingDelay map[string]time.Duration) DialFunc {
	return func(_ context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		time.Sleep(dialDelay[h.Target])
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
				time.Sleep(pingDelay[target])
			}
			return map[string]any{}, nil
		}, nil)
		return cli, nil
	}
}

func activeAddress(p *CorePool, id string) string {
	for _, s := range p.Snapshots() {
		if s.InstanceID == id && s.Online {
			return s.Address
		}
	}
	return ""
}

// All addresses are dialed at once; the first to answer is used.
func TestPoolRacesAddresses(t *testing.T) {
	pool := NewCorePool(addrServers(t, map[string]time.Duration{"slow:22": 400 * time.Millisecond}, nil), func() {})
	pool.probeLoopOff = true
	defer pool.Close()
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: "slow:22", AltTargets: "fast:22"}})
	waitFor(t, func() bool { return activeAddress(pool, "kr") != "" })
	if got := activeAddress(pool, "kr"); got != "fast:22" {
		t.Fatalf("uses %q, want the address that answered first", got)
	}
}

// When another address of the same machine proves faster, the machine moves to it: same instance,
// its sessions never vanish on the way.
func TestPoolMovesToFasterAddress(t *testing.T) {
	pool := NewCorePool(addrServers(t,
		map[string]time.Duration{"b:22": 150 * time.Millisecond},
		map[string]time.Duration{"a:22": 60 * time.Millisecond}), func() {})
	pool.probeLoopOff = true
	defer pool.Close()
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: "a:22", AltTargets: "b:22"}})
	waitFor(t, func() bool { return activeAddress(pool, "kr") == "a:22" })

	var mu sync.Mutex
	emptied := false
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if len(pool.Terminals()) == 0 {
				mu.Lock()
				emptied = true
				mu.Unlock()
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	at := t0
	for i := 0; i < 30; i++ {
		pool.probeOnce(at)
		at = at.Add(routeProbeEvery)
	}
	waitFor(t, func() bool { return activeAddress(pool, "kr") == "b:22" })
	close(stop)
	mu.Lock()
	defer mu.Unlock()
	if emptied {
		t.Fatal("the session list went empty while the machine moved to the faster address")
	}
	if got := keysOf(pool.Terminals()); got != "kr::t7" {
		t.Fatalf("terminals %s after the move, want the same instance's", got)
	}
}
