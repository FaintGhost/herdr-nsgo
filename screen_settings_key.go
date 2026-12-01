package main

import "github.com/nsgo-dev/nsgo/core"

// settingsKeyScreen shows this phone's key (the settings-redesign board's key-b).
func (u *uiController) settingsKeyScreen(cx *core.Scope) core.Node {
	a := u.app
	return settingsSubpage(cx, a, "key", "本机密钥", func() { u.subPage.Set("settings") }, nil)
}
