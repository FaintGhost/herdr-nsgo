package main

import (
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/core"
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
