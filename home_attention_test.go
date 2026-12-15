package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A session waiting on you shows once on home, as its 需要你 card, not again as a ready row.
func TestHomeBlockedSessionShowsOnlyItsCard(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, node := testSeededApp(cx)
		return node
	}, nsgotest.Size(390, 844))
	h.Find("id:attention-card-kr::t7")
	h.Find("id:attention-card-kr::t8")
	if n := len(h.Query("id:session-row-kr::t7")) + len(h.Query("id:session-row-kr::t8")); n != 0 {
		t.Fatalf("blocked sessions also listed as rows (%d)", n)
	}
	h.Find("id:session-row-mac::t1")
	h.Find("text:运行中 · 1")
	if len(h.Query("id:home-group-idle")) != 0 {
		t.Fatal("no ready or idle session is left to list")
	}
}

// With only blocked sessions on a machine, home shows their cards without claiming nothing is active.
func TestHomeOnlyBlockedSessionsNoEmptyCard(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, node := testSeededApp(cx)
		return node
	}, nsgotest.Size(390, 844))
	h.Press("id:pill-inst-kr")
	h.Find("id:attention-card-kr::t7")
	if len(h.Query("id:home-empty-new-btn")) != 0 {
		t.Fatal("empty-state card shown under 需要你 cards")
	}
}
