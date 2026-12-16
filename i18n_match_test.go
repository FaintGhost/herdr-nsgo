package main

import (
	"testing"

	"github.com/herdr/herdr-nsgo/locales"
)

func TestSystemLanguageFallsBackToEnglish(t *testing.T) {
	for locale, want := range map[string]string{
		"zh-Hans":    langZh,
		"zh-CN":      langZh,
		"zh_CN":      langZh,
		"zh-Hant-TW": langZh,
		"zh-HK":      langZh,
		"en":         langEn,
		"en-GB":      langEn,
		"ja-JP":      langEn,
		"fr":         langEn,
		"de_DE":      langEn,
		"":           langZh,
	} {
		if got := matchLanguage(locale); got != want {
			t.Errorf("matchLanguage(%q) = %q, want %q", locale, got, want)
		}
	}
}

func TestProjectBrowseProblemsAreSaidInTheAppsWords(t *testing.T) {
	for stderr, want := range map[string]string{
		"herdr:outside\n":  tr().HomeProjOutside(),
		"herdr:binary":     tr().HomeProjBinary(),
		"herdr:not-utf8":   tr().HomeProjNotUTF8(),
		"herdr:gone":       tr().HomeProjGone(),
		"":                 tr().HomeProjReadFailed(),
		"fatal: not a git": "fatal: not a git",
	} {
		if got := projectBrowseProblem(stderr); got != want {
			t.Errorf("projectBrowseProblem(%q) = %q, want %q", stderr, got, want)
		}
	}
}

// A model list cached while the app was in Chinese reads in English after a switch, and a
// description the host gave stays as given.
func TestCachedModelDescriptionsFollowTheLanguage(t *testing.T) {
	zh := builtinAgentCatalogIn("claude", locales.In(langZh))
	cached := AgentCatalog{Models: append([]AgentModelOption{{ID: "custom", Label: "Custom", Detail: "from the host"}}, zh.Models...)}

	setShownLang(langEn)
	t.Cleanup(func() { setShownLang("") })
	got := relocalizeCatalog("claude", cached)

	en := builtinAgentCatalogIn("claude", locales.In(langEn))
	if got.Models[0].Detail != "from the host" {
		t.Errorf("the host's own description changed: %q", got.Models[0].Detail)
	}
	for i, m := range en.Models {
		if got.Models[i+1].Detail != m.Detail {
			t.Errorf("model %s reads %q, want %q", m.ID, got.Models[i+1].Detail, m.Detail)
		}
	}
	if cached.Models[1].Detail != zh.Models[0].Detail {
		t.Error("relocalizeCatalog changed the catalog it was given")
	}
}
