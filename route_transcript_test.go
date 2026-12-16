package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// routeCore is a core reached over a framed link whose file reads answer "<name> on=<on>", so a
// read tells which core served it and for which machine.
func routeCore(t *testing.T, name, coreID string) *hc.Client {
	t.Helper()
	cli, srv := net.Pipe()
	t.Cleanup(func() { cli.Close() })
	hc.FakeFramedServerAs(t, srv, coreID, func(method string, params json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
		if method != "file.read" {
			return map[string]any{}, nil
		}
		var p hc.FileReadParams
		_ = json.Unmarshal(params, &p)
		return hc.FileReadResult{Text: name + " on=" + p.On, First: 1, Last: 1, Lines: 1}, nil
	}, nil)
	c := hc.NewClient(cli)
	if _, err := c.HelloFramed(context.Background()); err != nil {
		t.Fatal(err)
	}
	return c
}

// A pane's transcript is read over the route the list shows for its machine, the one its terminal and
// sends take, whichever route the pane's key still names and whatever chose that route.
func TestTranscriptReadsOverTheListedRoute(t *testing.T) {
	var a *App
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a = NewApp(cx)
		return core.View{}
	}, nsgotest.Size(390, 844))
	a.pool = NewCorePool(nil, nil)
	kr, mac := routeCore(t, "kr", "core-kr"), routeCore(t, "mac", "core-mac")
	done := make(chan struct{})
	close(done)
	macWorker := &coreWorker{host: hc.Host{ID: "home-mac"}, client: mac, cancel: func() {}, done: done}
	a.pool.workers = map[string]*coreWorker{
		"kr":       {host: hc.Host{ID: "kr"}, client: kr, cancel: func() {}, done: done},
		"home-mac": macWorker,
	}
	names := map[*hc.Client]string{kr: "kr", mac: "mac"}
	nameOf := map[string]string{"kr": "kr", "home-mac": "mac"}
	relayKey := TermKey{InstanceID: "kr", Addr: "mac-mini/t1"}
	directKey := TermKey{InstanceID: "home-mac", Addr: "t1"}

	for _, tc := range []struct {
		name          string
		krCarries     map[string]bool
		macCarries    map[string]bool
		macDown       bool
		macUpFor      time.Duration // 0: up since before the app knew
		wantListedKey TermKey
	}{
		{name: "nothing measured", wantListedKey: directKey},
		{name: "relay chosen", krCarries: map[string]bool{"core-mac": true}, macCarries: map[string]bool{"core-mac": false}, wantListedKey: relayKey},
		{name: "direct chosen", krCarries: map[string]bool{"core-mac": false}, macCarries: map[string]bool{"core-mac": true}, wantListedKey: directKey},
		{name: "direct down", macDown: true, wantListedKey: relayKey},
		{name: "direct still settling", macUpFor: time.Second, wantListedKey: relayKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			macSnap := InstanceSnapshot{InstanceID: "home-mac", InstanceName: "mac", CoreID: "core-mac", Online: !tc.macDown,
				Terminals: []hc.Terminal{{Address: "t1", State: "idle"}}, Carries: tc.macCarries}
			if tc.macUpFor > 0 {
				macSnap.OnlineSince = time.Now().Add(-tc.macUpFor)
			}
			macWorker.mu.Lock()
			macWorker.client = mac
			if tc.macDown {
				macWorker.client = nil
			}
			macWorker.mu.Unlock()
			a.SeedSnapshots([]InstanceSnapshot{
				{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", Online: true,
					Machines:  []hc.MachineView{{Name: "mac-mini", ID: "core-mac"}},
					Terminals: []hc.Terminal{{Address: "mac-mini/t1", State: "idle"}}, Carries: tc.krCarries},
				macSnap,
			})
			_, agg := a.snapshotsSafe()
			if len(agg) != 1 || agg[0].Key != tc.wantListedKey {
				t.Fatalf("list shows %+v, want only %v", agg, tc.wantListedKey)
			}
			listedOn, _ := hc.SplitMachineAddr(tc.wantListedKey.Addr)
			want := nameOf[tc.wantListedKey.InstanceID] + " on=" + listedOn

			backend := &appTranscriptBackend{app: a}
			for _, key := range []TermKey{relayKey, directKey} {
				vt, addr, _ := a.ResolveTransport(key)
				vtOn, _ := hc.SplitMachineAddr(addr)
				if got := names[vt] + " on=" + vtOn; got != want {
					t.Fatalf("pane %v: terminal goes to %q, want %q", key, got, want)
				}
				on, _ := hc.SplitMachineAddr(key.Addr)
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				res, err := backend.FileRead(ctx, key.InstanceID, hc.FileReadParams{Path: "/x.jsonl", Offset: 1, Limit: 1, On: on})
				cancel()
				if err != nil || res.Text != want {
					t.Errorf("pane %v: transcript read answered by %q (err %v), want %q", key, res.Text, err, want)
				}
			}
		})
	}
}

// Two links to one machine (say its LAN and its tailnet address) are both listed. A pane's transcript
// is read over the link the pane's terminal uses, whichever the probes chose.
func TestTranscriptReadsOverThePanesLinkWhenTwoAreListed(t *testing.T) {
	var a *App
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a = NewApp(cx)
		return core.View{}
	}, nsgotest.Size(390, 844))
	a.pool = NewCorePool(nil, nil)
	lan, ts := routeCore(t, "lan", "core-mac"), routeCore(t, "ts", "core-mac")
	done := make(chan struct{})
	close(done)
	a.pool.workers = map[string]*coreWorker{
		"mac-lan": {host: hc.Host{ID: "mac-lan"}, client: lan, cancel: func() {}, done: done},
		"mac-ts":  {host: hc.Host{ID: "mac-ts"}, client: ts, cancel: func() {}, done: done},
	}
	names := map[*hc.Client]string{lan: "lan", ts: "ts"}
	for _, tc := range []struct {
		name                  string
		lanCarries, tsCarries map[string]bool
	}{
		{name: "nothing measured"},
		{name: "second link chosen", lanCarries: map[string]bool{"core-mac": false}, tsCarries: map[string]bool{"core-mac": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.SeedSnapshots([]InstanceSnapshot{
				{InstanceID: "mac-lan", InstanceName: "mac", CoreID: "core-mac", Online: true, Terminals: []hc.Terminal{{Address: "t1", State: "idle"}}, Carries: tc.lanCarries},
				{InstanceID: "mac-ts", InstanceName: "mac", CoreID: "core-mac", Online: true, Terminals: []hc.Terminal{{Address: "t1", State: "idle"}}, Carries: tc.tsCarries},
			})
			backend := &appTranscriptBackend{app: a}
			for _, key := range []TermKey{{InstanceID: "mac-lan", Addr: "t1"}, {InstanceID: "mac-ts", Addr: "t1"}} {
				vt, _, _ := a.ResolveTransport(key)
				want := names[vt] + " on="
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				res, err := backend.FileRead(ctx, key.InstanceID, hc.FileReadParams{Path: "/x.jsonl", Offset: 1, Limit: 1})
				cancel()
				if err != nil || res.Text != want {
					t.Errorf("pane %v: transcript read answered by %q (err %v), terminal goes to %q", key, res.Text, err, want)
				}
			}
		})
	}
}
