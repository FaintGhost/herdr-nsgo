package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// instancesScreen renders the Quiet Studio multi-instance CorePool management tab:
// clean grouped cards, online emerald latency/count, TOFU shield line, quiet footer actions, and unified SheetModals.
func (u *uiController) instancesScreen(cx *core.Scope, wide bool) core.Node {
	a := u.app

	headerRight := []core.Node{
		IconTap(cx, a, "instances-add-btn", "手动添加实例", iconPlus, func() {
			u.editingHost.Set(Host{UseLocalKey: true})
			u.showAddInstance.Set(true)
		}),
	}
	if !wide {
		headerRight = append(headerRight, IconTap(cx, a, "instances-settings-btn", "设置", iconSettings, func() {
			u.subPage.Set("settings")
		}))
	}

	bottomPad := core.Points(96)
	if wide {
		bottomPad = Tokens.Space6
	}

	return core.View{
		TestID: "screen-instances",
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
			TopHeaderSyncing(cx, a, func() string { return "实例" }, headerRight),
			core.Scroll{
				EdgeEffects: core.EdgeEffects{Top: core.EdgeEffectSoft, Bottom: core.EdgeEffectSoft},
				Style:       core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Padding: core.Edges{
								Top:    Tokens.Space2,
								Left:   Tokens.PagePadX,
								Right:  Tokens.PagePadX,
								Bottom: bottomPad,
							},
							Gap: Tokens.Space3,
						},
						Children: []core.Node{
							core.Show{
								When: func() bool { return len(a.instances.Get()) == 0 },
								Then: func(cx *core.Scope) core.Node {
									return EmptyStateCard(cx, a,
										"尚未添加任何 herdr-core 实例",
										"填写 SSH 主机信息，即可同时连接多台独立运行的开发机。",
										"instances-empty-add", "添加第一台机器", func() {
											u.editingHost.Set(Host{UseLocalKey: true})
											u.showAddInstance.Set(true)
										},
									)
								},
							},
							core.Each(
								func() []InstanceSnapshot { return a.instances.Get() },
								func(s InstanceSnapshot) string { return s.InstanceID },
								func(cx *core.Scope, item func() InstanceSnapshot, _ func() int) core.Node {
									return u.instanceCard(cx, item)
								},
							),
							core.Each(
								a.pausedHosts.Get,
								func(h Host) string { return h.EffectiveID() },
								func(cx *core.Scope, item func() Host, _ func() int) core.Node {
									return u.pausedHostCard(cx, item())
								},
							),
						},
					},
				},
			},
		},
	}
}

