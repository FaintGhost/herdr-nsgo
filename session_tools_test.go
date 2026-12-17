package main

import (
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Ending a live terminal from the tools sheet asks first; cancelling leaves it running.
func TestSessionToolsKillAsksFirst(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, node := testSeededApp(cx)
		return node
	}, nsgotest.Size(390, 844), nsgotest.PendingAlerts())
	h.Press("id:session-row-mac::t1")
	h.Press("id:session-tools-btn")
	if len(h.Query("id:tool-rm")) != 0 {
		t.Fatal("a live terminal offers removal")
	}
	h.Find("id:tool-interrupt")
	h.Press("id:tool-kill")
	alerts := h.Alerts()
	if len(alerts) != 1 || alerts[0].Title != "结束「herdr-nsgo-dev」？" {
		t.Fatalf("kill did not ask first: %+v", alerts)
	}
	h.Answer(1) // 取消
	if len(h.Alerts()) != 0 {
		t.Fatal("alert still showing after cancel")
	}
}

// A finished terminal offers removal only.
func TestSessionToolsFinishedOffersRemove(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, node := testSeededApp(cx)
		snaps := a.instances.Get()
		snaps[1].Terminals = append(snaps[1].Terminals, hc.Terminal{Address: "t2", Name: "archive-build", State: "finished"})
		a.SeedSnapshots(snaps)
		return node
	}, nsgotest.Size(390, 844))
	h.Press("id:home-finished-toggle")
	h.Press("id:session-row-mac::t2")
	h.Press("id:session-tools-btn")
	h.Find("id:tool-rm")
	if len(h.Query("id:tool-kill"))+len(h.Query("id:tool-interrupt")) != 0 {
		t.Fatal("a finished terminal offers interrupt or kill")
	}
}
