package main

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// The settings pages' controls (the settings-redesign board): every row the same height and
// padding, one switch, one segmented control, one stepper. Red belongs only to consequential
// actions inside sheets, never to a list.

// settingsGroup is a titled card of rows, a hairline between each.
// settingsGroup is a titled card of rows. id names it in TestIDs, which stay the same in every
// language; title is what the screen shows.
func settingsGroup(cx *core.Scope, a *App, id, title string, rows ...core.Node) core.Node {
	var children []core.Node
	for i, r := range rows {
		if i > 0 {
			children = append(children, InsetDivider(cx, a, 14))
		}
		children = append(children, r)
	}
	return core.View{
		Style: core.Style{Gap: Tokens.Space2},
		Children: []core.Node{
			core.View{TestID: "settings-section-" + id, Children: []core.Node{SectionHeader(cx, a, func() string { return title }, nil)}},
			GroupCard(cx, a, "settings-card-"+id, children),
		},
	}
}

// settingsRow is a row with a title, an optional subtitle and something on its right. With
// onPress it presses as a whole, and with no right side it shows a chevron.
func settingsRow(cx *core.Scope, a *App, testID string, title func() string, subtitle func() string, right core.Node, onPress func()) core.Node {
	return settingsRowOf(cx, a, testID, title, subtitle, false, right, onPress)
}

// settingsCodeRow is a settingsRow whose subtitle is code, a command or what a snippet sends: one
// line in the app's monospace font.
func settingsCodeRow(cx *core.Scope, a *App, testID string, title func() string, code func() string, onPress func()) core.Node {
	return settingsRowOf(cx, a, testID, title, code, true, nil, onPress)
}

func settingsRowOf(cx *core.Scope, a *App, testID string, title func() string, subtitle func() string, code bool, right core.Node, onPress func()) core.Node {
	text := []core.Node{
		core.Text{
			ContentFunc: title,
			StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).Text, FontSize: Tokens.FontRowTitle, FontWeight: core.FontWeightMedium}
			},
		},
	}
	if subtitle != nil {
		text = append(text, core.Show{When: func() bool { return subtitle() != "" }, Then: func(cx *core.Scope) core.Node {
			t := core.Text{
				ContentFunc: subtitle,
				StyleFunc: func() core.Style {
					st := core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption}
					if code {
						st.FontFamily, st.FontSize = a.MonoFontFamily(), Tokens.FontMonoMeta
					}
					return st
				},
			}
			if code {
				t.MaxLines = 1
			}
			return t
		}})
	}
	children := []core.Node{core.View{
		Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: core.Points(2)},
		Children: text,
	}}
	if right != nil {
		children = append(children, right)
	}
	if onPress != nil && right == nil {
		children = append(children, core.Icon{SVG: iconChevronR, StyleFunc: func() core.Style {
			return core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: a.paletteOf(cx).TextMuted, FlexShrink: core.NoShrink}
		}})
	}
	row := core.View{
		TestID: testID,
		Style: core.Style{
			Direction:  core.Row,
			AlignItems: core.AlignCenter,
			Gap:        Tokens.Space3,
			MinHeight:  core.Pt(52),
			Padding:    core.Symmetric(core.Points(10), core.Points(14)),
		},
		Children: children,
	}
	if onPress != nil {
		row.Role = core.RoleButton
		row.LabelFunc = title
		row.OnPress = func(core.PressEvent) {
			playSelectionHaptic(cx)
			onPress()
		}
	}
	return row
}

// settingsValue is a row's quiet value on its right, followed by a chevron when it opens something.
func settingsValue(cx *core.Scope, a *App, value func() string, chevron bool) core.Node {
	children := []core.Node{core.Text{
		ContentFunc: value,
		MaxLines:    1,
		StyleFunc: func() core.Style {
			return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption, FlexShrink: core.Shrink(1)}
		},
	}}
	if chevron {
		children = append(children, core.Icon{SVG: iconChevronR, StyleFunc: func() core.Style {
			return core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: a.paletteOf(cx).TextMuted, FlexShrink: core.NoShrink}
		}})
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: children}
}

// settingsToggleRow is a row whose right side is the switch.
func settingsToggleRow(cx *core.Scope, a *App, testID, title, subtitle string, checked func() bool, onChange func(bool)) core.Node {
	var sub func() string
	if subtitle != "" {
		sub = func() string { return subtitle }
	}
	return settingsRow(cx, a, "", func() string { return title }, sub,
		ui.Switch{TestID: testID, Checked: checked, OnChange: onChange, Label: title}, nil)
}