func (u *uiController) instanceCard(cx *core.Scope, itemFn func() InstanceSnapshot) core.Node {
	a := u.app
	initial := itemFn()
	id := initial.InstanceID

	findTOFU := func(hostID string) string {
		for _, rec := range a.tofuRecords.Get() {
			if rec.HostID == hostID {
				return rec.Fingerprint
			}
		}
		return ""
	}

	quietAction := func(testID, label string, svg *core.SVG, danger bool, onPress func()) core.Node {
		return core.View{
			TestID: testID,
			Role:   core.RoleButton,
			OnPress: func(core.PressEvent) {
				playSelectionHaptic(cx)
				if onPress != nil {
					onPress()
				}
			},
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        core.Points(5),
				MinHeight:  core.Pt(32),
				Padding:    core.Symmetric(core.Points(4), core.Points(4)),
			},
			Children: []core.Node{
				core.Icon{
					SVG: svg,
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						fg := pal.TextSecondary
						if danger {
							fg = pal.Danger
						}
						return core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: fg}
					},
				},
				core.Text{
					Content: label,
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						fg := pal.TextSecondary
						if danger {
							fg = pal.Danger
						}
						return core.Style{
							Color:      fg,
							FontSize:   Tokens.FontCaption,
							FontWeight: core.FontWeightMedium,
						}
					},
				},
			},
		}
	}

	return GroupCard(cx, a, "instance-card-"+id, []core.Node{
		core.View{
			Style: core.Style{
				Padding: core.All(core.Points(14)),
				Gap:     Tokens.Space2,
			},
			Children: []core.Node{
				// Top line: 8px semantic dot + Instance name + right mono latency/count
				core.View{
					Style: core.Style{
						Direction:      core.Row,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifySpaceBetween,
						Gap:            Tokens.Space2,
					},
					Children: []core.Node{
						core.View{
							Style: core.Style{
								Direction:  core.Row,
								AlignItems: core.AlignCenter,
								Gap:        Tokens.Space2,
								FlexShrink: core.Shrink(1),
								MinWidth:   core.Pt(0),
							},
							Children: []core.Node{
								core.View{
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										s := itemFn()
										c := pal.Fill
										if s.Online {
											c = pal.Running
										} else if s.State == stateFailed {
											c = pal.Danger
										} else if s.State == stateDialing {
											c = pal.Warn
										}
										return core.Style{
											FlexShrink:   core.NoShrink,
											Width:        core.Pt(8),
											Height:       core.Pt(8),
											CornerRadius: 4,
											Background:   c,
										}
									},
								},
								core.Text{
									MaxLines:    1,
									ContentFunc: func() string { return itemFn().InstanceName },
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										return core.Style{
											FlexShrink: core.Shrink(1),
											MinWidth:   core.Pt(0),
											Color:      pal.Text,
											FontSize:   Tokens.FontRowTitle,
											FontWeight: core.FontWeightMedium,
										}
									},
								},
							},
						},
						core.View{
							Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(6), FlexShrink: core.NoShrink},
							Children: []core.Node{
								core.Show{
									When: func() bool { return itemFn().State == stateDialing },
									Then: func(cx *core.Scope) core.Node {
										return ui.Spinner{Size: 12, Variant: ui.SpinnerSpokes, Label: "连接中", Tint: func() core.Color { return a.paletteOf(cx).Warn }}
									},
								},
								core.Text{
									ContentFunc: func() string {
										s := itemFn()
										if s.Online {
											if s.LatencyMS > 0 {
												return fmt.Sprintf("%dms · %d 会话", s.LatencyMS, len(s.Terminals))
											}
											return fmt.Sprintf("在线 · %d 会话", len(s.Terminals))
										}
										if s.State == stateDialing {
											return "连接中…"
										}
										return "离线"
									},
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										s := itemFn()
										fg := pal.TextMuted
										if s.Online {
											fg = pal.Running
										} else if s.State == stateFailed {
											fg = pal.Danger
										} else if s.State == stateDialing {
											fg = pal.Warn
										}
										return core.Style{
											FlexShrink: core.NoShrink,
											Color:      fg,
											FontSize:   Tokens.FontMonoMeta,
											FontFamily: core.FontMonospace,
											FontWeight: core.FontWeightMedium,
										}
									},
								},
							},
						},
					},
				},
				// Target + CoreID metadata
				core.Text{
					MaxLines: 1,
					ContentFunc: func() string {
						s := itemFn()
						parts := []string{}
						if s.User != "" && s.Target != "" {
							parts = append(parts, s.User+"@"+s.Target)
						} else if s.Target != "" {
							parts = append(parts, s.Target)
						}
						if s.CoreID != "" {
							parts = append(parts, "core:"+s.CoreID)
						}
						if len(s.Machines) > 0 {
							parts = append(parts, fmt.Sprintf("联邦 +%d", len(s.Machines)))
						}
						return strings.Join(parts, " · ")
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
				// Every route to this machine, its speed, the one in use marked.
				core.Each(
					func() []RouteView { return a.routeViews.Get()[itemFn().CoreID] },
					func(r RouteView) string { return r.ID },
					func(cx *core.Scope, r func() RouteView, _ func() int) core.Node {
						return core.Text{
							ContentFunc: func() string { return a.routeLine(r(), true) },
							MaxLines:    1,
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								fg := pal.TextMuted
								if r().Current {
									fg = pal.Text
								}
								return core.Style{Color: fg, FontSize: Tokens.FontMonoMeta, FontFamily: a.MonoFontFamily()}
							},
						}
					},
				),
				// Machines this one relays that the phone could reach directly.
				core.Each(
					func() []Suggestion {
						var mine []Suggestion
						for _, sg := range suggestedMachines(a.instances.Get(), a.Hosts()) {
							if sg.Via == itemFn().InstanceID {
								mine = append(mine, sg)
							}
						}
						return mine
					},
					func(sg Suggestion) string { return sg.Machine.ID },
					func(cx *core.Scope, sg func() Suggestion, idx func() int) core.Node {
						return u.suggestionRow(cx, sg)
					},
				),
				// TOFU Fingerprint shield line
				core.Show{
					When: func() bool { return findTOFU(itemFn().InstanceID) != "" },
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							Style: core.Style{
								Direction:  core.Row,
								AlignItems: core.AlignCenter,
								Gap:        core.Points(5),
							},
							Children: []core.Node{
								core.Icon{
									SVG: iconShield,
									StyleFunc: func() core.Style {
										return core.Style{Width: core.Pt(13), Height: core.Pt(13), FlexShrink: core.NoShrink, Color: a.paletteOf(cx).TextMuted}
									},
								},
								core.Text{
									MaxLines: 1,
									ContentFunc: func() string {
										fp := findTOFU(itemFn().InstanceID)
										if len(fp) > 28 {
											fp = fp[:28] + "…"
										}
										return "TOFU " + fp
									},
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										return core.Style{
											FlexShrink: core.Shrink(1),
											MinWidth:   core.Pt(0),
											Color:      pal.TextMuted,
											FontSize:   Tokens.FontMonoMeta,
											FontFamily: core.FontMonospace,
										}
									},
								},
							},
						}
					},
				},
				// Error problem banner if present
				core.Show{
					When: func() bool { return itemFn().Problem != "" },
					Then: func(cx *core.Scope) core.Node {
						return core.Text{
							ContentFunc: func() string { return itemFn().Problem },
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{
									Color:    pal.Danger,
									FontSize: Tokens.FontCaption,
								}
							},
						}
					},
				},
			},
		},
		InsetDivider(cx, a, 14),
		settingsToggleRow(cx, a, "inst-keep-"+id, "保持连接", "关掉后当它不在：不连它、不经它中转，也不经别的机器去连它", func() bool { return true }, func(on bool) {
			if !on {
				a.SetHostEnabled(id, false)
			}
		}),
		// Quiet bottom hairline footer with text+icon actions
		core.View{
			StyleFunc: func() core.Style {
				pal := a.paletteOf(cx)
				return core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Borders:        core.Edges{Top: 1},
					BorderColor:    pal.Separator,
					Padding:        core.Symmetric(Tokens.Space1, core.Points(12)),
				}
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space3},
					Children: []core.Node{
						quietAction("inst-reconnect-"+id, "重连", iconRefresh, false, func() {
							a.ReconnectInstance(itemFn().InstanceID)
						}),
						quietAction("inst-edit-"+id, "编辑", iconPencil, false, func() {
							cur := itemFn()
							h := Host{ID: cur.InstanceID, Label: cur.InstanceName, Target: cur.Target, User: cur.User, UseLocalKey: true}
							for _, saved := range a.Hosts() {
								if saved.EffectiveID() == cur.InstanceID {
									h = saved
									break
								}
							}
							u.editingHost.Set(h)
							u.showAddInstance.Set(true)
						}),
					},
				},
				quietAction("inst-delete-"+id, "删除", iconTrash, true, func() {
					cur := itemFn()
					// Deleting drops the saved address, user, password and key on this device,
					// which cannot come back without typing them again, so it asks first.
					cx.ShowAlert(core.AlertConfig{
						Title:   "删除「" + cur.InstanceName + "」？",
						Message: "这台设备上保存的地址、用户名、密码和私钥会一起删掉，之后要重新填写。机器上正在运行的会话不受影响。",
						Actions: []core.AlertAction{
							{Label: "删除", Role: core.AlertDestructive},
							{Label: "取消", Role: core.AlertCancel},
						},
						Cancelable: true,
					}, func(i int) {
						if i == 0 {
							a.RemoveHost(cur.InstanceID)
						}
					})
				}),
			},
		},
	})
}

