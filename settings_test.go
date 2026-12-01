package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func openSettings(t *testing.T) (*nsgotest.App, *App) {
	t.Helper()
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(390, 844))
	h.Press("id:home-settings-btn")
	h.Find("id:screen-settings")
	return h, app
}

// The settings page reads top to bottom in the board's order, in plain words.
func TestSettingsHomeReadsInOrder(t *testing.T) {
	h, _ := openSettings(t)
	var lastY core.Points = -1
	for _, title := range []string{"外观", "聊天与终端", "通知", "常用短语", "安全", "更新", "关于"} {
		v := h.Find("id:settings-section-" + title)
		h.ScrollIntoView("id:settings-section-" + title)
		y := v.WindowFrame().Origin.Y + h.Find("id:settings-scroll").Offset.Y
		if y <= lastY {
			t.Fatalf("section %q at %v comes before the one above it (%v)", title, y, lastY)
		}
		lastY = y
	}
	for _, jargon := range []string{"LRU", "TOFU", "authorized_keys", "观察模式", "帧缓存"} {
		if n := len(h.Query("text:/" + jargon + "/")); n != 0 {
			t.Errorf("the settings page still says %q", jargon)
		}
	}
	for _, id := range []string{"settings-open-theme", "settings-open-fonts", "settings-vt-dark", "font-dec-btn", "font-inc-btn",
		"settings-send-mode-queue", "settings-send-mode-steer", "settings-observe-default", "settings-notify",
		"settings-open-snippets", "settings-open-key", "settings-open-hosts", "settings-auto-update", "settings-check-update-btn", "settings-tokens-btn"} {
		h.Find("id:" + id)
	}
}

// One stepper sets the terminal's font size; segments set the theme mode and how a busy agent gets messages.
func TestSettingsStepperAndSegments(t *testing.T) {
	h, a := openSettings(t)
	before := a.vtFontSize.Get()
	h.Press("id:font-inc-btn")
	if a.vtFontSize.Get() != before+1 {
		t.Fatalf("font size %v after +, want %v", a.vtFontSize.Get(), before+1)
	}
	h.Find("text:/^13 px$/")
	h.Press("id:font-dec-btn")
	h.Press("id:theme-dark")
	if a.themeMode.Get() != ThemeDark {
		t.Fatal("the dark segment did not set the theme")
	}
	h.Press("id:settings-send-mode-steer")
	if a.DefaultSendMode() != chatSteer {
		t.Fatal("the steer segment did not set the send mode")
	}
}

// Keeping recent sessions' screens is not a choice any more: a stored "off" reads as on.
func TestFrameCacheAlwaysOn(t *testing.T) {
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.Storage().SetItem(prefsKey, `{"frame_cache_on":false,"vt_font_size":12}`)
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(390, 844))
	if !app.frameCacheOn.Get() {
		t.Fatal("a stored off turned the screen cache off")
	}
	h.Press("id:home-settings-btn")
	if n := len(h.Query("id:settings-frame-cache")); n != 0 {
		t.Fatal("the settings page still offers the screen cache switch")
	}
}

// Each of the three rows opens its page, and both its back button and the system's back return here.
func TestSettingsSubpagesBack(t *testing.T) {
	h, _ := openSettings(t)
	for _, p := range []string{"snippets", "key", "hosts"} {
		h.ScrollIntoView("id:settings-open-" + p)
		h.Press("id:settings-open-" + p)
		h.Find("id:screen-settings-" + p)
		h.Press("id:settings-" + p + "-back-btn")
		h.Find("id:screen-settings")

		h.ScrollIntoView("id:settings-open-" + p)
		h.Press("id:settings-open-" + p)
		h.Find("id:screen-settings-" + p)
		h.Back()
		h.Find("id:screen-settings")
	}
}
