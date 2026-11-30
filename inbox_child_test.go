package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Sub-sessions report back to the session that spawned them, so their completions never
// become inbox items or notifications; a sub-session waiting on the user still does.
func TestChildCompletionsStayOutOfInbox(t *testing.T) {
	parent := "t1"
	snaps := []InstanceSnapshot{{
		InstanceID: "mac", InstanceName: "mac", CoreID: "core-mac", Online: true,
		Terminals: []Terminal{
			{Address: "t1", Name: "lead", State: "working", Status: &Status{State: "working", App: "claude"}},
			{Address: "t2", Name: "worker-a", Parent: &parent, State: "idle", Status: &Status{State: "done", App: "claude", Msg: "已完成 a"}},
			{Address: "t3", Name: "worker-b", Parent: &parent, State: "idle", Status: &Status{State: "done", App: "claude", Msg: "已完成 b"}},
			{Address: "t4", Name: "worker-c", Parent: &parent, State: "blocked", Status: &Status{State: "blocked", Kind: "permission", App: "claude", Msg: "Allow rm?"}},
			{Address: "t5", Name: "solo", State: "idle", Status: &Status{State: "done", App: "claude", Msg: "独立任务完成"}},
		},
	}}

	var a *App
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a = NewApp(cx)
		a.SeedSnapshots(snaps)
		return core.View{}
	}, nsgotest.Size(390, 844))

	var done []string
	for _, it := range a.AggregatedCompleted() {
		done = append(done, it.Key.Addr)
	}
	if len(done) != 1 || done[0] != "t5" {
		t.Fatalf("only the top-level session's completion belongs in the inbox, got %v", done)
	}
	urgent, doneCount := a.InboxBadgeCount()
	if urgent != 1 || doneCount != 1 {
		t.Fatalf("badge: want urgent=1 (the blocked sub-session) done=1, got urgent=%d done=%d", urgent, doneCount)
	}

	// Notifications follow the same rule as the inbox.
	working := []AggregatedTerminal{
		{Key: TermKey{InstanceID: "mac", Addr: "t2"}, Terminal: Terminal{Address: "t2", Parent: &parent, State: "working", Status: &Status{State: "working", App: "claude"}}},
		{Key: TermKey{InstanceID: "mac", Addr: "t5"}, Terminal: Terminal{Address: "t5", State: "working", Status: &Status{State: "working", App: "claude"}}},
	}
	finished := []AggregatedTerminal{
		{Key: working[0].Key, Terminal: Terminal{Address: "t2", Parent: &parent, State: "idle", Status: &Status{State: "done", App: "claude", Msg: "已完成"}}},
		{Key: working[1].Key, Terminal: Terminal{Address: "t5", State: "idle", Status: &Status{State: "done", App: "claude", Msg: "已完成"}}},
	}
	tr := newAlertTracker()
	_ = tr.diff(snaps, working)
	alerts := tr.diff(snaps, finished)
	if len(alerts) != 1 || alerts[0].Key.Addr != "t5" {
		t.Fatalf("a finishing sub-session must not notify, got %+v", alerts)
	}
}
