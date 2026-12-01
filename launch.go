package main

import (
	_ "embed"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// The system shows nsgo.yaml's launch_screen until the app draws, and NSGo offers no hook into how
// it leaves. So the app's first frame repeats it (the same background, the same icon in the same
// place) and plays the exit chosen on the motion board (l-scale) itself: the icon grows a little
// and fades while the cover lets the home screen through, which rises into place.

//go:embed assets/Launch.png
var launchIconPNG []byte

// Launch screen colours, as nsgo.yaml's launch_screen gives them to the system.
var (
	launchBgLight = core.RGB(0xf5f5f7)
	launchBgDark  = core.RGB(0x0d0d0f)
)

const (
	launchIconSize  = 128 // points: the system fits the launch image into 128 × 128
	launchIconGrow  = 1.18
	launchExit      = 260 * time.Millisecond
	launchRiseFirst = 60 * time.Millisecond // the first home block starts rising after the icon begins to go
	launchRiseStep  = 40 * time.Millisecond
	launchRiseFrom  = 18 // points below its place
)

// launchCover repeats the launch screen over the app and takes itself away once its exit has played.
func launchCover(cx *core.Scope, gone func()) core.Node {
	cover := core.NewAnimatedValue(cx, 1)
	iconOp := core.NewAnimatedValue(cx, 1)
	iconScale := core.NewAnimatedValue(cx, 1)
	cx.StartAnimation(core.Parallel(
		core.Timing(cover, 0, core.TimingConfig{Duration: launchExit, Easing: chatEaseOut}),
		core.Timing(iconOp, 0, core.TimingConfig{Duration: launchExit, Easing: chatEaseOut}),
		core.Timing(iconScale, launchIconGrow, core.TimingConfig{Duration: launchExit, Easing: chatEaseOut}),
	), func(bool) { gone() })
	return core.View{
		TestID: "launch-cover",
		Style: core.Style{
			Position:       core.Absolute,
			Top:            core.Pt(0),
			Left:           core.Pt(0),
			Right:          core.Pt(0),
			Bottom:         core.Pt(0),
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifyCenter,
			Animated:       &core.AnimatedStyle{Opacity: cover},
		},
		StyleFunc: func() core.Style {
			if cx.Env().Dark() {
				return core.Style{Background: launchBgDark}
			}
			return core.Style{Background: launchBgLight}
		},
		Children: []core.Node{
			core.Image{
				TestID: "launch-icon",
				Source: core.ImageSource{Data: launchIconPNG, Size: core.Size{Width: launchIconSize, Height: launchIconSize}},
				Style: core.Style{
					Width:    core.Pt(launchIconSize),
					Height:   core.Pt(launchIconSize),
					Animated: &core.AnimatedStyle{Opacity: iconOp, Scale: iconScale},
				},
			},
		},
	}
}

// launchRise is how the home screen's blocks rise at launch: block i rises from below after its
// stagger. It holds only for the home screen the app opens on; later ones show as they are.
type launchRise struct{ active bool }

// take reports whether this home screen rises, and spends the launch's rise.
func (r *launchRise) take() bool {
	on := r.active
	r.active = false
	return on
}

// homeRise is the animated style of the home screen's block i: rising at launch, nil otherwise.
func homeRise(cx *core.Scope, rising bool, i int) *core.AnimatedStyle {
	if !rising || ui.ReduceMotion(cx) {
		return nil
	}
	op := core.NewAnimatedValue(cx, 0)
	y := core.NewAnimatedValue(cx, launchRiseFrom)
	sc := core.NewAnimatedValue(cx, 0.98)
	cx.StartAnimation(core.Sequence(core.Delay(launchRiseFirst+time.Duration(i)*launchRiseStep), core.Parallel(
		core.Timing(op, 1, core.TimingConfig{Duration: 200 * time.Millisecond, Easing: chatEaseOut}),
		core.Spring(y, 0, motionRiseSpring),
		core.Spring(sc, 1, motionRiseSpring),
	)), nil)
	return &core.AnimatedStyle{Opacity: op, TranslateY: y, Scale: sc}
}