// settingsToggleRowLive is a settingsToggleRow whose subtitle can change while it is on screen.
func settingsToggleRowLive(cx *core.Scope, a *App, testID, title string, subtitle func() string, checked func() bool, onChange func(bool)) core.Node {
	return settingsRow(cx, a, "", func() string { return title }, subtitle,
		ui.Switch{TestID: testID, Checked: checked, OnChange: onChange, Label: title}, nil)
}

// settingsOption is one choice of a segmented control.
type settingsOption struct {
	TestID string
	Label  string
	Active func() bool
	Choose func()
}

// settingsSegmented is the one segmented control: a raised track, the chosen option on a surface.
// full stretches it across its row and gives every option the same width.
func settingsSegmented(cx *core.Scope, a *App, full bool, options ...settingsOption) core.Node {
	var segs []core.Node
	for _, o := range options {
		segs = append(segs, core.View{
			TestID:   o.TestID,
			Role:     core.RoleButton,
			Label:    o.Label,
			Selected: o.Active,
			OnPress:  func(core.PressEvent) { playSelectionHaptic(cx); o.Choose() },
			StyleFunc: func() core.Style {
				pal := a.paletteOf(cx)
				st := core.Style{
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifyCenter,
					Padding:        core.Symmetric(core.Points(6), core.Points(12)),
					CornerRadius:   Tokens.RadiusCtrl - 2,
					Transition:     motionSelect,
				}
				if full {
					st.FlexGrow, st.FlexBasis = 1, core.Pt(0)
				}
				if o.Active() {
					st.Background = pal.Surface
					st.Shadows = []core.BoxShadow{{Offset: core.Point{Y: 1}, Blur: 2, Color: core.RGBA(0x000000, 0.08)}}
				}
				return st
			},
			Children: []core.Node{core.Text{
				Content: o.Label,
				StyleFunc: func() core.Style {
					pal := a.paletteOf(cx)
					st := core.Style{FontSize: Tokens.FontCaption + 0.5, FontWeight: core.FontWeightMedium, Color: pal.TextSecondary}
					if o.Active() {
						st.Color = pal.Text
					}
					return st
				},
			}},
		})
	}
	var testID string
	if len(options) > 0 && options[0].TestID != "" {
		testID = options[0].TestID + "-group"
	}
	return core.View{
		TestID: testID,
		StyleFunc: func() core.Style {
			st := core.Style{
				Direction:    core.Row,
				Gap:          core.Points(2),
				Padding:      core.All(core.Points(3)),
				CornerRadius: Tokens.RadiusCtrl,
				Background:   a.paletteOf(cx).SurfaceRaised,
				FlexShrink:   core.NoShrink,
			}
			if full {
				// The same space above and below as in a row, so the control sits in the middle of its band.
				st.Margin = core.Edges{Top: 12, Left: 14, Right: 14, Bottom: 12}
			}
			return st
		},
		Children: segs,
	}
}

// settingsStepper is − value + in one bordered control. canDec and canInc say whether a step
// is still possible; at a limit its button dims and stops taking presses.
func settingsStepper(cx *core.Scope, a *App, decID, incID string, value func() string, dec, inc func(), canDec, canInc func() bool) core.Node {
	button := func(testID, label string, icon *core.SVG, can func() bool, do func()) core.Node {
		return core.View{
			TestID:   testID,
			Role:     core.RoleButton,
			Label:    label,
			Disabled: func() bool { return !can() },
			OnPress:  func(core.PressEvent) { playSelectionHaptic(cx); do() },
			Style:    core.Style{Width: core.Pt(36), Height: core.Pt(32), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
			Children: []core.Node{core.Icon{SVG: icon, StyleFunc: func() core.Style {
				pal := a.paletteOf(cx)
				c := pal.Text
				if !can() {
					c = pal.TextMuted
				}
				return core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: c}
			}}},
		}
	}
	return core.View{
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, BorderWidth: 1, BorderColor: pal.Border, CornerRadius: Tokens.RadiusCtrl, Background: pal.Surface, FlexShrink: core.NoShrink}
		},
		Children: []core.Node{
			button(decID, tr().SettingsDecrease(), iconMinus, canDec, dec),
			core.View{
				StyleFunc: func() core.Style {
					pal := a.paletteOf(cx)
					return core.Style{MinWidth: core.Pt(52), Height: core.Pt(32), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Borders: core.Edges{Left: 1, Right: 1}, BorderColor: pal.Border}
				},
				Children: []core.Node{core.Text{ContentFunc: value, StyleFunc: func() core.Style {
					return core.Style{FontSize: Tokens.FontCaption + 0.5, FontWeight: core.FontWeightMedium, Color: a.paletteOf(cx).Text, FontFeatures: map[string]int{"tnum": 1}}
				}}},
			},
			button(incID, tr().SettingsIncrease(), iconPlus, canInc, inc),
		},
	}
}

