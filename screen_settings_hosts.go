package main

import "github.com/nsgo-dev/nsgo/core"

// hostLabel is a host's name as the user gave it, or its id.
func (a *App) hostLabel(id string) string {
	for _, h := range a.Hosts() {
		if h.ID == id && h.Label != "" {
			return h.Label
		}
	}
	return id
}

// settingsHostsScreen lists the hosts this phone trusts (the settings-redesign board's host-a).
func (u *uiController) settingsHostsScreen(cx *core.Scope) core.Node {
	a := u.app
	return settingsSubpage(cx, a, "hosts", "已信任的主机", func() { u.subPage.Set("settings") }, nil)
}
