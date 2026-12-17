package main

import (
	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
)

// onboardingScreen renders the Quiet Studio 0-instance cold-start guide: SSH setup,
// grouped steps, and compact authorized_keys command box (centered max 520px).
func (u *uiController) onboardingScreen(cx *core.Scope) core.Node {
	a := u.app
	showTroubleshoot := core.NewSignal(cx, false)

	stepRow := func(num, title, desc string) core.Node {
		return core.View{
			Style: core.Style{
				Direction: core.Row,
				Gap:       Tokens.Space3,
				Padding:   core.Symmetric(core.Points(12), core.Points(14)),
			},
			Children: []core.Node{
				core.View{
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{
							FlexShrink:     core.NoShrink,
							Width:          core.Pt(24),
							Height:         core.Pt(24),
							CornerRadius:   12,
							Background:     pal.SurfaceRaised,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifyCenter,
						}
					},
					Children: []core.Node{
						core.Text{
							Content: num,
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{
									Color:      pal.Text,
									FontSize:   Tokens.FontMonoMeta,
									FontWeight: core.FontWeightSemibold,
									FontFamily: core.FontMonospace,
								}
							},
						},
					},
				},
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: core.Points(2)},
					Children: []core.Node{
						core.Text{
							Content: title,
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{
									Color:      pal.Text,
									FontSize:   Tokens.FontRowTitle,
									FontWeight: core.FontWeightMedium,
								}
							},
						},
						core.Text{
							Content: desc,
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{
									Color:    pal.TextSecondary,
									FontSize: Tokens.FontCaption,
								}
							},
						},
					},
				},
			},
		}
	}

	return core.View{
		TestID: "screen-onboarding",
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				MinHeight:  core.Pt(0),
				Background: pal.Bg,
			}
		},
		Children: []core.Node{
			TopHeader(cx, a, func() string { return "herdr" }, nil, []core.Node{
				IconTap(cx, a, "onboarding-settings-btn", tr().HomeSettings(), iconSettings, func() {
					u.subPage.Set("settings")
				}),
			}),
			core.Scroll{
				EdgeEffects: core.EdgeEffects{Top: core.EdgeEffectSoft, Bottom: core.EdgeEffectSoft},
				Style:       core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Width:      core.Pct(100),
							AlignItems: core.AlignCenter,
							PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea},
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									Width:    core.Pct(100),
									MaxWidth: core.Pt(520),
									Padding:  core.All(Tokens.PagePadX),
									Gap:      Tokens.SectionGap,
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{Gap: Tokens.Space2},
										Children: []core.Node{
											core.Text{
												Content: tr().HomeOnbTitle(),
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													return core.Style{
														Color:      pal.Text,
														FontSize:   Tokens.FontNav,
														FontWeight: core.FontWeightBold,
													}
												},
											},
											core.Text{
												Content: tr().HomeOnbBody(),
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													return core.Style{
														Color:    pal.TextSecondary,
														FontSize: Tokens.FontBody,
													}
												},
											},
										},
									},
									core.View{
										Style: core.Style{Gap: Tokens.Space2},
										Children: []core.Node{
											ActionButton(cx, a, "onboarding-manual-btn", tr().HomeOnbAddSSH(), ActionPrimary, func() {
												u.editingHost.Set(hc.Host{UseLocalKey: true})
												u.showAddInstance.Set(true)
											}),
										},
									},
									core.View{
										Style: core.Style{Gap: Tokens.Space2},
										Children: []core.Node{
											SectionHeader(cx, a, func() string { return tr().HomeOnbStepsTitle() }, nil),
											GroupCard(cx, a, "", []core.Node{
												stepRow("1", tr().HomeOnbStep1Title(), tr().HomeOnbStep1Body()),
												InsetDivider(cx, a, 50),
												stepRow("2", tr().HomeOnbStep2Title(), tr().HomeOnbStep2Body()),
												InsetDivider(cx, a, 50),
												stepRow("3", tr().HomeOnbStep3Title(), tr().HomeOnbStep3Body()),
											}),
										},
									},
									GroupCard(cx, a, "", []core.Node{
										core.View{
											Style: core.Style{Padding: core.All(core.Points(14)), Gap: Tokens.Space2},
											Children: []core.Node{
												core.Text{
													Content: tr().HomeOnbKeyCmdTitle(),
													StyleFunc: func() core.Style {
														pal := a.paletteOf(cx)
														return core.Style{
															Color:      pal.Text,
															FontSize:   Tokens.FontCaption,
															FontWeight: core.FontWeightMedium,
														}
													},
												},
												core.View{
													StyleFunc: func() core.Style {
														return core.Style{
															Background:   a.paletteOf(cx).Bg,
															CornerRadius: Tokens.RadiusCtrl,
															Padding:      core.Symmetric(Tokens.Space2, Tokens.Space3),
														}
													},
													Children: []core.Node{
														core.Text{
															ContentFunc: func() string {
																return hc.AuthorizedKeysCommand(a.localPubKey.Get())
															},
															StyleFunc: func() core.Style {
																pal := a.paletteOf(cx)
																return core.Style{
																	Color:      pal.TextSecondary,
																	FontSize:   Tokens.FontMonoMeta,
																	FontFamily: core.FontMonospace,
																}
															},
														},
													},
												},
												ActionButton(cx, a, "onboarding-copy-key-btn", tr().HomeOnbCopyKeyCmd(), ActionSecondary, func() {
													cmd := hc.AuthorizedKeysCommand(a.localPubKey.Get())
													if cx != nil {
														cx.SetClipboard(cmd)
													}
													a.notifyToastWithKind(tr().HomeOnbCopiedToast(), toastSuccess)
												}),
											},
										},
									}),
									core.View{
										TestID: "onboarding-troubleshoot-btn",
										Role:   core.RoleButton,
										OnPress: func(core.PressEvent) {
											playSelectionHaptic(cx)
											showTroubleshoot.Set(!showTroubleshoot.Get())
										},
										Style: core.Style{
											Direction:  core.Row,
											AlignItems: core.AlignCenter,
											AlignSelf:  core.AlignStart,
											Gap:        core.Points(4),
											Padding:    core.Symmetric(core.Points(4), Tokens.Space1),
										},
										Children: []core.Node{
											core.Text{
												ContentFunc: func() string {
													if showTroubleshoot.Get() {
														return tr().HomeOnbHideTroubleshoot()
													}
													return tr().HomeOnbShowTroubleshoot()
												},
												StyleFunc: func() core.Style {
													return core.Style{
														Color:      a.paletteOf(cx).TextMuted,
														FontSize:   Tokens.FontCaption,
														FontWeight: core.FontWeightMedium,
													}
												},
											},
											core.Show{
												When: showTroubleshoot.Get,
												Then: func(cx *core.Scope) core.Node {
													return core.Icon{
														SVG: iconChevronU,
														StyleFunc: func() core.Style {
															return core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: a.paletteOf(cx).TextMuted}
														},
													}
												},
												Else: func(cx *core.Scope) core.Node {
													return core.Icon{
														SVG: iconChevronD,
														StyleFunc: func() core.Style {
															return core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: a.paletteOf(cx).TextMuted}
														},
													}
												},
											},
										},
									},
									core.Show{
										When: showTroubleshoot.Get,
										Then: func(cx *core.Scope) core.Node {
											return EmptyStateCard(cx, a,
												tr().HomeOnbChecklistTitle(),
												tr().HomeOnbChecklistBody(),
												"", "", nil,
											)
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
}
