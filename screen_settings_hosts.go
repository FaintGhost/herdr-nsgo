package main

import (
	"strconv"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
)

// hostLabel is a host's name as the user gave it, or as its machine reports it, or its id.
func (a *App) hostLabel(id string) string {
	for _, h := range a.Hosts() {
		if h.ID == id && h.Label != "" {
			return h.Label
		}
	}
	for _, in := range a.instances.Get() {
		if in.InstanceID == id && in.InstanceName != "" {
			return in.InstanceName
		}
	}
	return id
}

// trustedHostSubtitle is where a trusted host is and the day it was first seen.
func trustedHostSubtitle(r hc.TOFURecord, now time.Time) string {
	if r.FirstSeenMS <= 0 {
		return r.Address
	}
	seen := time.UnixMilli(r.FirstSeenMS).Local()
	day := tr().SettingsHostSeenDay(int(seen.Month()), seen.Day())
	if seen.Year() != now.Year() {
		day = tr().SettingsHostSeenDayYear(strconv.Itoa(seen.Year()), int(seen.Month()), seen.Day())
	}
	if r.Address == "" {
		return tr().SettingsHostFirstSeen(day)
	}
	return r.Address + " · " + tr().SettingsHostFirstSeen(day)
}

// settingsHostsScreen lists the hosts this phone trusts (the settings-redesign board's host-a).
// A row opens a sheet with the whole fingerprint, which is the only place trust is revoked.
func (u *uiController) settingsHostsScreen(cx *core.Scope) core.Node {
	a := u.app
	open := core.NewSignal(cx, "")
	closeSheet := func() { open.Set("") }

	list := core.Each(
		a.tofuRecords.Get,
		func(r hc.TOFURecord) string { return r.HostID },
		func(cx *core.Scope, item func() hc.TOFURecord, idx func() int) core.Node {
			return core.View{Children: []core.Node{
				core.Show{When: func() bool { return idx() > 0 }, Then: func(cx *core.Scope) core.Node { return InsetDivider(cx, a, 14) }},
				settingsRow(cx, a, "host-row-"+item().HostID,
					func() string { return a.hostLabel(item().HostID) },
					func() string { return trustedHostSubtitle(item(), time.Now()) },
					nil, func() { open.Set(item().HostID) }),
			}}
		},
	)

	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		Children: []core.Node{
			settingsSubpage(cx, a, "hosts", tr().SettingsTrustedHosts(), func() { u.subPage.Set("settings") }, nil,
				core.Show{
					When: func() bool { return len(a.tofuRecords.Get()) > 0 },
					Then: func(cx *core.Scope) core.Node {
						return core.View{Style: core.Style{Gap: Tokens.Space2}, Children: []core.Node{
							GroupCard(cx, a, "", []core.Node{list}),
							settingsNote(cx, a, tr().SettingsHostsTapHint()),
						}}
					},
					Else: func(cx *core.Scope) core.Node {
						return EmptyStateCard(cx, a, tr().SettingsNoTrustedHosts(), tr().SettingsHostsEmptyHint(), "", "", nil)
					},
				},
			),
			core.Presence{When: func() bool { return open.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				id := open.Get()
				rec, _ := a.tofu.Get(id)
				body := []core.Node{
					core.View{
						Style: core.Style{Gap: Tokens.Space1},
						Children: []core.Node{
							core.Text{Content: tr().SettingsHostFingerprint(), StyleFunc: func() core.Style {
								return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightMedium}
							}},
							core.View{
								TestID: "host-fingerprint",
								StyleFunc: func() core.Style {
									return core.Style{Background: a.paletteOf(cx).SurfaceRaised, CornerRadius: Tokens.RadiusCtrl, Padding: core.Symmetric(Tokens.Space2, Tokens.Space3)}
								},
								Children: []core.Node{core.Text{
									Content:    rec.Fingerprint,
									Selectable: core.SelectableOn,
									StyleFunc: func() core.Style {
										return core.Style{Color: a.paletteOf(cx).Text, FontSize: Tokens.FontMonoMeta, FontFamily: a.MonoFontFamily()}
									},
								}},
							},
						},
					},
					core.Text{Content: tr().SettingsHostFingerprintNote(), StyleFunc: func() core.Style {
						return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption}
					}},
					core.View{TestID: "host-revoke-note", Children: []core.Node{core.Text{
						Content: tr().SettingsHostRevokeNote(),
						StyleFunc: func() core.Style {
							return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption}
						},
					}}},
					ActionButton(cx, a, "host-revoke-btn", tr().SettingsHostRevoke(), ActionDanger, func() {
						a.tofu.Revoke(id)
						closeSheet()
						a.notifyToastWithKind(tr().SettingsHostRevoked(a.hostLabel(id)), toastSuccess)
					}),
				}
				return SheetModal(cx, a, "host-sheet", a.hostLabel(id), "host-sheet-close", closeSheet, body)
			}},
		},
	}
}
