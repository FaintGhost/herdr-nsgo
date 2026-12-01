package main

import "github.com/nsgo-dev/nsgo/core"

// settingsSnippetsScreen manages the snippets (the settings-redesign board's snip-a).
func (u *uiController) settingsSnippetsScreen(cx *core.Scope) core.Node {
	a := u.app
	return settingsSubpage(cx, a, "snippets", "常用短语", func() { u.subPage.Set("settings") }, nil)
}
