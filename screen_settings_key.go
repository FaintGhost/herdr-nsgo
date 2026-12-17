package main

import (
	"strings"

	"github.com/herdr/herdr-nsgo/hc"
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
		a.notifyToastWithKind(done, toastSuccess)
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
		Label:        tr().SettingsMore(),
		Open:         menuOpen.Get,
		OnOpenChange: func(open bool, _ base.Reason) { menuOpen.Set(open) },
		Trigger:      ui.Button{Variant: ui.ButtonGhost, Icon: func() *core.SVG { return iconMore }, Label: tr().SettingsMore(), Side: Tokens.SizeTouch},
		Align:        core.AlignEnd,
		Children: []core.Node{
			ui.MenuItem{TestID: "key-regenerate", Text: tr().SettingsKeyRegenerate(), OnSelect: func() { confirming.Set(true) }},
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
			core.Text{Content: tr().SettingsKeyTrustTitle(), StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).Text, FontSize: Tokens.FontRowTitle + 2, FontWeight: core.FontWeightSemibold}
			}},
			core.Text{Content: tr().SettingsKeyTrustHint(), StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption, TextAlign: core.TextAlignCenter}
			}},
		},
	}

	command := GroupCard(cx, a, "", []core.Node{core.View{
		Style: core.Style{Gap: Tokens.Space3, Padding: core.All(core.Points(14))},
		Children: []core.Node{
			mono(func() string { return authorizedKeysPreview(a.localPubKey.Get()) }, "key-command-preview", 0),
			ActionButton(cx, a, "key-copy-btn", tr().SettingsKeyCopyCommand(), ActionPrimary, func() {
				copyText(hc.AuthorizedKeysCommand(a.localPubKey.Get()), tr().SettingsKeyCommandCopied())
			}),
		},
	}})

	public := GroupCard(cx, a, "", []core.Node{
		settingsRow(cx, a, "key-show-public", func() string { return tr().SettingsKeyShowPublic() }, func() string { return "ed25519" }, nil,
			func() { showPublic.Set(!showPublic.Get()) }),
		core.Show{When: showPublic.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{
				Style: core.Style{Gap: Tokens.Space2, Padding: core.Edges{Left: 14, Right: 14, Bottom: 14}},
				Children: []core.Node{
					mono(a.localPubKey.Get, "key-public-text", 0),
					ActionButton(cx, a, "key-copy-public-btn", tr().SettingsKeyCopyPublic(), ActionSecondary, func() {
						copyText(a.localPubKey.Get(), tr().SettingsKeyPublicCopied())
					}),
				},
			}
		}},
	})

	closeConfirm := func() { confirming.Set(false) }
	dialog := core.Presence{When: confirming.Get, Then: func(cx *core.Scope) core.Node {
		return SheetModal(cx, a, "key-regenerate-dialog", tr().SettingsKeyRegenerateConfirm(), "key-regenerate-close", closeConfirm, []core.Node{
			core.Text{Content: tr().SettingsKeyRegenerateWarning(), StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption + 0.5}
			}},
			ActionButton(cx, a, "key-regenerate-confirm", tr().SettingsKeyRegenerate(), ActionDanger, func() {
				closeConfirm()
				if err := a.RegenerateLocalKey(); err != nil {
					a.notifyToastWithKind(tr().SettingsKeyRegenerateFailed(err.Error()), toastError)
					return
				}
				a.notifyToastWithKind(tr().SettingsKeyRegenerated(), toastSuccess)
			}),
			ActionButton(cx, a, "key-regenerate-cancel", tr().CommonCancel(), ActionSecondary, closeConfirm),
		})
	}}

	return core.View{
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		Children: []core.Node{
			settingsSubpage(cx, a, "key", tr().SettingsKey(), func() { u.subPage.Set("settings") }, more,
				intro,
				core.Show{When: func() bool { return a.localKeyTrouble.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "key-trouble",
						ContentFunc: func() string { return localKeyNotice(a.localKeyTrouble.Get()) },
						StyleFunc: func() core.Style {
							return core.Style{Color: a.paletteOf(cx).Danger, FontSize: Tokens.FontCaption, Padding: core.Edges{Left: 14, Right: 14}}
						},
					}
				}},
				command, public,
				settingsNote(cx, a, tr().SettingsKeyRegenerateNote()),
				core.Show{When: func() bool { return secretsAreWeak(a.secrets) }, Then: func(cx *core.Scope) core.Node {
					return core.View{TestID: "key-weak-store", Children: []core.Node{settingsNote(cx, a, tr().SettingsSecretsWeak())}}
				}},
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
