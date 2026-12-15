package main

import (
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// Motion follows the "有分量的弹性" direction chosen on the motion-direction board: every spring
// shares one damping ratio, a slight overshoot that stops at once, and differs only by its period.
// Retune the feel here, nowhere else.
const motionDampingRatio = 0.82

// Spring periods (the undamped natural period, as NSGo's LayoutSpring Response).
const (
	motionPressResponse    = 300 * time.Millisecond // a pressed row or button springing back
	motionToastResponse    = 300 * time.Millisecond // a toast or status line settling
	motionSheetResponse    = 380 * time.Millisecond // a sheet or panel settling
	motionArriveResponse   = 380 * time.Millisecond // a chat turn rising into place
	motionRiseResponse     = 420 * time.Millisecond // a home block rising at launch
	motionLayoutResponse   = 350 * time.Millisecond // an in-place layout change (a card expanding)
	motionExpandResponse   = 450 * time.Millisecond // a session row opening into the chat
	motionCollapseResponse = 420 * time.Millisecond // the chat closing back into its row
)

// springFor is a unit-mass spring with the shared damping ratio and the given period.
func springFor(response time.Duration) core.SpringConfig {
	w := 2 * math.Pi / response.Seconds()
	return core.SpringConfig{Mass: 1, Stiffness: w * w, Damping: 2 * motionDampingRatio * w}
}

// layoutSpring is a frame spring with the shared damping ratio and the given period.
func layoutSpring(response time.Duration) *core.LayoutTransition {
	return &core.LayoutTransition{Curve: core.LayoutSpring, Response: response, DampingRatio: motionDampingRatio}
}

// layoutFade fades appearing or leaving views; LayoutScale also grows or shrinks them from their centre.
func layoutFade(d time.Duration, p core.LayoutProperty) *core.LayoutTransition {
	return &core.LayoutTransition{Curve: core.LayoutEaseInEaseOut, Duration: d, Property: p}
}

var (
	// Native 120fps springs, by what they move.
	MoshiPressSpring = springFor(motionPressResponse)
	MoshiSheetSpring = springFor(motionSheetResponse)
	MoshiToastSpring = springFor(motionToastResponse)
	chatArriveSpring = springFor(motionArriveResponse)
	motionRiseSpring = springFor(motionRiseResponse)

	// motionLayout animates an in-place layout change: frames spring, views that come and go fade.
	motionLayout = core.LayoutAnimation{
		Create: layoutFade(200*time.Millisecond, core.LayoutOpacity),
		Update: layoutSpring(motionLayoutResponse),
		Delete: layoutFade(160*time.Millisecond, core.LayoutOpacity),
	}
)

// sessionMatchID ties a session's row to its page, so opening one is the other moving.
func sessionMatchID(key TermKey) string { return "session:" + key.String() }

var (
	// motionOpen opens a row into its session page; the tab shell behind it shrinks away.
	motionOpen = core.LayoutAnimation{
		Create: layoutFade(200*time.Millisecond, core.LayoutOpacity),
		Update: layoutSpring(motionExpandResponse),
		Delete: layoutFade(220*time.Millisecond, core.LayoutScale),
	}
	// motionClose closes the page back into its row; a page whose row is gone shrinks away.
	motionClose = core.LayoutAnimation{
		Create: layoutFade(220*time.Millisecond, core.LayoutScale),
		Update: layoutSpring(motionCollapseResponse),
		Delete: layoutFade(180*time.Millisecond, core.LayoutScale),
	}
	// motionCloseUnmatched closes a page that cannot travel to its row: it shrinks away.
	motionCloseUnmatched = core.LayoutAnimation{Create: motionClose.Create, Delete: motionClose.Delete}
)

// Once a page has opened out of its row, its content fades in.
const (
	motionContentDelay = 120 * time.Millisecond
	motionContentFade  = 160 * time.Millisecond
)

// Full-screen pages (Settings and its pages) change by a short sideways shift with a fade, as
// Material's shared axis: the page you go to comes in from the right, the one you go back to from the
// left, so the direction says which way you went.
const (
	motionPageResponse = 380 * time.Millisecond
	motionPageShift    = 28.0 // points
	motionPageFade     = 200 * time.Millisecond
)

var motionPageSpring = springFor(motionPageResponse)

// pageDepth is how deep a full-screen page sits: the tabs 0, Settings 1, a page of Settings 2.
func pageDepth(page string) int {
	switch page {
	case "":
		return 0
	case "settings":
		return 1
	default:
		return 2
	}
}

// pageEnter brings a page in: from the right when it is deeper than the page it replaces, from the
// left when it is shallower. With reduced motion it is simply there.
func pageEnter(cx *core.Scope, deeper bool) *core.AnimatedStyle {
	if cx == nil || ui.ReduceMotion(cx) {
		return nil
	}
	shift := motionPageShift
	if !deeper {
		shift = -shift
	}
	x := core.NewAnimatedValue(cx, shift)
	op := core.NewAnimatedValue(cx, 0)
	cx.StartAnimation(core.Parallel(
		core.Spring(x, 0, motionPageSpring),
		core.Timing(op, 1, core.TimingConfig{Duration: motionPageFade, Easing: chatEaseOut}),
	), nil)
	return &core.AnimatedStyle{TranslateX: x, Opacity: op}
}

// pageLayer holds a full-screen page and brings it in with pageEnter when it replaced another.
func pageLayer(cx *core.Scope, enter *core.AnimatedStyle, page core.Node) core.Node {
	return core.View{
		Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Width: core.Pct(100), Animated: enter},
		Children: []core.Node{page},
	}
}

// The 聊天/终端 switch in a session cross-fades the view that comes in and slides it a little from the
// side of its segment (终端 from the right, 聊天 from the left), so the swap reads as one movement and
// not a cut.
const (
	motionModeShift = 14.0 // points
	motionModeFade  = 160 * time.Millisecond
)

var motionModeSpring = springFor(320 * time.Millisecond)

type modeSwap struct {
	op, x *core.AnimatedValue
}

func newModeSwap(cx *core.Scope) *modeSwap {
	return &modeSwap{op: core.NewAnimatedValue(cx, 1), x: core.NewAnimatedValue(cx, 0)}
}

// style is what both the chat and the terminal layer wear; only the shown one is drawn.
func (m *modeSwap) style() *core.AnimatedStyle {
	return &core.AnimatedStyle{Opacity: m.op, TranslateX: m.x}
}

// play brings in the view just switched to. toTerminal says which way it comes from.
func (m *modeSwap) play(cx *core.Scope, toTerminal bool) {
	if ui.ReduceMotion(cx) {
		return
	}
	shift := motionModeShift
	if !toTerminal {
		shift = -shift
	}
	m.op.Set(0)
	m.x.Set(shift)
	cx.StartAnimation(core.Parallel(
		core.Timing(m.op, 1, core.TimingConfig{Duration: motionModeFade, Easing: chatEaseOut}),
		core.Spring(m.x, 0, motionModeSpring),
	), nil)
}

// motionSelect eases a control's fill in and out when it becomes the chosen one (filter pills, the
// 聊天/终端 switch, segmented settings), so picking one reads as a quick change and not a blink.
var motionSelect = core.Transition{
	Duration:   180 * time.Millisecond,
	Easing:     core.EaseOut,
	Properties: core.TransitionBackground | core.TransitionBorder | core.TransitionShadow,
}
