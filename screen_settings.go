package main

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"
)

// settingsScreen is the settings page (the settings-redesign board's b-one-page): what is changed often
// is changed here, what is seldom touched (snippets, this phone's key, trusted hosts) is one row that
// opens its own page.
func (u *uiController) settingsScreen(cx *core.Scope) core.Node {
	a := u.app
	open := func(page string) func() { return func() { u.subPage.Set(page) } }

	appearance := settingsGroup(cx, a, "appearance", tr().SettingsAppearance(),
		settingsSegmented(cx, a, true,
			settingsOption{TestID: "theme-light", Label: tr().SettingsThemeLight(), Active: func() bool { return a.themeMode.Get() == ThemeLight }, Choose: func() { a.SetThemeMode(ThemeLight) }},
			settingsOption{TestID: "theme-dark", Label: tr().SettingsThemeDark(), Active: func() bool { return a.themeMode.Get() == ThemeDark }, Choose: func() { a.SetThemeMode(ThemeDark) }},
			settingsOption{TestID: "theme-system", Label: tr().SettingsThemeSystem(), Active: func() bool { return a.themeMode.Get() == ThemeSystem }, Choose: func() { a.SetThemeMode(ThemeSystem) }},
		),
		settingsRow(cx, a, "settings-open-theme", func() string { return tr().SettingsTheme() }, nil,
			settingsValue(cx, a, func() string {
				return fmt.Sprintf("%s · %s", a.themePreset.Get().Label(), a.vtColorScheme.Get().Label())
			}, true), open("settings-theme")),
		settingsRow(cx, a, "settings-open-fonts", func() string { return tr().SettingsFonts() }, nil,
			settingsValue(cx, a, func() string {
				return fmt.Sprintf("%s · %s", a.bodyFont.Get().ShortLabel(), a.monoFont.Get().ShortLabel())
			}, true), open("settings-fonts")),
		settingsRow(cx, a, "", func() string { return tr().SettingsLanguage() }, nil,
			settingsSegmented(cx, a, false,
				settingsOption{TestID: "settings-lang-system", Label: tr().LanguageSystem(), Active: func() bool { return a.language.Get() == langSystem }, Choose: func() { a.SetLanguage(langSystem) }},
				// Each language is named in itself, so it can be found whatever is on screen.
				settingsOption{TestID: "settings-lang-zh", Label: "中文", Active: func() bool { return a.language.Get() == langZh }, Choose: func() { a.SetLanguage(langZh) }},
				settingsOption{TestID: "settings-lang-en", Label: "English", Active: func() bool { return a.language.Get() == langEn }, Choose: func() { a.SetLanguage(langEn) }},
			), nil),
		settingsToggleRow(cx, a, "settings-vt-dark", tr().SettingsVTDark(), tr().SettingsVTDarkHint(),
			func() bool { return a.vtThemeMode.Get() == VTAlwaysDark },
			func(v bool) {
				if v {
					a.SetVTThemeMode(VTAlwaysDark)
				} else {
					a.SetVTThemeMode(VTFollowTheme)
				}
			}),
	)

	chatAndTerminal := settingsGroup(cx, a, "chat", tr().SettingsChatAndTerminal(),
		settingsRow(cx, a, "", func() string { return tr().SettingsTerminalFontSize() }, nil,
			settingsStepper(cx, a, "font-dec-btn", "font-inc-btn",
				func() string { return fmt.Sprintf("%.0f px", a.vtFontSize.Get()) },
				func() { a.SetVTFontSize(a.vtFontSize.Get() - 1) },
				func() { a.SetVTFontSize(a.vtFontSize.Get() + 1) },
				func() bool { return a.vtFontSize.Get() > vtFontMin },
				func() bool { return a.vtFontSize.Get() < vtFontMax }), nil),
		settingsRow(cx, a, "", func() string { return tr().SettingsSendWhenBusy() }, func() string { return tr().SettingsSendWhenBusyHint() },
			settingsSegmented(cx, a, false,
				settingsOption{TestID: "settings-send-mode-queue", Label: tr().SettingsSendQueue(), Active: func() bool { return a.DefaultSendMode() == chatQueue }, Choose: func() { a.SetDefaultSendMode(chatQueue) }},
				settingsOption{TestID: "settings-send-mode-steer", Label: tr().SettingsSendSteer(), Active: func() bool { return a.DefaultSendMode() == chatSteer }, Choose: func() { a.SetDefaultSendMode(chatSteer) }},
			), nil),
		settingsToggleRow(cx, a, "settings-observe-default", tr().SettingsObserveDefault(), tr().SettingsObserveDefaultHint(),
			a.observeDefault.Get, a.SetObserveDefault),
	)

	notifyRows := []core.Node{
		core.View{Children: []core.Node{
			settingsToggleRow(cx, a, "settings-notify", tr().SettingsNotify(), tr().SettingsNotifyHint(),
				a.notifyAlerts.Get, func(v bool) {
					a.SetNotifyAlerts(v)
					if v {
						a.RequestNotificationPermissionIfNeeded(true)
					}
				}),
			settingsNotifyPrompt(cx, a),
		}},
	}
	if keepAliveAvailable() {
		// Android can keep the app, and so its notifications, running in the background.
		notifyRows = append(notifyRows, settingsToggleRowLive(cx, a, "settings-keep-alive", tr().SettingsKeepAlive(), a.keepAliveHint,
			a.BackgroundKeepAlive, func(v bool) {
				a.SetBackgroundKeepAlive(v)
				if v {
					// The service's own notification needs the permission too.
					a.RequestNotificationPermissionIfNeeded(true)
				}
			}))
	}
	// Without the keep-alive, alerts in the background come from the system's background checks,
	// at most every 15 minutes and often later (background_alerts.go). With it on, they come at once.
	notifyRows = append(notifyRows, core.Show{
		When: func() bool { return !keepAliveAvailable() || !a.BackgroundKeepAlive() },
		Then: func(cx *core.Scope) core.Node {
			// Room above and below, as a row has, so the line does not sit on the card's edge.
			return core.View{Style: core.Style{Padding: core.Edges{Top: 10, Bottom: 12}}, Children: []core.Node{
				settingsNote(cx, a, tr().SettingsNotifyBackgroundNote()),
			}}
		},
	})
	notifications := settingsGroup(cx, a, "notifications", tr().SettingsNotifications(), notifyRows...)

	snippets := settingsGroup(cx, a, "snippets", tr().SettingsSnippets(),
		settingsRow(cx, a, "settings-open-snippets",
			func() string {
				if n := len(a.snippets.Get()); n > 0 {
					return tr().SettingsSnippetCount(n)
				}
				return tr().SettingsSnippetsAdd()
			},
			func() string { return snippetNames(a.snippets.Get()) },
			nil, open("settings-snippets")),
	)

	security := settingsGroup(cx, a, "security", tr().SettingsSecurity(),
		settingsRow(cx, a, "settings-open-key", func() string { return tr().SettingsKey() },
			func() string { return tr().SettingsKeyHint() }, nil, open("settings-key")),
		settingsRow(cx, a, "settings-open-hosts", func() string { return tr().SettingsTrustedHosts() },
			func() string { return trustedHostsSummary(a) }, nil, open("settings-hosts")),
		settingsRow(cx, a, "settings-clear-cache", func() string { return tr().SettingsClearCache() },
			func() string { return tr().SettingsClearCacheHint() }, nil, func() {
				a.ClearLocalCaches()
				a.notifyToastWithKind(tr().SettingsCacheCleared(), toastSuccess)
			}),
	)

	updates := settingsGroup(cx, a, "updates", tr().SettingsUpdates(),
		settingsToggleRow(cx, a, "settings-auto-update", tr().SettingsAutoUpdate(), tr().SettingsAutoUpdateHint(),
			func() bool { return a.AutoUpdate(cx) },
			func(v bool) { a.SetAutoUpdate(cx, v) }),
		settingsRow(cx, a, "settings-check-update-btn", func() string { return tr().SettingsCurrentVersion() }, nil,
			settingsValue(cx, a, func() string { return updateRowValue(cx, a) }, true),
			func() { a.CheckForAppUpdates(cx, false) }),
	)

	about := settingsGroup(cx, a, "about", tr().SettingsAbout(),
		settingsRow(cx, a, "settings-tokens-btn", func() string { return tr().SettingsDesignGallery() }, nil, nil, open("tokens")),
	)

	return core.View{
		TestID: "screen-settings",
		StyleFunc: func() core.Style {
			return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Background: a.paletteOf(cx).Bg}
		},
		Children: []core.Node{
			TopHeader(cx, a, func() string { return tr().SettingsTitle() },
				IconTap(cx, a, "settings-back-btn", tr().CommonBack(), iconBack, func() { u.subPage.Set("") }),
				nil,
			),
			core.Scroll{
				TestID:      "settings-scroll",
				EdgeEffects: core.EdgeEffects{Top: core.EdgeEffectSoft, Bottom: core.EdgeEffectSoft},
				Style:       core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
				Children: []core.Node{core.View{
					Style: core.Style{Width: core.Pct(100), AlignItems: core.AlignCenter, PaddingEnv: core.EnvEdges{Bottom: core.EnvSafeArea}},
					Children: []core.Node{core.View{
						Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(640), Padding: core.All(Tokens.PagePadX), Gap: Tokens.SectionGap},
						Children: []core.Node{
							appearance, chatAndTerminal, notifications, snippets, security, updates, about,
							core.Text{
								Content: tr().SettingsFooter(strings.TrimPrefix(appBuildVersion, "v")),
								StyleFunc: func() core.Style {
									return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption, TextAlign: core.TextAlignCenter}
								},
							},
						},
					}},
				}},
			},
		},
	}
}

