package main

import (
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// coldStartSnaps is the session list remembered from the last run: the Mac with its own two terminals and
// kr's three relayed through it, and kr with its three directly.
func coldStartSnaps() []InstanceSnapshot {
	return []InstanceSnapshot{
		{InstanceID: "mac", InstanceName: "macmini", CoreID: "core-mac", State: stateDialing,
			Machines:  []hc.MachineView{{Name: "kr", ID: "core-kr"}},
			Terminals: []hc.Terminal{{Address: "t1"}, {Address: "t2"}, {Address: "kr/t5"}, {Address: "kr/t6"}, {Address: "kr/t7"}}},
		{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", State: stateDialing,
			Terminals: []hc.Terminal{{Address: "t5"}, {Address: "t6"}, {Address: "t7"}}},
		{InstanceID: "box", InstanceName: "container", CoreID: "core-box", State: stateDialing,
			Terminals: []hc.Terminal{{Address: "t9"}}},
	}
}

// One machine connecting must not empty the list: the machines still connecting keep showing what was
// remembered of them, and a machine that connected shows what it has now.
func TestColdStartKeepsSessionsOfMachinesStillConnecting(t *testing.T) {
	cached := coldStartSnaps()
	live := []InstanceSnapshot{
		{InstanceID: "mac", InstanceName: "macmini", CoreID: "core-mac", State: stateOnline, Online: true},
		{InstanceID: "kr", InstanceName: "kr", State: stateDialing},
		{InstanceID: "box", InstanceName: "container", State: stateDialing},
	}
	shown, still := withColdStartCache(live, cached)
	if !still {
		t.Fatal("stopped using the remembered list while two machines are still connecting")
	}
	got := map[string]int{}
	for _, s := range shown {
		got[s.InstanceID] = len(s.Terminals)
	}
	if got["mac"] != 0 || got["kr"] != 3 || got["box"] != 1 {
		t.Fatalf("terminals shown per machine = %v, want the Mac's live (none) and the others remembered", got)
	}
	if n := len(AggregateTerminals(shown)); n != 4 {
		t.Fatalf("aggregated %d sessions, want kr's 3 and the container's 1", n)
	}
}

// A machine that failed shows nothing remembered, and once no machine is connecting the remembered list
// is done with.
func TestColdStartCacheEndsWhenNoMachineIsConnecting(t *testing.T) {
	cached := coldStartSnaps()
	live := []InstanceSnapshot{
		{InstanceID: "mac", InstanceName: "macmini", CoreID: "core-mac", State: stateOnline, Online: true, Terminals: []hc.Terminal{{Address: "t1"}}},
		{InstanceID: "kr", InstanceName: "kr", State: stateDialing},
		{InstanceID: "box", InstanceName: "container", State: stateFailed, Problem: "ssh: handshake failed"},
	}
	shown, _ := withColdStartCache(live, cached)
	for _, s := range shown {
		if s.InstanceID == "box" && len(s.Terminals) != 0 {
			t.Fatal("a machine that failed to connect still shows remembered sessions")
		}
	}
	live[1] = InstanceSnapshot{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", State: stateOnline, Online: true}
	if _, still := withColdStartCache(live, cached); still {
		t.Fatal("kept the remembered list after every machine connected or failed")
	}
}

// When kr's direct connection takes its sessions over from the relay through the Mac, each session keeps its
// row instead of one row leaving while another arrives, which showed as two rows' text over each other.
func TestRouteSwitchKeepsTheSessionRow(t *testing.T) {
	relayed := []InstanceSnapshot{
		{InstanceID: "mac", InstanceName: "macmini", CoreID: "core-mac", State: stateOnline, Online: true,
			Machines:  []hc.MachineView{{Name: "kr", ID: "core-kr"}},
			Terminals: []hc.Terminal{{Address: "t1", Name: "local", State: "idle"}, {Address: "kr/t5", Name: "remote", State: "idle"}}},
		{InstanceID: "kr", InstanceName: "kr", State: stateDialing},
	}
	direct := []InstanceSnapshot{
		relayed[0],
		{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", State: stateOnline, Online: true,
			Terminals: []hc.Terminal{{Address: "t5", Name: "remote", State: "idle"}}},
	}
	var a *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		var node core.Node
		a, node = testSeededApp(cx)
		a.SeedSnapshots(relayed)
		return node
	}, nsgotest.Size(390, 844))
	h.Find("id:session-row-mac::kr/t5")
	a.SeedSnapshots(direct)
	h.Settle()
	h.Find("id:session-row-mac::kr/t5") // the same row, now carrying kr::t5
	if rows := h.Query("text:remote"); len(rows) != 1 {
		t.Fatalf("%d rows read \"remote\" after the route switch, want 1", len(rows))
	}
	h.Press("id:session-row-mac::kr/t5")
	if got := a.activeSessionKey; got != (TermKey{InstanceID: "kr", Addr: "t5"}) {
		t.Fatalf("the row opened %v, want the direct route kr::t5", got)
	}
}

// A manually placed session keeps its place when its route changes.
func TestManualOrderFollowsTheSessionAcrossRoutes(t *testing.T) {
	group := func(inst, addr, core, peer string, relayed bool) SessionGroup {
		return SessionGroup{Primary: AggregatedTerminal{Key: TermKey{InstanceID: inst, Addr: addr}, CoreID: core, PeerCoreID: peer, Relayed: relayed}}
	}
	viaRelay := group("mac", "kr/t5", "core-mac", "core-kr", true)
	direct := group("kr", "t5", "core-kr", "core-kr", false)
	other := group("mac", "t1", "core-mac", "core-mac", false)
	fresh := group("mac", "t9", "core-mac", "core-mac", false)
	order := []string{other.Primary.CanonicalID(), viaRelay.Primary.CanonicalID()}

	for _, g := range []SessionGroup{viaRelay, direct} {
		got := SortSessionGroups([]SessionGroup{g, fresh, other}, SortManual, order, nil)
		if got[1].Primary.Key != other.Primary.Key || got[2].Primary.Key != g.Primary.Key {
			t.Fatalf("over %v the order is %v %v %v, want the new session, then t1, then t5", g.Primary.Key, got[0].Primary.Key, got[1].Primary.Key, got[2].Primary.Key)
		}
	}
	// An order saved before by route key still places the session on that route.
	legacy := []string{other.Primary.Key.String(), viaRelay.Primary.Key.String()}
	got := SortSessionGroups([]SessionGroup{viaRelay, fresh, other}, SortManual, legacy, nil)
	if got[2].Primary.Key != viaRelay.Primary.Key {
		t.Fatalf("a saved route-key order no longer applies: %v", got[2].Primary.Key)
	}
}
