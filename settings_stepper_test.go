package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

// stepTo presses a stepper button until the value reaches want, then checks that the button
// that would go past it no longer takes presses while the other one still does.
func stepTo(t *testing.T, h *nsgotest.App, get func() float32, decID, incID string, want float32) {
	t.Helper()
	btn := incID
	if want < get() {
		btn = decID
	}
	for i := 0; i < 20 && get() != want; i++ {
		h.Press("id:" + btn)
	}
	if get() != want {
		t.Fatalf("value %v after stepping, want %v", get(), want)
	}
	other := decID
	if btn == decID {
		other = incID
	}
	if !h.Find("id:" + btn).Props.Disabled {
		t.Fatalf("%s still takes presses at the limit %v", btn, want)
	}
	if h.Find("id:" + other).Props.Disabled {
		t.Fatalf("%s is off at the limit %v though it can still step back", other, want)
	}
}

// The terminal font stepper stops at its limits, and its button at a limit says so.
func TestSettingsStepperStopsAtLimits(t *testing.T) {
	h, a := openSettings(t)
	get := a.vtFontSize.Get
	stepTo(t, h, get, "font-dec-btn", "font-inc-btn", vtFontMin)
	stepTo(t, h, get, "font-dec-btn", "font-inc-btn", vtFontMax)
}

// The fonts page sizes both texts with the same stepper as the settings page, with the same limits.
func TestFontsPageSteppers(t *testing.T) {
	h, a := openSettingsPage(t, "fonts")
	h.ScrollIntoView("id:body-font-inc-btn")
	h.Find("text:聊天正文字号")
	h.Find("text:代码与终端字号")
	stepTo(t, h, a.bodyFontSize.Get, "body-font-dec-btn", "body-font-inc-btn", bodyFontMax)
	stepTo(t, h, a.bodyFontSize.Get, "body-font-dec-btn", "body-font-inc-btn", bodyFontMin)
	stepTo(t, h, a.vtFontSize.Get, "fonts-vt-dec-btn", "fonts-vt-inc-btn", vtFontMin)
	if len(h.Query("text:A+")) != 0 || len(h.Query("text:A-")) != 0 {
		t.Fatal("the fonts page still shows the old A-/A+ buttons")
	}
}
