package main

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// settingsKeyScreen shows this phone's key (the settings-redesign board's key-b): one primary
// button that copies the command authorizing this phone, the public key on request, and making
// a new key behind the ⋯ menu and a confirmation.
func (u *uiController) settingsKeyScreen(cx *core.Scope) core.Node {
	a := u.app
	showPublic := core.NewSignal(cx, false)
	menuOpen := core.NewSignal(cx, false)
	confirming := core.NewSignal(cx, false)

	copyText := func(text, done string) {
		cx.SetClipboard(text)
		a.notifyToast(done)
	}
	mono := func(content func() string, testID string, maxLines int) core.Node {
		return core.View{
			TestID: testID,
			StyleFunc: func() core.Style {
				return core.Style{Background: a.paletteOf(cx).SurfaceRaised, CornerRadius: Tokens.RadiusCtrl, Padding: core.Symmetric(Tokens.Space2, Tokens.Space3)}
			},
			Children: []core.Node{core.Text{
				ContentFunc: content,
				MaxLines:    maxLines,
				Selectable:  core.SelectableOn,
				StyleFunc: func() core.Style {
					return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontMonoMeta, FontFamily: a.MonoFontFamily()}
				},
			}},
		}
	}

	more := ui.Menu{
		TestID:       "key-more-btn",
		Label:        "更多",
		Open:         menuOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) { menuOpen.Set(open) },
		Trigger:      ui.Button{Variant: ui.ButtonGhost, Icon: func() *core.SVG { return iconMore }, Label: "更多", Side: Tokens.SizeTouch},
		Align:        core.AlignEnd,
		Children: []core.Node{
			ui.MenuItem{TestID: "key-regenerate", Text: "重新生成密钥", OnSelect: func() { confirming.Set(true) }},
		},
	}

	intro := core.View{
		Style: core.Style{AlignItems: core.AlignCenter, Gap: Tokens.Space1, Padding: core.Edges{Top: 12, Bottom: 4}},
		Children: []core.Node{
			core.View{
				TestID: "key-icon",
				StyleFunc: func() core.Style {
					return core.Style{Width: core.Pt(48), Height: core.Pt(48), CornerRadius: 14, Background: a.paletteOf(cx).SurfaceRaised,
						AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Margin: core.Edges{Bottom: 6}}
				},
				Children: []core.Node{core.Icon{SVG: iconKey, StyleFunc: func() core.Style {
					return core.Style{Width: core.Pt(24), Height: core.Pt(24), Color: a.paletteOf(cx).Text}
				}}},
			},
			core.Text{Content: "让其他机器信任这台手机", StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).Text, FontSize: Tokens.FontRowTitle + 2, FontWeight: core.FontWeightSemibold}
			}},
			core.Text{Content: "复制下面的命令，到要连接的机器上运行一次", StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption, TextAlign: core.TextAlignCenter}
			}},
		},
	}

	command := GroupCard(cx, a, "", []core.Node{core.View{
		Style: core.Style{Gap: Tokens.Space3, Padding: core.All(core.Points(14))},
		Children: []core.Node{
			mono(func() string { return authorizedKeysPreview(a.localPubKey.Get()) }, "key-command-preview", 0),
			ActionButton(cx, a, "key-copy-btn", "复制授权命令", ActionPrimary, func() {
				copyText(AuthorizedKeysCommand(a.localPubKey.Get()), "已复制授权命令")
			}),
		},
	}})

	public := GroupCard(cx, a, "", []core.Node{
		settingsRow(cx, a, "key-show-public", func() string { return "查看公钥" }, func() string { return "ed25519" }, nil,
			func() { showPublic.Set(!showPublic.Get()) }),
		core.Show{When: showPublic.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{Gap: Tokens.Space2, Padding: core.Edges{Left: 14, Right: 14, Bottom: 14}},
				Children: []core.Node{
					mono(a.localPubKey.Get, "key-public-text", 0),
					ActionButton(cx, a, "key-copy-public-btn", "复制公钥", ActionSecondary, func() {
						copyText(a.localPubKey.Get(), "已复制公钥")
					}),
				},
			}
		}},
	})

	closeConfirm := func() { confirming.Set(false) }
	dialog := core.Presence{When: confirming.Get, Then: func(cx *core.Scope) core.Node {
		return SheetModal(cx, a, "key-regenerate-dialog", "重新生成密钥？", "key-regenerate-close", closeConfirm, []core.Node{
			core.Text{Content: "旧密钥会作废，所有机器都要重新授权这台手机，之前复制过的授权命令也不再有效。", StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption + 0.5}
			}},
			ActionButton(cx, a, "key-regenerate-confirm", "重新生成密钥", ActionDanger, func() {
				closeConfirm()
				if err := a.RegenerateLocalKey(); err != nil {
					a.notifyToast("没能生成新密钥：" + err.Error())
					return
				}
				a.notifyToast("已生成新密钥，记得到各台机器上重新授权")
			}),
			ActionButton(cx, a, "key-regenerate-cancel", "取消", ActionSecondary, closeConfirm),
		})
	}}

	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		Children: []core.Node{
			settingsSubpage(cx, a, "key", "本机密钥", func() { u.subPage.Set("settings") }, more,
				intro, command, public,
				settingsNote(cx, a, "重新生成密钥在右上角“⋯”里，所有机器都要重新授权。"),
			),
			dialog,
		},
	}
}

// authorizedKeysPreview is the authorization command as the key page shows it: the line that adds
// the key, the key cut in its middle. The button copies the whole command.
func authorizedKeysPreview(pubLine string) string {
	f := strings.Fields(strings.TrimSpace(pubLine))
	if len(f) >= 2 && len(f[1]) > 16 {
		f[1] = f[1][:9] + "…" + f[1][len(f[1])-4:]
	}
	return `echo "` + strings.Join(f, " ") + `" >> ~/.ssh/authorized_keys`
}
