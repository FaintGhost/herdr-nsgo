package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestPageDepthOrdersSettingsPages(t *testing.T) {
	for page, want := range map[string]int{"": 0, "settings": 1, "settings-theme": 2, "settings-key": 2, "tokens": 2} {
		if got := pageDepth(page); got != want {
			t.Errorf("pageDepth(%q) = %d, want %d", page, got, want)
		}
	}
}

// A sheet now plays its exit before it goes, but it still goes: a closed sheet must not stay
// mounted (and keep its backdrop over the screen) once its exit is over, and it opens again.
func TestClosedSheetLeavesAfterItsExit(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, root := testSeededApp(cx)
		return root
	}, nsgotest.Size(390, 844))

	for i := 0; i < 2; i++ {
		h.Press("id:home-sort-btn")
		h.Settle()
		h.Find("id:home-sort-sheet")
		h.Back()
		h.Advance(sheetExitGrace + 100*time.Millisecond)
		h.Settle()
		if h.Exists("id:home-sort-sheet") {
			t.Fatalf("round %d: the sort sheet is still mounted after its exit", i)
		}
	}
}
