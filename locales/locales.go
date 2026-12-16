// Package locales says herdr-nsgo's words in Simplified Chinese, the source,
// and English: locales.For(cx).Name(...) follows the app's language as it
// changes. Edit zh-Hans.yaml and en.yaml, then run `go generate ./locales`.
package locales

//go:generate go -C .. tool nsgo i18n
