package main

import (
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// The theme and terminal-colour pickers are 2×2 grids: every tile in a grid is the same width and
// the columns line up, whichever tile is picked and however long its name is.
func TestThemePickerGridsHaveEqualColumns(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node { _, n := testSeededApp(cx); return n }, nsgotest.Size(390, 844))
	h.Press("id:home-settings-btn")
	h.Press("id:settings-open-theme")

	grids := [][]string{
		{"theme-preset-" + string(PresetStudio), "theme-preset-" + string(PresetPaper), "theme-preset-" + string(PresetNordic), "theme-preset-" + string(PresetEmerald)},
		{"vt-scheme-" + string(VTSchemeGraphite), "vt-scheme-" + string(VTSchemeTokyo), "vt-scheme-" + string(VTSchemeCatppuccin), "vt-scheme-" + string(VTSchemeGruvbox)},
	}
	check := func(when string) {
		t.Helper()
		for _, ids := range grids {
			var b [4]core.Bounds
			for i, id := range ids {
				b[i] = h.Find("id:" + id).Bounds()
			}
			for i := 1; i < 4; i++ {
				if math.Abs(float64(b[i].Size.Width-b[0].Size.Width)) > 0.5 {
					t.Errorf("%s: %s is %v wide, %s is %v", when, ids[i], b[i].Size.Width, ids[0], b[0].Size.Width)
				}
			}
			if math.Abs(float64(b[2].Origin.X-b[0].Origin.X)) > 0.5 || math.Abs(float64(b[3].Origin.X-b[1].Origin.X)) > 0.5 {
				t.Errorf("%s: columns do not line up: %v %v / %v %v", when, b[0].Origin.X, b[1].Origin.X, b[2].Origin.X, b[3].Origin.X)
			}
		}
	}
	check("first tiles picked")
	h.Press("id:" + grids[0][3])
	h.Press("id:" + grids[1][1])
	h.Settle()
	check("other tiles picked")
}
