package main

import (
	"context"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// newSessionSheet renders the New Session bottom sheet: select target online instance,
// optional federated machine (p.On), template from templates.list (or Shell), cwd/name/prompt, and run.
func (u *uiController) newSessionSheet(cx *core.Scope) core.Node {
	a := u.app
	snaps := a.instances.Get()
	defaultInst := a.activeInstanceFilter.Get()
	if defaultInst == "" && len(snaps) > 0 {
		for _, s := range snaps {
			if s.Online {
				defaultInst = s.InstanceID
				break
			}
		}
		if defaultInst == "" {
			defaultInst = snaps[0].InstanceID
		}
	}

	selectedInst := core.NewSignal(cx, defaultInst)
	selectedMachine := core.NewSignal(cx, "") // "" = local on target instance
	selectedTpl := core.NewSignal(cx, "shell")
	cwd := core.NewSignal(cx, "")
	name := core.NewSignal(cx, "")
	prompt := core.NewSignal(cx, "")
	errMsg := core.NewSignal(cx, "")
	submitting := core.NewSignal(cx, false)

	// Working-directory completion: subdirectories of what is being typed, listed on the target
	// machine through machine.exec, plus directories existing terminals there already run in.
	completer := newCwdCompleter(a.TranscriptBackend())
	cwdSuggestions := core.NewSignalFunc(cx, []cwdSuggestion(nil), nil)
	cwdOpen := core.NewSignal(cx, false)
	var cwdRequest uint64
	refreshCwd := func() {
		cwdRequest++
		id := cwdRequest
		inst, machine, input := selectedInst.GetUntracked(), selectedMachine.GetUntracked(), cwd.GetUntracked()
		var recent []string
		for _, s := range a.instances.GetUntracked() {
			if s.InstanceID == inst {
				recent = recentCwds(s.Terminals, machine)
			}
		}
		life := cx.Context()
		go func() {
			ctx, cancel := context.WithTimeout(life, 6*time.Second)
			defer cancel()
			rows := completer.suggest(ctx, inst, machine, input, recent)
			cx.Post(func() {
				if id == cwdRequest {
					cwdSuggestions.Set(rows)
				}
			})
		}()
	}
	// targetChanged drops directories listed for the previous instance or machine.
	targetChanged := func() {
		cwdSuggestions.Set(nil)
		if cwdOpen.GetUntracked() {
			refreshCwd()
		}
	}

	syncDefaultTemplate := func(instID string) {
		for _, s := range a.instances.Get() {
			if s.InstanceID == instID {
				if len(s.Templates) > 0 {
					selectedTpl.Set(s.Templates[0].Name)
				} else {
					selectedTpl.Set("shell")
				}
				return
			}
		}
		selectedTpl.Set("shell")
	}
	syncDefaultTemplate(defaultInst)

	currentTemplates := func() []hc.Template {
		id := selectedInst.Get()
		for _, s := range a.instances.Get() {
			if s.InstanceID == id {
				return s.Templates
			}
		}
		return nil
	}

	currentMachines := func() []hc.MachineView {
		id := selectedInst.Get()
		for _, s := range a.instances.Get() {
			if s.InstanceID == id {
				return s.Machines
			}
		}
		return nil
	}

	inputField := func(testID, label, placeholder string, val func() string, onChange func(string), path bool, onFocus func()) core.Node {
		autoCap := core.AutoCapitalizeSentences
		if path {
			autoCap = core.AutoCapitalizeNone
		}
		return core.View{
			Style: core.Style{Gap: core.Points(4)},
			Children: []core.Node{
				core.Text{
					Content: label,
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{Color: pal.TextSecondary, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightSemibold}
					},
				},
				ui.Input{
					TestID:         testID,
					Placeholder:    placeholder,
					Value:          val,
					OnChange:       onChange,
					OnFocus:        onFocus,
					AutoCapitalize: autoCap,
					NoAutoCorrect:  path,
					OnSubmit:       func(string) { cwdOpen.Set(false) },
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						st := core.Style{
							Width:        core.Pct(100),
							MinHeight:    core.Pt(Tokens.SizeTouch),
							Background:   pal.SurfaceRaised,
							Color:        pal.Text,
							CornerRadius: Tokens.RadiusCtrl,
							BorderColor:  pal.Border,
							BorderWidth:  1,
						}
						if path {
							st.FontFamily = core.FontMonospace
						}
						return st
					},
				},
			},
		}
	}

	showMux := core.NewSignal(cx, false)
	form := SheetModal(cx, a, "sheet-new-session", tr().HomeNewSession(), "sheet-new-session-close", func() {
		u.showNewSession.Set(false)
	}, []core.Node{
		// Target instance chips
		core.View{
			Style: core.Style{Gap: Tokens.Space1},
			Children: []core.Node{
				core.Text{
					Content: tr().HomeNewTargetInstance(),
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{Color: pal.TextSecondary, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightSemibold}
					},
				},
				core.Scroll{
					Horizontal:    true,
					NoShrink:      true,
					HideIndicator: true,
					Children: []core.Node{
						core.View{
							Style: core.Style{Direction: core.Row, Gap: Tokens.Space2},
							Children: []core.Node{
								core.Each(
									func() []InstanceSnapshot { return a.instances.Get() },
									func(s InstanceSnapshot) string { return s.InstanceID },
									func(cx *core.Scope, item func() InstanceSnapshot, _ func() int) core.Node {
										s0 := item()
										return FilterPill(cx, a, "new-inst-"+s0.InstanceID, func() string {
											return item().InstanceName
										}, func() bool {
											return selectedInst.Get() == item().InstanceID
										}, func() bool {
											return item().Online
										}, func() {
											id := item().InstanceID
											selectedInst.Set(id)
											selectedMachine.Set("")
											syncDefaultTemplate(id)
											targetChanged()
										})
									},
								),
							},
						},
					},
				},
			},
		},
		// Optional federated remote machine selector (when instance has Machines)
		core.Show{
			When: func() bool { return len(currentMachines()) > 0 },
			Then: func(cx *core.Scope) core.Node {
				return core.View{
					Style: core.Style{Gap: Tokens.Space1},
					Children: []core.Node{
						core.Text{
							Content: tr().HomeNewMachine(),
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{Color: pal.TextSecondary, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightSemibold}
							},
						},
						core.Scroll{
							Horizontal:    true,
							HideIndicator: true,
							Children: []core.Node{
								core.View{
									Style: core.Style{Direction: core.Row, Gap: Tokens.Space2},
									Children: []core.Node{
										FilterPill(cx, a, "new-machine-local", func() string { return tr().HomeNewLocal() }, func() bool {
											return selectedMachine.Get() == ""
										}, nil, func() {
											selectedMachine.Set("")
											targetChanged()
										}),
										core.Each(
											currentMachines,
											func(m hc.MachineView) string { return m.Name },
											func(cx *core.Scope, item func() hc.MachineView, _ func() int) core.Node {
												m0 := item()
												return FilterPill(cx, a, "new-machine-"+m0.Name, func() string {
													return item().Name
												}, func() bool {
													return selectedMachine.Get() == item().Name
												}, nil, func() {
													selectedMachine.Set(item().Name)
													targetChanged()
												})
											},
										),
									},
								},
							},
						},
					},
				}
			},
		},
		GroupCard(cx, a, "", []core.Node{
			SheetListRow(cx, a, "new-host-mux", tr().HomeNewMux(), "", iconTerminal, false, true, func() {
				if submitting.Get() {
					return
				}
				if selectedInst.Get() == "" {
					errMsg.Set(tr().HomeNewPickInstance())
					return
				}
				showMux.Set(true)
			}),
		}),
		// Template / Shell chips
		core.View{
			Style: core.Style{Gap: Tokens.Space1},
			Children: []core.Node{
				core.Text{
					Content: tr().HomeNewTemplate(),
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{Color: pal.TextMuted, FontSize: Tokens.FontSection, FontWeight: core.FontWeightMedium}
					},
				},
				core.Scroll{
					Horizontal:    true,
					NoShrink:      true,
					HideIndicator: true,
					Children: []core.Node{
						core.View{
							Style: core.Style{Direction: core.Row, Gap: Tokens.Space2},
							Children: []core.Node{
								core.Each(
									currentTemplates,
									func(t hc.Template) string { return t.Name },
									func(cx *core.Scope, item func() hc.Template, _ func() int) core.Node {
										t0 := item()
										return FilterPill(cx, a, "tpl-chip-"+t0.Name, func() string {
											return templateChipLabel(item().Name)
										}, func() bool {
											return selectedTpl.Get() == item().Name
										}, nil, func() {
											selectedTpl.Set(item().Name)
										})
									},
								),
								FilterPill(cx, a, "tpl-chip-shell", func() string { return "Shell" }, func() bool {
									return selectedTpl.Get() == "shell"
								}, nil, func() {
									selectedTpl.Set("shell")
								}),
							},
						},
					},
				},
			},
		},
		GroupCard(cx, a, "", []core.Node{
			core.View{
				Style: core.Style{Padding: core.All(core.Points(14)), Gap: Tokens.Space3},
				Children: []core.Node{
					core.View{
						Style: core.Style{Gap: Tokens.Space2},
						Children: []core.Node{
							inputField("new-session-cwd", tr().HomeNewCwd(), "~/workspace/project", cwd.Get, func(v string) {
								cwd.Set(v)
								cwdOpen.Set(true)
								// Until the machine answers, keep only what still matches, so a directory
								// that no longer fits the typed path never lingers in the list.
								cwdSuggestions.Set(narrowCwdSuggestions(cwdSuggestions.GetUntracked(), v))
								refreshCwd()
							}, true, func() {
								cwdOpen.Set(true)
								refreshCwd()
							}),
							core.Show{
								When: func() bool { return cwdOpen.Get() && len(cwdSuggestions.Get()) > 0 },
								Then: func(cx *core.Scope) core.Node {
									return cwdSuggestionList(cx, a, cwdSuggestions.Get, func(v string) {
										cwd.Set(v)
										refreshCwd()
									})
								},
							},
						},
					},
					inputField("new-session-name", tr().HomeNewName(), tr().HomeNewNamePlaceholder(), name.Get, name.Set, true, func() { cwdOpen.Set(false) }),
					inputField("new-session-prompt", tr().HomeNewPrompt(), tr().HomeNewPromptPlaceholder(), prompt.Get, prompt.Set, false, func() { cwdOpen.Set(false) }),
				},
			},
		}),
		core.Show{
			When: func() bool { return errMsg.Get() != "" },
			Then: func(cx *core.Scope) core.Node {
				return core.Text{
					ContentFunc: errMsg.Get,
					StyleFunc: func() core.Style {
						pal := a.paletteOf(cx)
						return core.Style{Color: pal.Danger, FontSize: Tokens.FontCaption}
					},
				}
			},
		},
		ActionButtonFunc(cx, a, "new-session-submit", func() string {
			if submitting.Get() {
				return tr().HomeNewCreating()
			}
			return tr().HomeNewStart()
		}, ActionPrimary, func() {
			inst := selectedInst.Get()
			if inst == "" {
				errMsg.Set(tr().HomeNewPickOnline())
				return
			}
			machine := selectedMachine.Get()
			p := newSessionRunParams(selectedTpl.Get(), cwd.Get(), name.Get(), prompt.Get(), machine)
			cwdOpen.Set(false)
			submitting.Set(true)
			errMsg.Set("")
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if strings.HasPrefix(p.Cwd, "~") {
					p.Cwd = expandHome(p.Cwd, completer.home(ctx, inst, machine))
				}
				key, err := a.CreateTerminal(ctx, inst, p)
				a.post(func() {
					submitting.Set(false)
					if err != nil {
						errMsg.Set(explain(err))
						return
					}
					u.showNewSession.Set(false)
					u.openSession(cx, key)
				})
			}()
		}),
	})
	return core.Presence{When: showMux.Get, Then: func(cx *core.Scope) core.Node {
		return u.muxPicker(cx, selectedInst.Get(), selectedMachine.Get(), cwd.Get(), func() { showMux.Set(false) })
	}, Else: func(*core.Scope) core.Node { return form }}
}