// addInstanceModal renders the manual SSH instance creation / edit form with live connection test.
func (u *uiController) addInstanceModal(cx *core.Scope) core.Node {
	a := u.app
	initial := u.editingHost.Get()
	label := core.NewSignal(cx, initial.Label)
	target := core.NewSignal(cx, initial.Target)
	altTargets := core.NewSignal(cx, initial.AltTargets)
	user := core.NewSignal(cx, initial.User)
	password := core.NewSignal(cx, "")
	privKey := core.NewSignal(cx, "")
	useLocalKey := core.NewSignal(cx, initial.UseLocalKey || initial.Target == "")
	pinnedFP := core.NewSignal(cx, initial.PinnedFP)
	testStatus := core.NewSignal(cx, "")
	testingConn := core.NewSignal(cx, false)

	buildHost := func() Host {
		h := Host{
			ID:          initial.ID,
			CoreID:      initial.CoreID,
			Label:       strings.TrimSpace(label.Get()),
			Target:      strings.TrimSpace(target.Get()),
			AltTargets:  strings.TrimSpace(altTargets.Get()),
			User:        strings.TrimSpace(user.Get()),
			Password:    password.Get(),
			Key:         strings.TrimSpace(privKey.Get()),
			UseLocalKey: useLocalKey.Get(),
			PinnedFP:    strings.TrimSpace(pinnedFP.Get()),
		}
		if h.Label == "" {
			h.Label = h.Target
		}
		return h
	}
	runTest := func() {
		h := buildHost()
		if h.Target == "" {
			testStatus.Set("失败：请先填写主机地址。")
			return
		}
		testingConn.Set(true)
		testStatus.Set("正在通过 SSH 连接并校验 herdr-core…")
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			hello, ms, err := a.TestConnection(ctx, h)
			a.post(func() {
				testingConn.Set(false)
				if err != nil {
					testStatus.Set("失败：" + explain(err))
					return
				}
				name := hello.Core.Name
				if name == "" {
					name = h.Target
				}
				testStatus.Set(fmt.Sprintf("成功：已连上 %s（%s，%dms）", name, hello.Version, ms))
			})
		}()
	}
	// The relay this form's machine was suggested from, which can authorize this phone on it.
	via := u.suggestedFrom.Get()
	if via.Machine.ID == "" || via.Machine.ID != initial.CoreID {
		via = Suggestion{}
	}
	confirmAuthorize := core.NewSignal(cx, false)
	authorize := func() {
		confirmAuthorize.Set(false)
		testingConn.Set(true)
		testStatus.Set("正在经 " + via.ViaName + " 授权这台手机…")
		go func() {
			err := a.AuthorizeViaRelay(via.Via, via.Machine.Name)
			a.post(func() {
				testingConn.Set(false)
				if err != nil {
					testStatus.Set("失败：" + err.Error())
					return
				}
				runTest()
			})
		}()
	}

	field := func(testID, title, placeholder string, val func() string, onChange func(string), secure bool) core.Node {
		return core.View{
			Style: core.Style{Gap: core.Points(4)},
			Children: []core.Node{
				core.Text{
					Content: title,
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{
							Color:      pal.TextSecondary,
							FontSize:   Tokens.FontCaption,
							FontWeight: core.FontWeightSemibold,
						}
					},
				},
				ui.Input{
					TestID:      testID,
					Placeholder: placeholder,
					Value:       val,
					OnChange:    onChange,
					Masked:      secure,
					// Hosts, users, keys and fingerprints are typed as they are: no capital, no correction.
					AutoCapitalize: core.AutoCapitalizeNone,
					NoAutoCorrect:  true,
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{
							Width:        core.Pct(100),
							MinHeight:    core.Pt(Tokens.SizeTouch),
							Background:   pal.SurfaceRaised,
							Color:        pal.Text,
							CornerRadius: Tokens.RadiusCtrl,
							BorderColor:  pal.Border,
							BorderWidth:  1,
						}
					},
				},
			},
		}
	}

	title := "添加 SSH 实例"
	if isSavedHost(a.Hosts(), initial) {
		title = "编辑 SSH 实例"
	}
	return SheetModal(cx, a, "instance-form", title, "instance-form-close", func() {
		u.showAddInstance.Set(false)
	}, []core.Node{
		field("form-label", "实例备注名", "例如 mac-mini / kr-prod", label.Get, label.Set, false),
		field("form-target", "主机地址（支持 Tailscale / 局域网 IP）", "100.97.151.80:22", target.Get, target.Set, false),
		field("form-alt-targets", "其他地址（可选：局域网、Tailscale 等，逗号分隔；同时试，走最快的）", "192.168.1.5:22, 100.64.0.10:22", altTargets.Get, altTargets.Set, false),
		field("form-user", "SSH 用户名", "root 或当前系统用户名", user.Get, user.Set, false),
		core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
			},
			Children: []core.Node{
				core.Text{
					Content: "使用本机自动生成的 ed25519 密钥",
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{Color: pal.Text, FontSize: Tokens.FontBody}
					},
				},
				ui.Switch{
					TestID:   "form-use-local-key",
					Checked:  useLocalKey.Get,
					OnChange: useLocalKey.Set,
					Label:    "使用本机 ed25519 密钥",
				},
			},
		},
		field("form-password", "SSH 密码（可选，存入系统加密钥匙串）", "留空则仅使用密钥认证", password.Get, password.Set, true),
		field("form-privkey", "自定义 OpenSSH 私钥（可选，留空用本机密钥）", "-----BEGIN OPENSSH PRIVATE KEY-----", privKey.Get, privKey.Set, false),
		field("form-fp", "预置主机指纹（可选，TOFU 强校验）", "SHA256:...", pinnedFP.Get, pinnedFP.Set, false),
		core.Show{
			When: func() bool { return initial.CoreID != "" && strings.TrimSpace(pinnedFP.Get()) == "" },
			Then: func(cx *core.Scope) core.Node {
				return settingsNote(cx, a, "没查到指纹，首次连接会直接记下对方的指纹。")
			},
		},
		core.Show{
			When: func() bool { return testStatus.Get() != "" },
			Then: func(cx *core.Scope) core.Node {
				return core.Text{
					ContentFunc: testStatus.Get,
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						fg := pal.TextSecondary
						if strings.HasPrefix(testStatus.Get(), "成功") {
							fg = pal.Running
						} else if strings.HasPrefix(testStatus.Get(), "失败") {
							fg = pal.Danger
						}
						return core.Style{Color: fg, FontSize: Tokens.FontCaption}
					},
				}
			},
		},
		core.Show{
			When: func() bool { return via.Via != "" && strings.Contains(testStatus.Get(), "认证失败") },
			Then: func(cx *core.Scope) core.Node {
				return ActionButton(cx, a, "form-authorize-btn", "在 "+via.Machine.Name+" 上授权这台手机", ActionPrimary, func() {
					confirmAuthorize.Set(true)
				})
			},
		},
		core.Show{
			When: confirmAuthorize.Get,
			Then: func(cx *core.Scope) core.Node {
				return SheetModal(cx, a, "authorize-confirm", "授权这台手机？", "authorize-close", func() { confirmAuthorize.Set(false) }, []core.Node{
					core.Text{Content: "会在 " + via.Machine.Name + " 的 ~/.ssh/authorized_keys 里加一行这台手机的公钥（已经有了就不重复加），借 " + via.ViaName + " 的连接执行。", StyleFunc: func() core.Style {
						return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption + 0.5}
					}},
					ActionButton(cx, a, "authorize-confirm-btn", "授权", ActionPrimary, authorize),
					ActionButton(cx, a, "authorize-cancel", "取消", ActionSecondary, func() { confirmAuthorize.Set(false) }),
				})
			},
		},
		core.View{
			Style: core.Style{Direction: core.Row, Gap: Tokens.Space2},
			Children: []core.Node{
				core.View{
					Style: core.Style{FlexGrow: 1},
					Children: []core.Node{
						ActionButtonFunc(cx, a, "form-test-btn", func() string {
							if testingConn.Get() {
								return "测试中…"
							}
							return "测试连接"
						}, ActionSecondary, runTest),
					},
				},
				core.View{
					Style: core.Style{FlexGrow: 1},
					Children: []core.Node{
						ActionButton(cx, a, "form-save-btn", "保存并连接", ActionPrimary, func() {
							h := buildHost()
							if h.Target == "" {
								testStatus.Set("失败：主机地址不能为空。")
								return
							}
							a.SaveHost(h)
							u.showAddInstance.Set(false)
							a.notifyToast("已保存实例：" + h.Label)
						}),
					},
				},
			},
		},
	})
}