// settingsNotifyPrompt asks for the system's notification permission, in the notifications card,
// while alerts are on and the system has not granted it.
func settingsNotifyPrompt(cx *core.Scope, a *App) core.Node {
	return core.Show{
		When: func() bool {
			if !a.notifyAlerts.Get() {
				return false
			}
			p := a.notifPerm.Get()
			return p == core.NotificationsNotAsked || p == core.NotificationsDenied
		},
		Then: func(cx *core.Scope) core.Node {
			denied := func() bool { return a.notifPerm.Get() == core.NotificationsDenied }
			return core.View{
				Style: core.Style{Padding: core.Edges{Left: 14, Right: 14, Bottom: 12}},
				Children: []core.Node{core.View{
					TestID: "settings-notify-perm-btn",
					Role:   core.RoleButton,
					OnPress: func(core.PressEvent) {
						playSelectionHaptic(cx)
						a.RequestNotificationPermissionIfNeeded(true)
					},
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						bg := pal.AccentSoft
						if denied() {
							bg = pal.WarnSoft
						}
						return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space2, Background: bg, CornerRadius: Tokens.RadiusCtrl, Padding: core.Symmetric(Tokens.Space2, Tokens.Space3)}
					},
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string {
								if denied() {
									return tr().SettingsNotifyDenied()
								}
								return tr().SettingsNotifyNotAsked()
							},
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								fg := pal.Text
								if denied() {
									fg = pal.Warn
								}
								return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), Color: fg, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightMedium}
							},
						},
						core.Icon{SVG: iconChevronR, StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							fg := pal.TextMuted
							if denied() {
								fg = pal.Warn
							}
							return core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: fg, FlexShrink: core.NoShrink}
						}},
					},
				}},
			}
		},
	}
}