// newSessionRunParams builds terminal.run's parameters from the New Session form. A plain Shell sends
// neither argv nor line, so herdr-core starts that machine's own login shell (zsh with the user's
// config on macOS) rather than a bare sh.
func newSessionRunParams(tpl, cwd, name, prompt, machine string) hc.RunParams {
	p := hc.RunParams{
		Cwd:  strings.TrimSpace(cwd),
		Name: strings.TrimSpace(name),
		On:   machine,
	}
	pr := strings.TrimSpace(prompt)
	if tpl != "" && tpl != "shell" {
		p.Argv = []string{tpl}
		if pr != "" {
			p.Argv = append(p.Argv, pr)
		}
	} else if pr != "" {
		p.Line = pr
	}
	return p
}

// cwdSuggestionList renders compact directory rows under the working-directory field.
func cwdSuggestionList(cx *core.Scope, a *App, rows func() []cwdSuggestion, pick func(string)) core.Node {
	return core.View{
		TestID: "cwd-suggestions",
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				Background:   pal.SurfaceRaised,
				CornerRadius: Tokens.RadiusCtrl,
				BorderColor:  pal.Border,
				BorderWidth:  1,
				Padding:      core.Symmetric(Tokens.Space1, core.Points(0)),
				Overflow:     core.Hidden,
			}
		},
		Children: []core.Node{
			core.Each(rows,
				func(r cwdSuggestion) string { return r.Value },
				func(cx *core.Scope, item func() cwdSuggestion, _ func() int) core.Node {
					r0 := item()
					icon := iconFolder
					if r0.Recent {
						icon = iconFolderClock
					}
					return core.View{
						TestID: "cwd-suggest-" + r0.Value,
						Role:   core.RoleButton,
						Label:  r0.Value,
						OnPress: func(core.PressEvent) {
							playSelectionHaptic(cx)
							pick(item().Value)
						},
						Style: core.Style{
							Direction:  core.Row,
							AlignItems: core.AlignCenter,
							MinHeight:  core.Pt(36),
							Padding:    core.Symmetric(core.Points(0), core.Points(12)),
							Gap:        Tokens.Space2,
						},
						Children: []core.Node{
							core.Icon{
								SVG: icon,
								StyleFunc: func() core.Style {
									return core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink, Color: a.paletteOf(cx).TextMuted}
								},
							},
							core.Text{
								MaxLines:      1,
								Content:       r0.Value,
								EllipsizeMode: core.EllipsizeHead,
								StyleFunc: func() core.Style {
									return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Color: a.paletteOf(cx).Text, FontSize: Tokens.FontMonoMeta, FontFamily: core.FontMonospace}
								},
							},
							core.Show{
								When: func() bool { return item().Recent },
								Then: func(cx *core.Scope) core.Node {
									return core.Text{
										Content: tr().HomeNewRecent(),
										StyleFunc: func() core.Style {
											return core.Style{FlexShrink: core.NoShrink, Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontSection}
										},
									}
								},
							},
						},
					}
				},
			),
		},
	}
}

// templateChipLabel names a launch template the way the rest of the app names its agent:
// a template called exactly "claude" or "codex" reads Claude or Codex beside Shell. Any other
// name is the user's own and shows as they wrote it.
func templateChipLabel(name string) string {
	if label := harnessDisplayName(name); label != "" {
		return label
	}
	return name
}
