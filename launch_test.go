package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// The app's first frame repeats the system launch screen, then the icon grows and fades and the
// cover lets the home screen through; once it has, it is gone.
func TestLaunchCoverLeavesAfterFirstLayout(t *testing.T) {
	h := startMotionApp(t, nsgotest.Size(390, 844), nsgotest.ManualFrames())
	if f := h.Find("id:launch-cover").Frame; f.Size.Width != 390 || f.Size.Height != 844 {
		t.Fatalf("the launch cover is %+v, want the whole screen", f)
	}
	if f := h.Find("id:launch-icon").Frame; f.Size.Width != launchIconSize || f.Origin.X != (390-launchIconSize)/2 {
		t.Fatalf("the launch icon is %+v, want 128 pt centred as the system draws it", f)
	}
	h.Advance(time.Second)
	if n := len(h.Query("id:launch-cover")); n != 0 {
		t.Fatalf("the launch cover is still there a second later")
	}
}

// Under reduced motion the launch screen cuts straight to the app.
func TestLaunchCoverSkippedWithReduceMotion(t *testing.T) {
	h := startMotionApp(t, nsgotest.Size(390, 844), nsgotest.ManualFrames(), nsgotest.Environment(core.Environment{ReduceMotion: true}))
	if n := len(h.Query("id:launch-cover")); n != 0 {
		t.Fatal("reduced motion still covers the first frame")
	}
}

// The home screen rises once, at launch: going back to it later shows it as it is.
func TestHomeRisesOnlyOnLaunch(t *testing.T) {
	h := startMotionApp(t, nsgotest.Size(390, 844), nsgotest.ManualFrames())
	if v := h.Animated("id:home-rise-feed"); v.Opacity >= 1 {
		t.Fatalf("the feed shows at opacity %v on launch, want it rising in", v.Opacity)
	}
	h.Advance(time.Second)
	h.Press("id:session-row-mac::t1")
	h.Advance(time.Second)
	h.Press("id:session-back-btn")
	if v := h.Animated("id:home-rise-feed"); v.Opacity < 1 {
		t.Fatalf("the feed rises again on return (opacity %v)", v.Opacity)
	}
}
