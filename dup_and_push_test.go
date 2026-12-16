package main

import (
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// macCached is what a cold start remembers: the Mac's own connection and the relay through kr,
// both offline, both listing the Mac's session t1.
func macCached() []InstanceSnapshot {
	return []InstanceSnapshot{
		{InstanceID: "home-mac", InstanceName: "家里的Mac", CoreID: "core-mac", State: stateDialing,
			Terminals: []hc.Terminal{{Address: "t1", Name: "dev", State: "idle"}}},
		{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", State: stateDialing,
			Machines:  []hc.MachineView{{Name: "macmini", ID: "core-mac"}},
			Terminals: []hc.Terminal{{Address: "macmini/t1", Name: "dev", State: "idle"}, {Address: "t9", Name: "kr-shell", State: "idle"}}},
	}
}

func TestColdStartShowsEachSessionOnce(t *testing.T) {
	got := AggregateTerminals(macCached())
	if len(got) != 2 {
		t.Fatalf("want t1 once and kr's own t9, got %d rows: %+v", len(got), got)
	}
	for _, it := range got {
		if it.Terminal.Name == "dev" && it.Relayed {
			t.Fatalf("while both are offline the direct copy should win, got the relayed one")
		}
	}
}

func TestSettlingDirectAndCachedRelayShowSessionOnce(t *testing.T) {
	snaps := macCached()
	snaps[0].Online, snaps[0].State, snaps[0].OnlineSince = true, stateOnline, time.Now() // just connected, not settled
	got := AggregateTerminals(snaps)
	if len(got) != 2 {
		t.Fatalf("want 2 rows while the direct route settles, got %d: %+v", len(got), got)
	}
	for _, it := range got {
		if it.Terminal.Name == "dev" && it.Key.InstanceID != "home-mac" {
			t.Fatalf("the online copy should win, got %+v", it.Key)
		}
	}
}

func doneTerm(addr string) hc.Terminal {
	fin := uint64(1000)
	return hc.Terminal{Address: addr, Name: "agent", Argv: []string{"claude"}, State: "idle",
		Status: &hc.Status{State: "done", App: "claude", Msg: "finished"}, StatusMS: &fin}
}

func macOnline(terms ...hc.Terminal) []InstanceSnapshot {
	return []InstanceSnapshot{{InstanceID: "home-mac", InstanceName: "Mac", CoreID: "core-mac", Online: true, State: stateOnline, Terminals: terms}}
}

func TestFinishedSessionIsNotPushedAgainAfterItComesBack(t *testing.T) {
	tr := newAlertTracker()
	s := macOnline(doneTerm("t1"))
	tr.diff(s, AggregateTerminals(s))
	gone := macOnline()
	if a := tr.diff(gone, AggregateTerminals(gone)); len(a) != 0 {
		t.Fatalf("alert while gone: %+v", a)
	}
	if a := tr.diff(s, AggregateTerminals(s)); len(a) != 0 {
		t.Fatalf("finished session pushed again when it came back: %+v", a)
	}
}

func TestReconnectDoesNotPushFinishedSessions(t *testing.T) {
	tr := newAlertTracker()
	off := []InstanceSnapshot{{InstanceID: "home-mac", CoreID: "core-mac", State: stateDialing}}
	tr.diff(off, AggregateTerminals(off)) // app start: nothing yet
	on := macOnline(doneTerm("t1"), doneTerm("t2"))
	if a := tr.diff(on, AggregateTerminals(on)); len(a) != 0 {
		t.Fatalf("connecting pushed %d already finished sessions", len(a))
	}
	// Online with an empty list first, then the list arrives: still nothing new happened.
	tr2 := newAlertTracker()
	empty := macOnline()
	tr2.diff(empty, AggregateTerminals(empty))
	if a := tr2.diff(on, AggregateTerminals(on)); len(a) != 0 {
		t.Fatalf("list arriving after connect pushed %d finished sessions", len(a))
	}
	// Drop and come back (app resumed from the background).
	tr2.diff(off, AggregateTerminals(off))
	if a := tr2.diff(on, AggregateTerminals(on)); len(a) != 0 {
		t.Fatalf("resume pushed %d finished sessions", len(a))
	}
}

func TestLearnedCoreIDDoesNotPushAgain(t *testing.T) {
	tr := newAlertTracker()
	before := macOnline(doneTerm("t1"))
	before[0].CoreID = ""
	tr.diff(before, AggregateTerminals(before))
	tr.diff(before, AggregateTerminals(before))
	after := macOnline(doneTerm("t1"))
	if a := tr.diff(after, AggregateTerminals(after)); len(a) != 0 {
		t.Fatalf("learning the core ID pushed the finished session again: %+v", a)
	}
}

func TestLiveCompletionStillPushesOnce(t *testing.T) {
	tr := newAlertTracker()
	working := macOnline(hc.Terminal{Address: "t1", Name: "agent", Argv: []string{"claude"}, State: "working", Status: &hc.Status{State: "working", App: "claude"}})
	tr.diff(working, AggregateTerminals(working))
	tr.diff(working, AggregateTerminals(working))
	done := macOnline(doneTerm("t1"))
	if a := tr.diff(done, AggregateTerminals(done)); len(a) != 1 {
		t.Fatalf("want one push for a completion seen live, got %d", len(a))
	}
	if a := tr.diff(done, AggregateTerminals(done)); len(a) != 0 {
		t.Fatalf("pushed twice: %+v", a)
	}
}

func TestAlertMemoryForgetsAfterAWhile(t *testing.T) {
	tr := newAlertTracker()
	clock := time.Now()
	tr.now = func() time.Time { return clock }
	s := macOnline(doneTerm("t1"))
	tr.diff(s, AggregateTerminals(s))
	clock = clock.Add(alertMemory + time.Minute)
	gone := macOnline()
	tr.diff(gone, AggregateTerminals(gone))
	if len(tr.seen) != 0 || len(tr.lastSeen) != 0 || len(tr.alias) != 0 {
		t.Fatalf("old records kept: seen=%d lastSeen=%d alias=%d", len(tr.seen), len(tr.lastSeen), len(tr.alias))
	}
}
