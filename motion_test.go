package main

import (
	"math"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// Every spring in the app springs the way the motion board settled on: damping ratio 0.82, with the
// period its name was declared with, so retuning the feel is one constant.
func TestMotionSpringsShareOneDampingRatio(t *testing.T) {
	springs := map[string]struct {
		cfg      core.SpringConfig
		response time.Duration
	}{
		"press":  {MoshiPressSpring, motionPressResponse},
		"sheet":  {MoshiSheetSpring, motionSheetResponse},
		"toast":  {MoshiToastSpring, motionToastResponse},
		"arrive": {chatArriveSpring, motionArriveResponse},
		"rise":   {motionRiseSpring, motionRiseResponse},
	}
	for name, s := range springs {
		k, c, m := s.cfg.Stiffness, s.cfg.Damping, s.cfg.Mass
		ratio := c / (2 * math.Sqrt(k*m))
		period := 2 * math.Pi / math.Sqrt(k/m)
		if math.Abs(ratio-motionDampingRatio) > 1e-9 {
			t.Errorf("%s: damping ratio %.3f, want %.2f", name, ratio, motionDampingRatio)
		}
		if math.Abs(period-s.response.Seconds()) > 1e-9 {
			t.Errorf("%s: period %.3fs, want %v", name, period, s.response)
		}
	}
	if motionDampingRatio != 0.82 {
		t.Fatalf("damping ratio %.2f, the board chose 0.82", motionDampingRatio)
	}

	up := motionLayout.Update
	if up == nil || up.Curve != core.LayoutSpring || up.DampingRatio != motionDampingRatio {
		t.Fatalf("layout changes spring with %+v, want a %.2f spring", up, motionDampingRatio)
	}
	for name, tr := range map[string]*core.LayoutTransition{"create": motionLayout.Create, "delete": motionLayout.Delete} {
		if tr == nil || tr.Duration > 250*time.Millisecond {
			t.Fatalf("%s: %+v, want a short fade", name, tr)
		}
	}
}
