package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSessionHeaderPhone(t *testing.T)  { checkSessionHeader(t, 360, "header-phone") }
func TestSessionHeaderNarrow(t *testing.T) { checkSessionHeader(t, 320, "header-narrow") }
func TestSessionHeaderSplit(t *testing.T)  { checkSessionHeader(t, 680, "header-split") }

func checkSessionHeader(t *testing.T, width core.Points, shot string) {
	t.Helper()
	const title = "herdr-nsgo · 消息投递与终端体验优化"
	var a *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		var root core.Node
		a, root = testSeededApp(cx)
		snaps := a.instances.Get()
		snaps[1].Terminals[0].Name = title
		snaps[1].Terminals[0].Status.App = "pi"
		a.SeedSnapshots(snaps)
		a.routeViews.Set(map[string][]RouteView{"core-mac": {{Instance: "mac", MedianMS: 28, Alive: true, Current: true}}})
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(width, 740))
	h.Press("id:session-row-mac::t1")
	h.Advance(time.Second)
	h.Screenshot(shot)
	switcher := h.Find("id:session-switcher-btn").Bounds()
	pill := h.Find("id:session-mode-chat").Bounds()
	tools := h.Find("id:session-tools-btn").Bounds()
	check := func(wantRoute, wantLatency string) {
		t.Helper()
		label := h.Find("id:session-header-title")
		if label.Text != title {
			t.Fatalf("wrong title %q", label.Text)
		}
		name := label.Bounds()
		route := h.Find("id:session-route-tag")
		tag := route.Bounds()
		latency := h.Find("id:session-route-latency")
		delay := latency.Bounds()
		t.Logf("width %.0f name %+v route %+v latency %+v", width, name, tag, delay)
		if route.Text != wantRoute || latency.Text != " · "+wantLatency || tag.Origin.X+tag.Size.Width > delay.Origin.X || delay.Origin.Y != tag.Origin.Y {
			t.Errorf("route and latency must remain distinct: %q %q", route.Text, latency.Text)
		}
		if name.Size.Width < 72 || name.Origin.Y+name.Size.Height > tag.Origin.Y || name.Origin.X != tag.Origin.X {
			t.Errorf("title and %q need separate, left-aligned rows with space for the name", wantRoute)
		}
		for _, b := range []core.Bounds{name, tag, delay} {
			if b.Origin.X < switcher.Origin.X || b.Origin.X+b.Size.Width > switcher.Origin.X+switcher.Size.Width || b.Origin.Y < switcher.Origin.Y || b.Origin.Y+b.Size.Height > switcher.Origin.Y+switcher.Size.Height {
				t.Errorf("text %+v outside switcher %+v", b, switcher)
			}
		}
		if switcher.Size.Height > Tokens.SizeTopbar || switcher.Origin.X+switcher.Size.Width > pill.Origin.X || tools.Origin.X+tools.Size.Width > width || pill != h.Find("id:session-mode-chat").Bounds() || tools != h.Find("id:session-tools-btn").Bounds() {
			t.Error("header overflow or control shift")
		}
	}
	check("直连", "28ms")
	h.Post(func() {
		a.routeViews.Set(map[string][]RouteView{"core-mac": {{Instance: "kr", Relayed: true, MedianMS: 1234, Alive: true, Current: true}}})
	})
	h.Settle()
	h.Press("id:session-mode-vt")
	h.Advance(time.Second)
	h.Screenshot(shot + "-relay")
	check("经 kr-prod", "1234ms")
}

func TestSessionHeaderSyncRelay(t *testing.T) { checkSyncRelay(t, 360, "sync-relay") }
func TestSessionHeaderSyncSmall(t *testing.T) { checkSyncRelay(t, 320, "sync-small") }

func checkSyncRelay(t *testing.T, width core.Points, shot string) {
	t.Helper()
	var a *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		var root core.Node
		a, root = testSeededApp(cx)
		a.bodyFont.Set(BodyFontMono)
		snaps := a.instances.Get()
		snaps[0].InstanceName = "macmini"
		snaps[1].Terminals[0].Name = "herdr-nsgo · 当前会话"
		snaps[1].Terminals[0].Status.App = "claude"
		a.SeedSnapshots(snaps)
		a.routeViews.Set(map[string][]RouteView{"core-mac": {{Instance: "kr", Relayed: true, MedianMS: 113, Alive: true, Current: true}}})
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(width, 784))
	h.Press("id:session-row-mac::t1")
	h.Advance(time.Second)
	h.Post(func() { a.resuming.Set(true) })
	h.Settle()
	h.Screenshot(shot)
	h.Find("id:session-header-sync-spinner")
	tag := h.Find("id:session-route-tag").Bounds()
	title := h.Find("id:session-header-title").Bounds()
	delay := h.Find("id:session-route-latency").Bounds()
	pill := h.Find("id:session-mode-chat").Bounds()
	t.Logf("title=%+v relay=%+v latency=%+v segment=%+v", title, tag, delay, pill)
	if title.Size.Width < 72 || title.Origin.Y+title.Size.Height > tag.Origin.Y || tag.Size.Width < 61 || tag.Origin.X+tag.Size.Width > delay.Origin.X || delay.Origin.X+delay.Size.Width > pill.Origin.X-4 {
		t.Error("session name, macmini and latency need separate space while syncing")
	}
}