// settingsSubpage is a settings page under the settings home: its header with a back button and
// an optional action, then its content scrolling under it.
func settingsSubpage(cx *core.Scope, a *App, id, title string, onBack func(), action core.Node, body ...core.Node) core.Node {
	var right []core.Node
	if action != nil {
		right = []core.Node{action}
	}
	return core.View{
		TestID: "screen-settings-" + id,
		StyleFunc: func() core.Style {
			return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Background: a.paletteOf(cx).Bg}
		},
		Children: []core.Node{
			TopHeader(cx, a, func() string { return title }, IconTap(cx, a, "settings-"+id+"-back-btn", tr().CommonBack(), iconBack, onBack), right),
			core.Scroll{
				EdgeEffects: core.EdgeEffects{Top: core.EdgeEffectSoft, Bottom: core.EdgeEffectSoft},
				Style:       core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
				Children: []core.Node{core.View{
					Style: core.Style{Width: core.Pct(100), AlignItems: core.AlignCenter, PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea}},
					Children: []core.Node{core.View{
						Style:    core.Style{Width: core.Pct(100), MaxWidth: core.Pt(640), Padding: core.All(Tokens.PagePadX), Gap: Tokens.SectionGap},
						Children: body,
					}},
				}},
			},
		},
	}
}

// settingsNote is a quiet line under a group.
func settingsNote(cx *core.Scope, a *App, text string) core.Node {
	return core.Text{
		Content: text,
		StyleFunc: func() core.Style {
			return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption, Padding: core.Edges{Left: 14, Right: 14}}
		},
	}
}

// settingsField is a labelled box to type in, as the board's sheets draw it: its label small
// above what is typed, the whole box touch-tall. code types in the app's monospace font.
func settingsField(cx *core.Scope, a *App, testID, label, placeholder string, code bool, value func() string, onChange func(string)) core.Node {
	return core.View{
		TestID: strings.TrimSuffix(testID, "-input") + "-field",
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				Gap: core.Points(2), Padding: core.Edges{Top: 8, Bottom: 6, Left: 12, Right: 12},
				MinHeight: core.Pt(Tokens.SizeTouch + 12), Background: pal.Bg,
				BorderWidth: 1, BorderColor: pal.Border, CornerRadius: Tokens.RadiusCtrl,
			}
		},
		Children: []core.Node{
			core.Text{Content: label, StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption - 0.5}
			}},
			ui.Input{
				TestID:      testID,
				Label:       label,
				Placeholder: placeholder,
				Value:       value,
				OnChange:    onChange,
				StyleFunc: func() core.Style {
					pal := a.paletteOf(cx)
					st := core.Style{Width: core.Pct(100), MinHeight: core.Pt(24), Padding: core.All(core.Zero), Background: core.Transparent,
						BorderWidth: core.Zero, Color: pal.Text, FontSize: Tokens.FontRowTitle - 1}
					if code {
						st.FontFamily, st.FontSize = a.MonoFontFamily(), Tokens.FontRowTitle-2
					}
					return st
				},
			},
		},
	}
}

// settingsDangerLink is a consequential action inside a sheet: quiet red text, centered.
func settingsDangerLink(cx *core.Scope, a *App, testID, text string, onPress func()) core.Node {
	return core.View{
		TestID: testID,
		Role:   core.RoleButton,
		Label:  text,
		OnPress: func(core.PressEvent) {
			playSelectionHaptic(cx)
			onPress()
		},
		Style: core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, MinHeight: core.Pt(Tokens.SizeTouch)},
		Children: []core.Node{core.Text{Content: text, StyleFunc: func() core.Style {
			return core.Style{Color: a.paletteOf(cx).Danger, FontSize: Tokens.FontRowTitle - 1, FontWeight: core.FontWeightMedium}
		}}},
	}
}
