package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// TestHomeFirstListWeakLink measures the pool's connect on the A link: from adding the
// machine to the first terminal list on the home screen. SSH setup is not modelled.
// hello must precede everything; subscribe and machine.list are independent, so the
// list should arrive after about two round trips, not three.
func TestHomeFirstListWeakLink(t *testing.T) {
	if testing.Short() {
		t.Skip("weak-link measurement sleeps for real")
	}
	terms := make([]hc.Terminal, 12)
	for i := range terms {
		terms[i] = hc.Terminal{Address: fmt.Sprintf("t%d", i+1), Name: fmt.Sprintf("pane-%d", i+1), State: "live"}
	}
	dialer := func(context.Context, hc.Host) (io.ReadWriteCloser, error) {
		cli, srv := weakPipe(weakLinkA)
		hc.FakeFramedServer(t, srv, func(method string, _ json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
			switch method {
			case "events.subscribe":
				ch := uint32(1)
				return hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: terms}, nil
			case "machine.list":
				return hc.MachineListResult{Machines: []hc.MachineView{{ID: "vps", Name: "vps"}}}, nil
			case "templates.list":
				return hc.TemplatesResult{}, nil
			}
			return map[string]any{}, nil
		}, nil)
		return cli, nil
	}
	got := make(chan time.Time, 16)
	var pool *CorePool
	pool = NewCorePool(dialer, func() {
		if len(pool.Terminals()) == len(terms) {
			select {
			case got <- time.Now():
			default:
			}
		}
	})
	defer pool.Close()
	start := time.Now()
	pool.SetHosts([]hc.Host{{ID: "vps", Label: "vps", Target: "vps:22", User: "dev"}})
	select {
	case at := <-got:
		el := at.Sub(start)
		t.Logf("A: first home list after %v", el.Round(time.Millisecond))
		// Two round trips (500 ms) plus transfer and framing; three would be ≥750 ms.
		if el > 700*time.Millisecond {
			t.Fatalf("first home list after %v, want ≤700ms (hello, then subscribe and machine.list together)", el)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("home list never arrived")
	}
}
