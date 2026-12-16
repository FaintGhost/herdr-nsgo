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

	appearance := settingsGroup(cx, a, "外观",
		settingsSegmented(cx, a, true,
			settingsOption{TestID: "theme-light", Label: "亮色", Active: func() bool { return a.themeMode.Get() == ThemeLight }, Choose: func() { a.SetThemeMode(ThemeLight) }},
			settingsOption{TestID: "theme-dark", Label: "暗色", Active: func() bool { return a.themeMode.Get() == ThemeDark }, Choose: func() { a.SetThemeMode(ThemeDark) }},
			settingsOption{TestID: "theme-system", Label: "跟随系统", Active: func() bool { return a.themeMode.Get() == ThemeSystem }, Choose: func() { a.SetThemeMode(ThemeSystem) }},
		),
		settingsRow(cx, a, "settings-open-theme", func() string { return "主题" }, nil,
			settingsValue(cx, a, func() string {
				return fmt.Sprintf("%s · %s", a.themePreset.Get().Label(), a.vtColorScheme.Get().Label())
			}, true), open("settings-theme")),
		settingsRow(cx, a, "settings-open-fonts", func() string { return "字体与字号" }, nil,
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
		settingsToggleRow(cx, a, "settings-vt-dark", "终端始终用深色", "亮色主题下，终端画布也保持深色",
			func() bool { return a.vtThemeMode.Get() == VTAlwaysDark },
			func(v bool) {
				if v {
					a.SetVTThemeMode(VTAlwaysDark)
				} else {
					a.SetVTThemeMode(VTFollowTheme)
				}
			}),
	)

	chatAndTerminal := settingsGroup(cx, a, "聊天与终端",
		settingsRow(cx, a, "", func() string { return "终端字号" }, nil,
			settingsStepper(cx, a, "font-dec-btn", "font-inc-btn",
				func() string { return fmt.Sprintf("%.0f px", a.vtFontSize.Get()) },
				func() { a.SetVTFontSize(a.vtFontSize.Get() - 1) },
				func() { a.SetVTFontSize(a.vtFontSize.Get() + 1) },
				func() bool { return a.vtFontSize.Get() > vtFontMin },
				func() bool { return a.vtFontSize.Get() < vtFontMax }), nil),
		settingsRow(cx, a, "", func() string { return "Agent 忙时发消息" }, func() string { return "排队等这一轮做完，插队马上送到" },
			settingsSegmented(cx, a, false,
				settingsOption{TestID: "settings-send-mode-queue", Label: "排队", Active: func() bool { return a.DefaultSendMode() == chatQueue }, Choose: func() { a.SetDefaultSendMode(chatQueue) }},
				settingsOption{TestID: "settings-send-mode-steer", Label: "插队", Active: func() bool { return a.DefaultSendMode() == chatSteer }, Choose: func() { a.SetDefaultSendMode(chatSteer) }},
			), nil),
		settingsToggleRow(cx, a, "settings-observe-default", "打开终端时不改远端窗口大小", "只看不改，桌面上的终端排版不会被打乱",
			a.observeDefault.Get, a.SetObserveDefault),
	)

	notifications := settingsGroup(cx, a, "通知",
		core.View{Children: []core.Node{
			settingsToggleRow(cx, a, "settings-notify", "Agent 需要你时通知", "请求权限、出错或任务完成时",
				a.notifyAlerts.Get, func(v bool) {
					a.SetNotifyAlerts(v)
					if v {
						a.RequestNotificationPermissionIfNeeded(true)
					}
				}),
			settingsNotifyPrompt(cx, a),
		}},
	)

	snippets := settingsGroup(cx, a, "常用短语",
		settingsRow(cx, a, "settings-open-snippets",
			func() string {
				if n := len(a.snippets.Get()); n > 0 {
					return fmt.Sprintf("%d 条短语", n)
				}
				return "添加常用短语"
			},
			func() string { return snippetNames(a.snippets.Get()) },
			nil, open("settings-snippets")),
	)

	security := settingsGroup(cx, a, "安全",
		settingsRow(cx, a, "settings-open-key", func() string { return "本机密钥" },
			func() string { return "ed25519 · 复制授权命令给新机器" }, nil, open("settings-key")),
		settingsRow(cx, a, "settings-open-hosts", func() string { return "已信任的主机" },
			func() string { return trustedHostsSummary(a) }, nil, open("settings-hosts")),
	)

	updates := settingsGroup(cx, a, "更新",
		settingsToggleRow(cx, a, "settings-auto-update", "自动检查更新", "有新版本时提醒你",
			func() bool { return a.AutoUpdate(cx) },
			func(v bool) { a.SetAutoUpdate(cx, v) }),
		settingsRow(cx, a, "settings-check-update-btn", func() string { return "当前版本" }, nil,
			settingsValue(cx, a, func() string { return updateRowValue(cx, a) }, true),
			func() { a.CheckForAppUpdates(cx, false) }),
	)

	about := settingsGroup(cx, a, "关于",
		settingsRow(cx, a, "settings-tokens-btn", func() string { return "设计系统图鉴" }, nil, nil, open("tokens")),
	)

	return core.View{
		TestID: "screen-settings",
		StyleFunc: func() core.Style {
			return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Background: a.paletteOf(cx).Bg}
		},
		Children: []core.Node{
			TopHeader(cx, a, func() string { return "设置" },
				IconTap(cx, a, "settings-back-btn", "返回", iconBack, func() { u.subPage.Set("") }),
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
								Content: "herdr-nsgo v" + strings.TrimPrefix(appBuildVersion, "v") + " · 纯 Go 原生客户端",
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
									return "系统通知已关闭 · 前往系统设置开启"
								}
								return "还没允许系统通知 · 点按允许"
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
			return fmt.Sprintf("下载中 · %.0f%%", frac*100)
		}
		return "下载中…"
	case updater.PhaseInstalling:
		return "安装中…"
	}
	if st := updater.Status(cx); st.Available != "" {
		return "v" + strings.TrimPrefix(st.Available, "v") + " 可用 · 立即更新"
	}
	return "v" + strings.TrimPrefix(appBuildVersion, "v") + " · 检查更新"
}

