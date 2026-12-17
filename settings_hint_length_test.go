package main

import (
	"testing"
	"time"
	"unicode/utf8"

	"github.com/herdr/herdr-nsgo/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Each hint under a row of the main settings screen fits on one line of a phone, in both
// languages, so a long explanation never makes a row taller than its neighbours.
func TestSettingsHintsFitOneLine(t *testing.T) {
	for lang, limit := range map[string]int{langZh: 20, langEn: 42} {
		m := locales.In(lang)
		for name, s := range map[string]string{
			"VTDark":         m.SettingsVTDarkHint(),
			"SendWhenBusy":   m.SettingsSendWhenBusyHint(),
			"ObserveDefault": m.SettingsObserveDefaultHint(),
			"Notify":         m.SettingsNotifyHint(),
			"KeepAlive":      m.SettingsKeepAliveHint(),
			"KeepAliveOut":   m.SettingsKeepAliveTimedOut(),
			"KeepAliveNot":   m.SettingsKeepAliveNotRunning(),
			"BackgroundNote": m.SettingsNotifyBackgroundNote(),
			"Key":            m.SettingsKeyHint(),
			"ClearCache":     m.SettingsClearCacheHint(),
			"AutoUpdate":     m.SettingsAutoUpdateHint(),
		} {
			if n := utf8.RuneCountInString(s); n > limit {
				t.Errorf("%s %s hint is %d characters, over %d: %q", lang, name, n, limit, s)
			}
		}
	}
}

// The note that notifications stop in the background goes once the keep-alive keeps them coming.
func TestSettingsBackgroundNoteFollowsKeepAlive(t *testing.T) {
	old := keepAliveAvailable
	keepAliveAvailable = func() bool { return true }
	defer func() { keepAliveAvailable = old }()
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node { a, n := testSeededApp(cx); app = a; return n }, nsgotest.Size(390, 844))
	h.Press("id:home-settings-btn")
	h.Advance(time.Second)
	note := "text:" + tr().SettingsNotifyBackgroundNote()
	h.Find(note)
	h.Post(func() { app.keepAliveOn.Set(true) })
	h.Advance(time.Second)
	if h.Exists(note) {
		t.Fatal("the background note still shows with the keep-alive on")
	}
}