// updateRowValue is the version row's value: the version and its action, or where an update is.
func updateRowValue(cx *core.Scope, a *App) string {
	phase, frac := a.updateProgress(cx)
	switch phase {
	case updater.PhaseDownloading:
		if frac > 0 {
			return tr().SettingsUpdateDownloadingPercent(fmt.Sprintf("%.0f", frac*100))
		}
		return tr().SettingsUpdateDownloading()
	case updater.PhaseInstalling:
		return tr().SettingsUpdateInstalling()
	}
	if st := updater.Status(cx); st.Available.Version != "" {
		return tr().SettingsUpdateAvailable(strings.TrimPrefix(st.Available.Version, "v"))
	}
	return tr().SettingsUpdateCheck(strings.TrimPrefix(appBuildVersion, "v"))
}

// snippetNames is the first snippets' names, for the snippets row.
func snippetNames(sn []Snippet) string {
	if len(sn) == 0 {
		return tr().SettingsSnippetsRowHint()
	}
	var names []string
	for i, s := range sn {
		if i == 3 {
			names = append(names, "…")
			break
		}
		names = append(names, s.Label)
	}
	return strings.Join(names, tr().SettingsListSeparator())
}

// trustedHostsSummary is how many hosts this phone trusts, and their names.
func trustedHostsSummary(a *App) string {
	recs := a.tofuRecords.Get()
	if len(recs) == 0 {
		return tr().SettingsNoTrustedHosts()
	}
	var names []string
	for i, r := range recs {
		if i == 3 {
			names = append(names, "…")
			break
		}
		names = append(names, a.hostLabel(r.HostID))
	}
	return tr().SettingsTrustedHostsSummary(len(recs), strings.Join(names, tr().SettingsListSeparator()))
}

