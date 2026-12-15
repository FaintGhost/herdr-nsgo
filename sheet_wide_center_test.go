package main

import (
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// On a wide window a sheet is capped at 560pt and sits in the middle, not against the left edge.
func TestSheetCentredOnWideWindow(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, root := testSeededApp(cx)
		return root
	}, nsgotest.Size(1280, 800))
	h.Press("id:fab-new-session")
	b := h.Find("id:sheet-new-session").Bounds()
	if b.Size.Width > 561 {
		t.Fatalf("sheet is %.0fpt wide, want at most 560", b.Size.Width)
	}
	left, right := b.Origin.X, 1280-(b.Origin.X+b.Size.Width)
	if math.Abs(float64(left-right)) > 1 {
		t.Errorf("sheet sits %.0fpt from the left and %.0fpt from the right, want it centred", left, right)
	}
}
