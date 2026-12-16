package main

import (
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// The light / dark / system control in the 外观 card sits in the middle of its band: as much
// space above it (to the card's top) as below it (to the hairline over the next row).
func TestThemeSegmentedSitsCentredInItsCard(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node { _, n := testSeededApp(cx); return n }, nsgotest.Size(390, 844))
	h.Press("id:home-settings-btn")

	card := h.Find("id:settings-card-appearance").Bounds()
	seg := h.Find("id:theme-light-group").Bounds()
	next := h.Find("id:settings-open-theme").Bounds()

	above := seg.Origin.Y - card.Origin.Y
	below := next.Origin.Y - 1 - (seg.Origin.Y + seg.Size.Height) // 1pt hairline between them
	if math.Abs(float64(above-below)) > 0.5 || above < 8 {
		t.Fatalf("segmented control is off centre: %v above, %v below (card %v, control %v, next row %v)", above, below, card, seg, next)
	}
	left := seg.Origin.X - card.Origin.X
	right := card.Origin.X + card.Size.Width - (seg.Origin.X + seg.Size.Width)
	if math.Abs(float64(left-right)) > 0.5 {
		t.Fatalf("segmented control is off centre sideways: %v left, %v right", left, right)
	}
}
