package main

import (
	"fmt"
	"time"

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
func trustedHostSubtitle(r TOFURecord, now time.Time) string {
	if r.FirstSeenMS <= 0 {
		return r.Address
	}
	seen := time.UnixMilli(r.FirstSeenMS).Local()
	day := fmt.Sprintf("%d 月 %d 日", seen.Month(), seen.Day())
	if seen.Year() != now.Year() {
		day = fmt.Sprintf("%d 年 %s", seen.Year(), day)
	}
	if r.Address == "" {
		return "首次连接 " + day
	}
	return r.Address + " · 首次连接 " + day
}

// settingsHostsScreen lists the hosts this phone trusts (the settings-redesign board's host-a).
// A row opens a sheet with the whole fingerprint, which is the only place trust is revoked.
func (u *uiController) settingsHostsScreen(cx *core.Scope) core.Node {
	a := u.app
	open := core.NewSignal(cx, "")
	closeSheet := func() { open.Set("") }

	list := core.Each(
		a.tofuRecords.Get,
		func(r TOFURecord) string { return r.HostID },
		func(cx *core.Scope, item func() TOFURecord, idx func() int) core.Node {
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
			settingsSubpage(cx, a, "hosts", "已信任的主机", func() { u.subPage.Set("settings") }, nil,
				core.Show{
					When: func() bool { return len(a.tofuRecords.Get()) > 0 },
					Then: func(cx *core.Scope) core.Node {
						return core.View{Style: core.Style{Gap: Tokens.Space2}, Children: []core.Node{
							GroupCard(cx, a, "", []core.Node{list}),
							settingsNote(cx, a, "点一台主机查看它的指纹。"),
						}}
					},
					Else: func(cx *core.Scope) core.Node {
						return EmptyStateCard(cx, a, "还没有信任过任何主机", "第一次连接一台主机时，会记下它的指纹。", "", "", nil)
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
							core.Text{Content: "主机指纹", StyleFunc: func() core.Style {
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
					core.Text{Content: "第一次连接时记下了这个指纹。之后如果对方的指纹变了，App 会拒绝连接并提醒你。", StyleFunc: func() core.Style {
						return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption}
					}},
					core.View{TestID: "host-revoke-note", Children: []core.Node{core.Text{
						Content: "撤销后，下次连接会直接记下对方那时的指纹，不会再问你。只在你确认对方换过密钥时撤销。",
						StyleFunc: func() core.Style {
							return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption}
						},
					}}},
					ActionButton(cx, a, "host-revoke-btn", "撤销信任", ActionDanger, func() {
						a.tofu.Revoke(id)
						closeSheet()
						a.notifyToast("已撤销对 " + a.hostLabel(id) + " 的信任")
					}),
				}
				return SheetModal(cx, a, "host-sheet", a.hostLabel(id), "host-sheet-close", closeSheet, body)
			}},
		},
	}
}
