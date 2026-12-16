package main

import (
	"strings"
	"sync/atomic"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/herdr/herdr-nsgo/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
)

// The app speaks Simplified Chinese (the source) and English; locales/*.yaml hold the words.
const (
	langSystem = ""
	langZh     = "zh-Hans"
	langEn     = "en"
)

// normalizeLanguage keeps a stored language the app knows; anything else follows the system.
func normalizeLanguage(l string) string {
	switch l {
	case langZh, langEn:
		return l
	}
	return langSystem
}

// matchLanguage is the language the app shows in a locale. Chinese of any script or region reads
// the Simplified Chinese there is; every other language gets English, not the catalog's source
// language, which a French or Japanese reader could not read at all. No locale at all (a test,
// a host that reports none) keeps the source language.
func matchLanguage(locale string) string {
	if locale == "" || i18n.IsPseudo(locale) {
		return locales.Catalog.Match(locale)
	}
	base := strings.ToLower(locale)
	if i := strings.IndexAny(base, "-_"); i >= 0 {
		base = base[:i]
	}
	if base == "zh" {
		return langZh
	}
	return langEn
}

// The catalog's own match (set as package locales initializes) falls back to the source language;
// the app's replaces it.
func init() { core.SetLanguageMatch(matchLanguage) }

// shownLang is the language the root view was last built in (main.go sets it from
// i18n.Language). Code with no scope at hand, such as a toast or a time label built in a
// callback, says its words in it through tr(); the root rebuilds on a change, so what is
// on screen follows.
var shownLang atomic.Value // string

func setShownLang(l string) { shownLang.Store(l) }

// tr returns the app's words in the language on screen; before the first build, and in
// tests that build no root, the source language (Simplified Chinese).
func tr() locales.Messages {
	l, _ := shownLang.Load().(string)
	if l == "" {
		l = langZh
	}
	return locales.In(l)
}

// The connection layer's errors speak through the catalog (see Words).
func init() {
	hc.Words = hc.ErrorWords{
		HostKeyChanged: func(host, expected, got string) string { return tr().HomeHostKeyChanged(host, expected, got) },
		HostKeyUnknown: func() string { return tr().HomeHostKeyAskProblem() },
		KeyUnreadable:  func(err string) string { return tr().AppKeyUnreadable(err) },
		NoCredentials:  func() string { return tr().AppNoCredentials() },
	}
}
