package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Picking English in Settings turns every word on screen to English at once, keeps the
// page you are on, and is remembered; 跟随系统 hands the choice back to the system.
func TestLanguageSwitchRebuildsInPlace(t *testing.T) {
	h, a := openSettings(t)
	h.Find("text:外观")
	h.ScrollIntoView("id:settings-lang-en")
	h.Press("id:settings-lang-en")
	h.Find("id:screen-settings")
	h.Find("text:Appearance")
	if n := len(h.Query("text:外观")); n != 0 {
		t.Fatal("Chinese still on screen after choosing English")
	}
	if a.language.Get() != langEn || loadPrefs(a.cx).Language != langEn {
		t.Fatalf("language %q not remembered (stored %q)", a.language.Get(), loadPrefs(a.cx).Language)
	}
	if got := a.snippets.Get()[2].Label; got != "Finish the remaining steps" {
		t.Fatalf("default phrase %q did not follow the language", got)
	}
	h.ScrollIntoView("id:settings-lang-system")
	h.Press("id:settings-lang-system")
	h.Find("text:外观")
	if a.language.Get() != langSystem {
		t.Fatalf("language %q after 跟随系统", a.language.Get())
	}
}

// A phone set to English opens in English with nothing chosen.
func TestEnglishSystemLocaleOpensInEnglish(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, root := testSeededApp(cx)
		return root
	}, nsgotest.Size(390, 844), nsgotest.Locale("en-US"))
	h.Press("id:home-settings-btn")
	h.Find("text:Appearance")
	h.Find("text:Language")
}
