package main

import (
	"context"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// instancesScreen renders the Quiet Studio multi-instance CorePool management tab:
// clean grouped cards, online emerald latency/count, TOFU shield line, quiet footer actions, and unified SheetModals.
func (u *uiController) instancesScreen(cx *core.Scope, wide bool) core.Node {
	a := u.app

	headerRight := []core.Node{
		IconTap(cx, a, "instances-add-btn", tr().HomeInstAddManual(), iconPlus, func() {
			u.editingHost.Set(hc.Host{UseLocalKey: true})
			u.showAddInstance.Set(true)
		}),
	}
	if !wide {
		headerRight = append(headerRight, IconTap(cx, a, "instances-settings-btn", tr().HomeSettings(), iconSettings, func() {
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
			TopHeaderSyncing(cx, a, func() string { return tr().HomeInstTitle() }, headerRight),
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
										tr().HomeInstEmptyTitle(),
										tr().HomeInstEmptyBody(),
										"instances-empty-add", tr().HomeInstEmptyAdd(), func() {
											u.editingHost.Set(hc.Host{UseLocalKey: true})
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
								func(h hc.Host) string { return h.EffectiveID() },
								func(cx *core.Scope, item func() hc.Host, _ func() int) core.Node {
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
										return ui.Spinner{Size: 12, Variant: ui.SpinnerSpokes, Label: tr().HomeInstConnecting(), Tint: func() core.Color { return a.paletteOf(cx).Warn }}
									},
								},
								core.Text{
									ContentFunc: func() string {
										s := itemFn()
										if s.Online {
											if s.LatencyMS > 0 {
												return tr().HomeInstLatencySessions(int(s.LatencyMS), len(s.Terminals))
											}
											return tr().HomeInstOnlineSessions(len(s.Terminals))
										}
										if s.State == stateDialing {
											return tr().HomeInstConnectingEllipsis()
										}
										return tr().HomeInstOffline()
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
							parts = append(parts, tr().HomeInstFederation(len(s.Machines)))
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
				// A first connection waiting on its host key: the fingerprint and the way to confirm it.
				core.Show{
					When: func() bool { return itemFn().AskKey.Fingerprint != "" },
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							Style: core.Style{Gap: Tokens.Space1, AlignItems: core.AlignStart},
							Children: []core.Node{
								core.Text{
									TestID:      "inst-hostkey-fp-" + id,
									ContentFunc: func() string { return itemFn().AskKey.Fingerprint },
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										return core.Style{Color: pal.Text, FontSize: Tokens.FontMonoMeta, FontFamily: core.FontMonospace}
									},
								},
								quietAction("inst-hostkey-confirm-"+id, tr().HomeHostKeyConfirm(), iconShield, false, func() {
									a.askHostKey(itemFn())
								}),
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
		settingsToggleRow(cx, a, "inst-keep-"+id, tr().HomeInstKeepConnected(), tr().HomeInstKeepOnSub(), func() bool { return true }, func(on bool) {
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
						quietAction("inst-reconnect-"+id, tr().HomeInstReconnect(), iconRefresh, false, func() {
							a.ReconnectInstance(itemFn().InstanceID)
						}),
						quietAction("inst-edit-"+id, tr().CommonEdit(), iconPencil, false, func() {
							cur := itemFn()
							h := hc.Host{ID: cur.InstanceID, Label: cur.InstanceName, Target: cur.Target, User: cur.User, UseLocalKey: true}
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
				quietAction("inst-delete-"+id, tr().CommonDelete(), iconTrash, true, func() {
					cur := itemFn()
					// Deleting drops the saved address, user, password and key on this device,
					// which cannot come back without typing them again, so it asks first.
					cx.ShowAlert(core.AlertConfig{
						Title:   tr().HomeInstDeleteTitle(cur.InstanceName),
						Message: tr().HomeInstDeleteMessage(),
						Actions: []core.AlertAction{
							{Label: tr().CommonDelete(), Role: core.AlertDestructive},
							{Label: tr().CommonCancel(), Role: core.AlertCancel},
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
	// testOutcome colors the status line: 1 succeeded, -1 failed, 0 still working. authFailed says
	// the last test failed at SSH authentication, which the relay can fix by authorizing this phone.
	testOutcome := core.NewSignal(cx, 0)
	authFailed := core.NewSignal(cx, false)
	setStatus := func(text string, outcome int) {
		testStatus.Set(text)
		testOutcome.Set(outcome)
		authFailed.Set(false)
	}
	testingConn := core.NewSignal(cx, false)

	buildHost := func() hc.Host {
		h := hc.Host{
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
			setStatus(tr().HomeFormFailNoTarget(), -1)
			return
		}
		testingConn.Set(true)
		setStatus(tr().HomeFormTestingStatus(), 0)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			hello, ms, seen, err := a.TestConnectionKey(ctx, h)
			a.post(func() {
				testingConn.Set(false)
				if err != nil {
					setStatus(tr().HomeFormFailed(explain(err)), -1)
					authFailed.Set(strings.Contains(err.Error(), "unable to authenticate"))
					return
				}
				name := hello.Core.Name
				if name == "" {
					name = h.Target
				}
				status := tr().HomeFormSuccess(int(ms), name, hello.Version)
				if seen.Fingerprint != "" {
					// Show the key that answered, and pin the host to it, so what gets saved is the
					// machine this test reached and the user can compare it with the host's own.
					if seen.Known {
						status += "\n" + tr().HomeFormHostKeyKnown(seen.Fingerprint)
					} else {
						status += "\n" + tr().HomeFormHostKeyNew(seen.Fingerprint, hostKeyFile(seen.KeyType))
					}
					if strings.TrimSpace(pinnedFP.Get()) == "" {
						pinnedFP.Set(seen.Fingerprint)
					}
				}
				setStatus(status, 1)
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
		setStatus(tr().HomeFormAuthorizing(via.ViaName), 0)
		go func() {
			err := a.AuthorizeViaRelay(via.Via, via.Machine.Name)
			a.post(func() {
				testingConn.Set(false)
				if err != nil {
					setStatus(tr().HomeFormFailed(err.Error()), -1)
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

	title := tr().HomeFormTitleAdd()
	if isSavedHost(a.Hosts(), initial) {
		title = tr().HomeFormTitleEdit()
	}
	return SheetModal(cx, a, "instance-form", title, "instance-form-close", func() {
		u.showAddInstance.Set(false)
	}, []core.Node{
		field("form-label", tr().HomeFormLabel(), tr().HomeFormLabelPlaceholder(), label.Get, label.Set, false),
		field("form-target", tr().HomeFormTarget(), "100.97.151.80:22", target.Get, target.Set, false),
		field("form-alt-targets", tr().HomeFormAltTargets(), "192.168.1.5:22, 100.64.0.10:22", altTargets.Get, altTargets.Set, false),
		field("form-user", tr().HomeFormUser(), tr().HomeFormUserPlaceholder(), user.Get, user.Set, false),
		core.View{
			Style: core.Style{
				Direction:      core.Row,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifySpaceBetween,
			},
			Children: []core.Node{
				core.Text{
					Content: tr().HomeFormUseLocalKey(),
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{Color: pal.Text, FontSize: Tokens.FontBody}
					},
				},
				ui.Switch{
					TestID:   "form-use-local-key",
					Checked:  useLocalKey.Get,
					OnChange: useLocalKey.Set,
					Label:    tr().HomeFormUseLocalKeyA11y(),
				},
			},
		},
		field("form-password", tr().HomeFormPassword(), tr().HomeFormPasswordPlaceholder(), password.Get, password.Set, true),
		field("form-privkey", tr().HomeFormPrivKey(), "-----BEGIN OPENSSH PRIVATE KEY-----", privKey.Get, privKey.Set, false),
		field("form-fp", tr().HomeFormFingerprint(), "SHA256:...", pinnedFP.Get, pinnedFP.Set, false),
		core.Show{
			When: func() bool { return initial.CoreID != "" && strings.TrimSpace(pinnedFP.Get()) == "" },
			Then: func(cx *core.Scope) core.Node {
				return settingsNote(cx, a, tr().HomeFormNoFingerprint())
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
						if testOutcome.Get() > 0 {
							fg = pal.Running
						} else if testOutcome.Get() < 0 {
							fg = pal.Danger
						}
						return core.Style{Color: fg, FontSize: Tokens.FontCaption}
					},
				}
			},
		},
		core.Show{
			When: func() bool { return via.Via != "" && authFailed.Get() },
			Then: func(cx *core.Scope) core.Node {
				return ActionButton(cx, a, "form-authorize-btn", tr().HomeFormAuthorizeOn(via.Machine.Name), ActionPrimary, func() {
					confirmAuthorize.Set(true)
				})
			},
		},
		core.Presence{
			When: confirmAuthorize.Get,
			Then: func(cx *core.Scope) core.Node {
				return SheetModal(cx, a, "authorize-confirm", tr().HomeFormAuthorizeTitle(), "authorize-close", func() { confirmAuthorize.Set(false) }, []core.Node{
					core.Text{Content: tr().HomeFormAuthorizeBody(via.Machine.Name, via.ViaName), StyleFunc: func() core.Style {
						return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption + 0.5}
					}},
					ActionButton(cx, a, "authorize-confirm-btn", tr().HomeFormAuthorize(), ActionPrimary, authorize),
					ActionButton(cx, a, "authorize-cancel", tr().CommonCancel(), ActionSecondary, func() { confirmAuthorize.Set(false) }),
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
								return tr().HomeFormTestingBtn()
							}
							return tr().HomeFormTest()
						}, ActionSecondary, runTest),
					},
				},
				core.View{
					Style: core.Style{FlexGrow: 1},
					Children: []core.Node{
						ActionButton(cx, a, "form-save-btn", tr().HomeFormSave(), ActionPrimary, func() {
							h := buildHost()
							if h.Target == "" {
								setStatus(tr().HomeFormFailEmptyTarget(), -1)
								return
							}
							a.SaveHost(h)
							u.showAddInstance.Set(false)
							a.notifyToastWithKind(tr().HomeFormSavedToast(h.Label), toastSuccess)
						}),
					},
				},
			},
		},
	})
}

// pausedHostCard is a machine turned off for now: its name, where it is, and the switch back on.
func (u *uiController) pausedHostCard(cx *core.Scope, h hc.Host) core.Node {
	a := u.app
	id := h.EffectiveID()
	where := h.Target
	if h.User != "" {
		where = h.User + "@" + h.Target
	}
	return GroupCard(cx, a, "instance-paused-"+id, []core.Node{
		settingsRow(cx, a, "", func() string { return h.Label }, func() string { return tr().HomeInstPausedSub(where) }, nil, nil),
		InsetDivider(cx, a, 14),
		settingsToggleRow(cx, a, "inst-keep-"+id, tr().HomeInstKeepConnected(), tr().HomeInstKeepOffSub(), func() bool { return false }, func(on bool) {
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
		func() string { return tr().HomeSuggestTitle(sg().ViaName, sg().Machine.Name) },
		func() string {
			if looking.Get() {
				return tr().HomeSuggestLooking(sg().ViaName)
			}
			return tr().HomeSuggestSub()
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
						a.notifyToastWithKind(err.Error(), toastError)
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
func isSavedHost(saved []hc.Host, h hc.Host) bool {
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
