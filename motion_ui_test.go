package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func startMotionApp(t *testing.T, opts ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, root := testSeededApp(cx)
		return root
	}, opts...)
}

// On a phone the tapped row opens into the chat and the chat closes back into it: the session page
// starts at the row's frame, then springs to full screen, and the row starts from the page's frame.
func TestSessionOpensFromItsRow(t *testing.T) {
	h := startMotionApp(t, nsgotest.Size(390, 844), nsgotest.ManualFrames())
	row := h.Find("id:session-row-mac::t1").ShownFrame

	h.Press("id:session-row-mac::t1")
	la := h.LayoutAnimation
	if la == nil || la.Update == nil || la.Update.Curve != core.LayoutSpring ||
		la.Update.DampingRatio != motionDampingRatio || la.Update.Response != motionExpandResponse {
		t.Fatalf("opening animates %+v, want the expand spring", la)
	}
	page := h.Find("id:screen-session")
	if page.ShownFrame.Size.Height >= page.Frame.Size.Height-1 || page.ShownFrame.Origin.Y < row.Origin.Y-1 {
		t.Fatalf("the page shows %+v of %+v, want it to start at the row %+v", page.ShownFrame, page.Frame, row)
	}

	h.Advance(time.Second) // the page finishes opening
	h.Press("id:session-back-btn")
	la = h.LayoutAnimation
	if la == nil || la.Update == nil || la.Update.Response != motionCollapseResponse {
		t.Fatalf("closing animates %+v, want the collapse spring", la)
	}
	back := h.Find("id:session-row-mac::t1")
	if back.ShownFrame.Size.Height <= back.Frame.Size.Height+1 {
		t.Fatalf("the row shows %+v of %+v, want it to start from the page", back.ShownFrame, back.Frame)
	}
}

// With reduced motion nothing travels: opening and closing switch without a layout animation.
func TestReduceMotionOpensWithoutTravel(t *testing.T) {
	h := startMotionApp(t, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{ReduceMotion: true}))
	h.Press("id:session-row-mac::t1")
	h.Find("id:screen-session")
	if la := h.LayoutAnimation; la != nil && la.Update != nil && la.Update.Response == motionExpandResponse {
		t.Fatalf("reduced motion still springs the page open: %+v", la)
	}
}

// Side by side, the list stays while the session shows beside it: nothing opens out of the row.
func TestWideLayoutOpensInPlace(t *testing.T) {
	h := startMotionApp(t, nsgotest.Size(1280, 800))
	h.Press("id:session-row-mac::t1")
	h.Find("id:screen-session")
	if la := h.LayoutAnimation; la != nil && la.Update != nil && la.Update.Response == motionExpandResponse {
		t.Fatalf("the wide layout springs the session open: %+v", la)
	}
}

// The page keeps its MatchID when the session changes inside it, so after a switch it no longer names
// the session on screen: closing then shrinks the page away rather than flying into the first row.
func TestSwitchedSessionClosesWithoutTravel(t *testing.T) {
	var u *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		root, ctrl := rootWithController(cx, a)
		u = ctrl
		return root
	}, nsgotest.Size(390, 844), nsgotest.ManualFrames())
	h.Press("id:session-row-mac::t1")
	h.Advance(time.Second)
	u.openSession(nil, TermKey{InstanceID: "kr", Addr: "t7"})
	h.Advance(time.Second)
	h.Press("id:session-back-btn")
	if la := h.LayoutAnimation; la == nil || la.Update != nil || la.Delete == nil {
		t.Fatalf("closing a switched page animates %+v, want it to shrink away without travel", la)
	}
}
