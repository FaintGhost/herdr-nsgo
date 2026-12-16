package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// startupCore is a fake herdr core reached over the real framed protocol. Each dial waits delay
// (an SSH handshake on a phone) and the first failFirst dials fail, as on a network that is not up yet.
type startupCore struct {
	t         *testing.T
	delay     time.Duration
	failFirst int32
	dials     atomic.Int32
}

func (c *startupCore) dial(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error) {
	n := c.dials.Add(1)
	select {
	case <-time.After(c.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if n <= c.failFirst {
		return nil, errors.New("dial tcp: network is unreachable")
	}
	cli, srv := net.Pipe()
	hc.FakeFramedServerAs(c.t, srv, "core-"+h.ID, func(method string, _ json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
		switch method {
		case "events.subscribe":
			ch := uint32(1)
			return hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: []hc.Terminal{{Address: "t1", Name: "api-refactor", State: "working"}}}, nil
		case "machine.list":
			return hc.MachineListResult{}, nil
		}
		return map[string]any{}, nil
	}, nil)
	return cli, nil
}

// startApp launches the app as a phone opens it: hosts saved from an earlier run (and, with cached,
// the session list remembered then), the real pool dialing through dial.
func startApp(t *testing.T, dial func(context.Context, hc.Host) (io.ReadWriteCloser, error), host hc.Host, cached bool) *nsgotest.App {
	t.Helper()
	dialHostForTest = dial
	t.Cleanup(func() { dialHostForTest = nil })
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		hosts, _ := json.Marshal([]hc.Host{host})
		cx.Storage().SetItem(hostsKey, string(hosts))
		if cached {
			NewSnapshotStore(cx).SaveHome([]InstanceSnapshot{{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr",
				State: stateOnline, Online: true, Terminals: []hc.Terminal{{Address: "t1", Name: "api-refactor", State: "idle"}}}})
		}
		return Root(cx)
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
}

// watchStartup runs the app until the session shows and reports every moment it said there were no
// sessions while it was still on its way to them.
func watchStartup(t *testing.T, h *nsgotest.App, shown func() bool) (sawEmpty bool) {
	t.Helper()
	h.WaitUntil(30*time.Second, func() bool {
		if h.Exists("id:home-empty-new-btn") {
			sawEmpty = true
		}
		return shown() && !h.Exists("id:home-connecting-skeleton")
	})
	return sawEmpty
}

func TestStartupNeverShowsNoSessionsWhileConnecting(t *testing.T) {
	for _, tc := range []struct {
		name      string
		delay     time.Duration
		failFirst int32
		cached    bool
	}{
		{"slow first connect", 400 * time.Millisecond, 0, false},
		{"slow first connect with remembered list", 400 * time.Millisecond, 0, true},
		{"network not up at launch", 150 * time.Millisecond, 1, false},
		{"network not up at launch with remembered list", 150 * time.Millisecond, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &startupCore{t: t, delay: tc.delay, failFirst: tc.failFirst}
			h := startApp(t, c.dial, hc.Host{ID: "kr", Label: "kr", Target: "kr:22", User: "root"}, tc.cached)
			if watchStartup(t, h, func() bool { return h.Exists("text:api-refactor") }) {
				t.Fatal("the home page said there were no sessions while the app was still connecting")
			}
		})
	}
}

// TestStartupLive is the same start against a real machine over SSH, for a phone: with an Android
// phone on adb,
//
//	go tool nsgo test -target android -run TestStartupLive \
//	  -env HERDR_TEST_SSH=user@host:22 -env HERDR_TEST_KEY="$(cat ~/.ssh/herdr_test_key)"
//
// HERDR_TEST_KEY is the private key itself or a path to it; use a key made for testing. Turn the
// phone's network off and on around the launch to see the start on a network that is coming up.
func TestStartupLive(t *testing.T) {
	target := os.Getenv("HERDR_TEST_SSH")
	if target == "" {
		t.Skip("set HERDR_TEST_SSH=user@host[:port] and HERDR_TEST_KEY to run")
	}
	key := os.Getenv("HERDR_TEST_KEY")
	if !strings.HasPrefix(key, "-----BEGIN") {
		raw, err := os.ReadFile(key)
		if err != nil {
			t.Fatalf("read HERDR_TEST_KEY: %v", err)
		}
		key = string(raw)
	}
	user, addr, _ := strings.Cut(target, "@")
	live := hc.Host{Label: addr, Target: addr, User: user, Key: key}
	h := startApp(t, func(context.Context, hc.Host) (io.ReadWriteCloser, error) { return hc.Dial(live) },
		hc.Host{ID: "live", Label: addr, Target: addr, User: user}, false)
	if watchStartup(t, h, func() bool { return h.Exists("id:home-group-working") || h.Exists("id:home-group-idle") || h.Exists("id:home-group-finished") }) {
		t.Fatal("the home page said there were no sessions before the machine's sessions showed")
	}
	h.Screenshot("startup-live")
}

// A machine that is still not reached after the first retries, or that answered with a definite
// failure, shows as failed: the quiet start only hides the network coming up.
func TestStartupQuietRetriesEnd(t *testing.T) {
	pool := NewCorePool(nil, func() {})
	defer pool.Close()
	worker := func() *coreWorker {
		return &coreWorker{host: hc.Host{ID: "kr", Label: "kr"}, state: stateDialing, pool: pool, terminals: map[string]hc.Terminal{}}
	}
	unreachable := errors.New("dial tcp 100.64.0.2:22: connect: network is unreachable")

	w := worker()
	for i := 1; i <= startupQuietRetries; i++ {
		w.dialFailed(unreachable)
		if s := w.snapshot(); s.State != stateDialing || s.Problem != "" {
			t.Fatalf("after %d quiet failures the machine shows %q / %q, want still connecting", i, s.State, s.Problem)
		}
	}
	w.dialFailed(unreachable)
	if s := w.snapshot(); s.State != stateFailed || s.Problem == "" {
		t.Fatalf("after %d failures the machine still hides its problem: %q / %q", startupQuietRetries+1, s.State, s.Problem)
	}

	for _, loud := range []error{
		errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey]"),
		errors.New("dial tcp 10.0.0.2:22: connect: connection refused"),
		&hc.HostKeyMismatchError{},
	} {
		w := worker()
		w.dialFailed(loud)
		if s := w.snapshot(); s.State != stateFailed {
			t.Fatalf("%v: shows %q, want failed at once", loud, s.State)
		}
	}

	// Once the machine has been up in this run, a failure shows at once: it is not the start any more.
	w = worker()
	w.onlineAt = time.Now()
	w.dialFailed(unreachable)
	if s := w.snapshot(); s.State != stateFailed {
		t.Fatalf("a machine that was up shows %q after a failed redial, want failed", s.State)
	}
}
