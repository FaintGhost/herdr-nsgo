package main

import (
	"sync/atomic"

	"github.com/herdr/herdr-nsgo/locales"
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
