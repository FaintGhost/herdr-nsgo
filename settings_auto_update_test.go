package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func autoUpdateSwitchAfterPresses(t *testing.T, opts ...nsgotest.Option) []bool {
	t.Helper()
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node { _, n := testSeededApp(cx); return n },
		append([]nsgotest.Option{nsgotest.Size(390, 844)}, opts...)...)
	h.Press("id:home-settings-btn")
	h.ScrollIntoView("id:settings-auto-update")
	got := []bool{h.Find("id:settings-auto-update").Props.Checked}
	for i := 0; i < 2; i++ {
		h.Press("id:settings-auto-update")
		got = append(got, h.Find("id:settings-auto-update").Props.Checked)
	}
	return got
}

// On Android the app checks its own appcast, and an APK the app installed itself reports its
// installer as a store, so NSGo's updater ignores its preference: the switch must still turn.
func TestAutoUpdateSwitchTurnsOnAndroid(t *testing.T) {
	got := autoUpdateSwitchAfterPresses(t,
		nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}),
		nsgotest.UpdaterState(core.UpdaterState{Managed: core.UpdaterStore, Store: "dev.herdr.nsgo"}))
	if want := []bool{true, false, true}; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("Android auto-update switch after presses = %v, want %v", got, want)
	}
}

func TestAutoUpdateSwitchTurnsElsewhere(t *testing.T) {
	got := autoUpdateSwitchAfterPresses(t, nsgotest.UpdaterState(core.UpdaterState{Managed: core.UpdaterSelf, AutomaticChecks: false}))
	if want := []bool{false, true, false}; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("auto-update switch after presses = %v, want %v", got, want)
	}
}

func TestAndroidUpdateCheckDue(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	hour := int64(time.Hour / time.Second)
	cases := []struct {
		name    string
		on      bool
		version string
		last    int64
		want    bool
	}{
		{"off", false, "1.0.24", 0, false},
		{"development build", true, "1.0.0", 0, false},
		{"never checked", true, "1.0.24", 0, true},
		{"checked an hour ago", true, "1.0.24", now.Unix() - hour, false},
		{"checked a day ago", true, "1.0.24", now.Unix() - 24*hour, true},
		{"clock set back", true, "1.0.24", now.Unix() + hour, true},
	}
	for _, c := range cases {
		if got := androidUpdateCheckDue(c.on, c.version, c.last, now); got != c.want {
			t.Errorf("%s: androidUpdateCheckDue = %v, want %v", c.name, got, c.want)
		}
	}
}