// snippetNames is the first snippets' names, for the snippets row.
func snippetNames(sn []Snippet) string {
	if len(sn) == 0 {
		return "在聊天输入框上方一点就发送"
	}
	var names []string
	for i, s := range sn {
		if i == 3 {
			names = append(names, "…")
			break
		}
		names = append(names, s.Label)
	}
	return strings.Join(names, "、")
}

// trustedHostsSummary is how many hosts this phone trusts, and their names.
func trustedHostsSummary(a *App) string {
	recs := a.tofuRecords.Get()
	if len(recs) == 0 {
		return "还没有信任过任何主机"
	}
	var names []string
	for i, r := range recs {
		if i == 3 {
			names = append(names, "…")
			break
		}
		names = append(names, a.hostLabel(r.HostID))
	}
	return fmt.Sprintf("%d 台 · %s", len(recs), strings.Join(names, "、"))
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
			SectionHeader(cx, a, func() string { return "组件实时切片" }, nil),
			GroupCard(cx, a, "", []core.Node{
				core.View{
					Style: core.Style{
						Direction: core.Row,
						Gap:       Tokens.Space2,
						Padding:   core.Symmetric(core.Points(12), core.Points(14)),
					},
					Children: []core.Node{
						ActionButton(cx, a, "gallery-btn-primary", "主操作", ActionPrimary, nil),
						ActionButton(cx, a, "gallery-btn-secondary", "次操作", ActionSecondary, nil),
						ActionButton(cx, a, "gallery-btn-danger", "危险操作", ActionDanger, nil),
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
						dotSample("运行中", func(p Palette) core.Color { return p.Running }),
						dotSample("需要你", func(p Palette) core.Color { return p.Warn }),
						dotSample("异常", func(p Palette) core.Color { return p.Danger }),
						dotSample("空闲", func(p Palette) core.Color { return p.Fill }),
					},
				},
				InsetDivider(cx, a, 14),
				SheetListRow(cx, a, "gallery-sample-row", "分组列表行示例", "48px", iconTerminal, false, true, nil),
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
			TopHeader(cx, a, func() string { return "设计系统 Tokens" },
				IconTap(cx, a, "tokens-back-btn", "返回", iconBack, func() {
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
											SectionHeader(cx, a, func() string { return fmt.Sprintf("全部设计 Tokens · %d", len(catalog)) }, nil),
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