// pausedHostCard is a machine turned off for now: its name, where it is, and the switch back on.
func (u *uiController) pausedHostCard(cx *core.Scope, h Host) core.Node {
	a := u.app
	id := h.EffectiveID()
	where := h.Target
	if h.User != "" {
		where = h.User + "@" + h.Target
	}
	return GroupCard(cx, a, "instance-paused-"+id, []core.Node{
		settingsRow(cx, a, "", func() string { return h.Label }, func() string { return "已暂时断开 · " + where }, nil, nil),
		InsetDivider(cx, a, 14),
		settingsToggleRow(cx, a, "inst-keep-"+id, "保持连接", "打开后重新连上它", func() bool { return false }, func(on bool) {
			if on {
				a.SetHostEnabled(id, true)
			}
		}),
	})
}

// suggestionRow offers a machine this instance relays as a direct connection: a tap looks it up
// through the relay and opens the add form filled in.
func (u *uiController) suggestionRow(cx *core.Scope, sg func() Suggestion) core.Node {
	a := u.app
	looking := core.NewSignal(cx, false)
	s0 := sg()
	return settingsRow(cx, a, "suggest-"+s0.Via+"-"+s0.Machine.Name,
		func() string { return "经 " + sg().ViaName + " 还能到 " + sg().Machine.Name },
		func() string {
			if looking.Get() {
				return "正在经 " + sg().ViaName + " 查地址和指纹…"
			}
			return "加成直连：Mac 不在时也能连，并自动走更快的线路"
		},
		nil, func() {
			if looking.Get() {
				return
			}
			looking.Set(true)
			s := sg()
			u.suggestedFrom.Set(s)
			go func() {
				h, err := a.DiscoverHost(s.Via, s.Machine)
				a.post(func() {
					looking.Set(false)
					if err != nil {
						a.notifyToast(err.Error())
						return
					}
					u.editingHost.Set(h)
					u.showAddInstance.Set(true)
				})
			}()
		})
}

// isSavedHost reports whether the form opened on a machine that is already saved, so its title can say
// whether it adds one or edits one.
func isSavedHost(saved []Host, h Host) bool {
	if h.Target == "" {
		return false
	}
	id := h.EffectiveID()
	for _, s := range saved {
		if s.EffectiveID() == id {
			return true
		}
	}
	return false
}