// tokensGalleryScreen renders the runtime Quiet Studio Design Tokens & Live Component Slice Gallery.
func (u *uiController) tokensGalleryScreen(cx *core.Scope) core.Node {
	a := u.app
	catalog := TokenCatalog()

	dotSample := func(label string, colorFn func(Palette) core.Color) core.Node {
		return core.View{
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(6)},
			Children: []core.Node{
				core.View{
					StyleFunc: func() core.Style {
						return core.Style{
							Width:        core.Pt(8),
							Height:       core.Pt(8),
							CornerRadius: 4,
							Background:   colorFn(a.paletteOf(cx)),
						}
					},
				},
				core.Text{
					Content: label,
					StyleFunc: func() core.Style {
						return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontMonoMeta}
					},
				},
			},
		}
	}

	previewSlice := core.View{
		TestID: "tokens-gallery-preview",
		Style:  core.Style{Gap: Tokens.Space2},
		Children: []core.Node{
			SectionHeader(cx, a, func() string { return tr().SettingsGalleryLiveSlice() }, nil),
			GroupCard(cx, a, "", []core.Node{
				core.View{
					Style: core.Style{
						Direction: core.Row,
						Gap:       Tokens.Space2,
						Padding:   core.Symmetric(core.Points(12), core.Points(14)),
					},
					Children: []core.Node{
						ActionButton(cx, a, "gallery-btn-primary", tr().SettingsGalleryPrimary(), ActionPrimary, nil),
						ActionButton(cx, a, "gallery-btn-secondary", tr().SettingsGallerySecondary(), ActionSecondary, nil),
						ActionButton(cx, a, "gallery-btn-danger", tr().SettingsGalleryDanger(), ActionDanger, nil),
					},
				},
				InsetDivider(cx, a, 14),
				core.View{
					Style: core.Style{
						Direction: core.Row,
						Gap:       Tokens.Space4,
						Padding:   core.Symmetric(core.Points(12), core.Points(14)),
					},
					Children: []core.Node{
						dotSample(tr().SettingsGalleryRunning(), func(p Palette) core.Color { return p.Running }),
						dotSample(tr().SettingsGalleryNeedsYou(), func(p Palette) core.Color { return p.Warn }),
						dotSample(tr().SettingsGalleryError(), func(p Palette) core.Color { return p.Danger }),
						dotSample(tr().SettingsGalleryIdle(), func(p Palette) core.Color { return p.Fill }),
					},
				},
				InsetDivider(cx, a, 14),
				SheetListRow(cx, a, "gallery-sample-row", tr().SettingsGallerySampleRow(), "48px", iconTerminal, false, true, nil),
			}),
		},
	}

	tokenRows := make([]core.Node, 0, len(catalog)*2)
	for i, entry := range catalog {
		if i > 0 {
			tokenRows = append(tokenRows, InsetDivider(cx, a, 14))
		}
		e := entry
		tokenRows = append(tokenRows, core.View{
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        Tokens.Space3,
				Padding:    core.Symmetric(core.Points(11), core.Points(14)),
			},
			Children: func() []core.Node {
				var kids []core.Node
				if e.Swatch != nil {
					kids = append(kids, core.View{
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							vtPal := a.vtPaletteOf(cx)
							return core.Style{
								FlexShrink:   core.NoShrink,
								Width:        core.Pt(24),
								Height:       core.Pt(24),
								CornerRadius: 12,
								Background:   e.Swatch(pal, vtPal),
								BorderWidth:  1,
								BorderColor:  pal.Border,
							}
						},
					})
				}
				kids = append(kids, core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: core.Points(2)},
					Children: []core.Node{
						core.View{
							Style: core.Style{Direction: core.Row, JustifyContent: core.JustifySpaceBetween, Gap: Tokens.Space2},
							Children: []core.Node{
								core.Text{
									Content: e.Name,
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										return core.Style{Color: pal.Text, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightSemibold, FontFamily: core.FontMonospace}
									},
								},
								core.Text{
									Content: e.Group,
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										return core.Style{Color: pal.TextMuted, FontSize: Tokens.FontMonoMeta}
									},
								},
							},
						},
						core.Text{
							Content: fmt.Sprintf("Light: %s  ·  Dark: %s", e.Light, e.Dark),
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{Color: pal.TextSecondary, FontSize: Tokens.FontMonoMeta, FontFamily: core.FontMonospace}
							},
						},
						core.Text{
							Content: e.Use,
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{Color: pal.TextMuted, FontSize: Tokens.FontCaption}
							},
						},
					},
				})
				return kids
			}(),
		})
	}

	return core.View{
		TestID: "screen-tokens",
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
			TopHeader(cx, a, func() string { return tr().SettingsTokensTitle() },
				IconTap(cx, a, "tokens-back-btn", tr().CommonBack(), iconBack, func() {
					u.subPage.Set("settings")
				}),
				nil,
			),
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
									MaxWidth: core.Pt(640),
									Padding:  core.All(Tokens.PagePadX),
									Gap:      Tokens.SectionGap,
								},
								Children: []core.Node{
									previewSlice,
									core.View{
										Style: core.Style{Gap: Tokens.Space2},
										Children: []core.Node{
											SectionHeader(cx, a, func() string { return tr().SettingsTokensAll(len(catalog)) }, nil),
											GroupCard(cx, a, "", tokenRows),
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
