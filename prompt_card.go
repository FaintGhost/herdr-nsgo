package main

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// ChatInteractivePromptCard renders the full-featured multi-option permission card (perm-stack)
// or interactive AskUserQuestion / Review card (q-inline-card) anchored at the bottom of Chat View.
// A question card shows the transcript's pending question, tied to the dialog on screen. When no
// card can be built (offline/unrecognized/auth), it degrades safely to InlineApprovalCard.
func ChatInteractivePromptCard(
	cx *core.Scope,
	a *App,
	itemFn func() AggregatedTerminal,
	chatCtrl *ChatSessionController,
	onOpenVT func(),
) core.Node {
	busy := core.NewSignal(cx, false)
	checkedSig := core.NewSignalFunc(cx, map[int]bool{}, nil)
	otherDraft := core.NewSignal(cx, "")
	expandedOtherIdx := core.NewSignal(cx, -1)
	lastFP := ""

	// Read the screen of this session while it is blocked.
	cx.Effect(func() {
		it := itemFn()
		if it.Terminal.StateWord() == "blocked" {
			a.InspectPrompt(it.Key, it.Terminal, false)
		} else if it.Key != (TermKey{}) {
			a.ClearPromptCache(it.Key)
		}
	})

	// card is the latest screen read seen through the transcript: its pending question as the
	// dialog stands, or else the permission dialog on screen.
	card := core.NewMemoFunc(cx, func() promptCardState {
		var pq *PendingQuestion
		if chatCtrl != nil {
			if q, ok := chatCtrl.PendingQuestionTool(); ok {
				pq = &q
			}
		}
		it := itemFn()
		p, ok, loading := a.CachedPrompt(it.Key, it.Terminal, pq)
		if !ok && !loading && askBlocked(it.Terminal) {
			loading = a.AskSettling(it.Key)
		}
		if ok && p.Status != nil && chatCtrl != nil {
			// The transcript holds the whole command when Claude Code's report shortened it.
			if full := pendingToolTarget(chatCtrl.Items(), *p.Status); full != "" {
				p.Detail = full
			}
		}
		return promptCardState{prompt: p, ok: ok, loading: loading, asking: pq != nil}
	}, func(x, y promptCardState) bool { return reflect.DeepEqual(x, y) })
	promptFn := func() InteractivePrompt { return card.Get().prompt }

	// A question needs the transcript's copy of it before it has a card. Claude Code reports
	// the question as soon as it asks, so look at the transcript again on each screen read
	// rather than wait for the next timed look.
	cx.Effect(func() {
		st := card.Get()
		if a.promptRev != nil {
			_ = a.promptRev.Get() // each screen read
		}
		if st.ok || st.asking || chatCtrl == nil {
			return
		}
		if askBlocked(itemFn().Terminal) {
			chatCtrl.RefreshAsync()
		}
	})

	// Synchronize local multi-select checkboxes and clear inline draft whenever the remote screen fingerprint changes.
	cx.Effect(func() {
		st := card.Get()
		p, ok := st.prompt, st.ok
		if !ok {
			if lastFP != "" {
				lastFP = ""
				checkedSig.Set(map[int]bool{})
				otherDraft.Set("")
				expandedOtherIdx.Set(-1)
			}
			return
		}
		if p.Fingerprint != lastFP {
			lastFP = p.Fingerprint
			next := make(map[int]bool, len(p.Options))
			for _, o := range p.Options {
				if o.Checked {
					next[o.Index] = true
				}
			}
			checkedSig.Set(next)
			otherDraft.Set("")
			expandedOtherIdx.Set(-1)
		}
	})

	return core.Show{
		When: func() bool {
			st := card.Get()
			return st.ok || st.loading
		},
		Then: func(cx *core.Scope) core.Node {
			return core.Show{
				When: func() bool { return card.Get().ok },
				Then: func(cx *core.Scope) core.Node {
					it0 := itemFn()
					keyStr := it0.Key.String()
					return core.View{
						TestID: "chat-prompt-card-" + keyStr,
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							p := promptFn()
							bc := pal.WarnSoft
							if p.Kind() != PromptKindPermission {
								bc = pal.Border
							}
							return core.Style{
								Background:   pal.Surface,
								CornerRadius: Tokens.RadiusCard,
								BorderWidth:  1,
								BorderColor:  bc,
								Padding:      core.All(core.Points(13)),
								Gap:          core.Points(10),
							}
						},
						Children: []core.Node{
							// Header row: icon + title + live badge / tabs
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
											Gap:        core.Points(6),
											FlexGrow:   1,
											FlexShrink: core.Shrink(1),
											MinWidth:   core.Pt(0),
										},
										Children: []core.Node{
											HarnessBrandIcon(cx, a, func() hc.Terminal { return itemFn().Terminal }, "", 15),
											core.Text{
												MaxLines: 1,
												ContentFunc: func() string {
													p := promptFn()
													switch p.Kind() {
													case PromptKindReview:
														return tr().AgentPromptReviewTitle()
													case PromptKindQuestion:
														if h := harnessDisplayName(p.Harness); h != "" {
															return tr().AgentPromptAsks(h)
														}
														return tr().AgentPromptAwaitingAnswer()
													default:
														if strings.TrimSpace(p.Title) != "" {
															return p.Title
														}
														return tr().AgentPromptPermissionTitle()
													}
												},
												StyleFunc: func() core.Style {
													return core.Style{
														FlexShrink: core.Shrink(1),
														MinWidth:   core.Pt(0),
														Color:      a.paletteOf(cx).Text,
														FontSize:   core.Points(14),
														FontWeight: core.FontWeightSemibold,
													}
												},
											},
											core.View{
												StyleFunc: func() core.Style {
													return core.Style{
														FlexShrink:   core.NoShrink,
														Padding:      core.Symmetric(core.Points(2), core.Points(7)),
														CornerRadius: Tokens.RadiusPill,
														Background:   a.paletteOf(cx).RunningSoft,
													}
												},
												Children: []core.Node{
													core.Text{
														MaxLines: 1,
														ContentFunc: func() string {
															p := promptFn()
															if p.Kind() == PromptKindQuestion {
																if p.MultiSelect {
																	return tr().AgentPromptMulti()
																}
																return tr().AgentPromptSingle()
															}
															if p.Kind() == PromptKindReview {
																return tr().AgentPromptReviewBadge()
															}
															return tr().AgentPromptLiveOptions(len(p.Options))
														},
														StyleFunc: func() core.Style {
															return core.Style{
																Color:      a.paletteOf(cx).Running,
																FontSize:   core.Points(11),
																FontFamily: core.FontMonospace,
																FontWeight: core.FontWeightMedium,
															}
														},
													},
												},
											},
										},
									},
									core.Show{
										When: func() bool { return promptFn().Kind() == PromptKindPermission },
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												StyleFunc: func() core.Style {
													return core.Style{
														FlexShrink:   core.NoShrink,
														Padding:      core.Symmetric(core.Points(2), core.Points(8)),
														CornerRadius: Tokens.RadiusPill,
														Background:   a.paletteOf(cx).WarnSoft,
													}
												},
												Children: []core.Node{
													core.Text{
														Content: tr().AgentPromptPending(),
														StyleFunc: func() core.Style {
															return core.Style{
																Color:      a.paletteOf(cx).Warn,
																FontSize:   core.Points(11),
																FontWeight: core.FontWeightSemibold,
															}
														},
													},
												},
											}
										},
									},
								},
							},
							// Multi-question tab strip (when present): where the dialog stands, for reading only.
							core.Show{
								When: func() bool { return len(promptFn().Tabs) >= 2 },
								Then: func(cx *core.Scope) core.Node {
									return core.Scroll{
										Horizontal:    true,
										HideIndicator: true,
										Children: []core.Node{
											core.View{
												Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(6)},
												Children: []core.Node{
													core.Each(
														func() []string { return promptFn().Tabs },
														func(lbl string) string { return lbl },
														func(cx *core.Scope, tabFn func() string, idxFn func() int) core.Node {
															return core.View{
																TestID: fmt.Sprintf("prompt-tab-%s-%d", keyStr, idxFn()),
																StyleFunc: func() core.Style {
																	pal := a.paletteOf(cx)
																	bg := pal.SurfaceRaised
																	if idxFn() == promptFn().ActiveTab {
																		bg = pal.Accent
																	}
																	return core.Style{
																		Padding:      core.Symmetric(core.Points(3), core.Points(9)),
																		CornerRadius: Tokens.RadiusPill,
																		Background:   bg,
																	}
																},
																Children: []core.Node{
																	core.Text{
																		ContentFunc: tabFn,
																		StyleFunc: func() core.Style {
																			pal := a.paletteOf(cx)
																			fg := pal.TextMuted
																			if idxFn() == promptFn().ActiveTab {
																				fg = pal.AccentFg
																			}
																			return core.Style{
																				Color:      fg,
																				FontSize:   core.Points(11.5),
																				FontWeight: core.FontWeightMedium,
																			}
																		},
																	},
																},
															}
														},
													),
												},
											},
										},
									}
								},
							},
							// Question headline (for Question kind)
							core.Show{
								When: func() bool {
									p := promptFn()
									return p.Kind() == PromptKindQuestion && strings.TrimSpace(p.Title) != ""
								},
								Then: func(cx *core.Scope) core.Node {
									return core.Text{
										ContentFunc: func() string { return promptFn().Title },
										StyleFunc: func() core.Style {
											return core.Style{
												Color:      a.paletteOf(cx).Text,
												FontSize:   core.Points(14),
												FontWeight: core.FontWeightSemibold,
											}
										},
									}
								},
							},
							// Monospace command / review detail preview
							core.Show{
								When: func() bool {
									p := promptFn()
									if strings.TrimSpace(p.Detail) != "" {
										return true
									}
									return p.Kind() == PromptKindPermission && strings.TrimSpace(firstLine(itemFn().Terminal.Status, itemFn().Terminal)) != ""
								},
								Then: func(cx *core.Scope) core.Node {
									return core.View{
										StyleFunc: func() core.Style {
											pal := a.paletteOf(cx)
											return core.Style{
												Background:   pal.Bg,
												CornerRadius: core.Points(8),
												BorderWidth:  1,
												BorderColor:  pal.Separator,
												Padding:      core.Symmetric(Tokens.Space2, core.Points(10)),
											}
										},
										Children: []core.Node{
											core.Text{
												MaxLines: 4,
												ContentFunc: func() string {
													p := promptFn()
													if strings.TrimSpace(p.Detail) != "" {
														return p.Detail
													}
													it := itemFn()
													return firstLine(it.Terminal.Status, it.Terminal)
												},
												StyleFunc: func() core.Style {
													return core.Style{
														Color:      a.paletteOf(cx).TextSecondary,
														FontSize:   Tokens.FontMonoMeta,
														FontFamily: core.FontMonospace,
													}
												},
											},
										},
									}
								},
							},
							// Vertical numbered / checkbox option rows + inline Other input
							renderPromptOptionList(cx, a, "", keyStr, promptFn, itemFn, busy, checkedSig, otherDraft, expandedOtherIdx),
							// Multi-select footer action bar
							core.Show{
								When: func() bool {
									p := promptFn()
									return p.Kind() == PromptKindQuestion && p.MultiSelect
								},
								Then: func(cx *core.Scope) core.Node {
									return core.View{
										Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space2},
										Children: []core.Node{
											base.Button{
												TestID:    "prompt-multi-submit-" + keyStr,
												LabelFunc: func() string { return multiSubmitLabel(promptFn(), 0) },
												OnPress: func(core.PressEvent) {
													if busy.Get() {
														return
													}
													playSelectionHaptic(cx)
													var selected []int
													for idx, on := range checkedSig.Get() {
														if on {
															selected = append(selected, idx)
														}
													}
													sort.Ints(selected)
													busy.Set(true)
													a.SubmitPromptChoice(itemFn().Key, PromptSubmitRequest{
														Expected:        promptFn(),
														SelectedIndices: selected,
														RequireBlocked:  itemFn().Terminal.StateWord() == "blocked",
													}, func(error) { busy.Set(false) })
												},
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													return core.Style{
														FlexGrow:       1,
														Height:         core.Pt(38),
														Padding:        core.Symmetric(0, Tokens.Space3),
														CornerRadius:   Tokens.RadiusCtrl,
														Background:     pal.Accent,
														AlignItems:     core.AlignCenter,
														JustifyContent: core.JustifyCenter,
													}
												},
												Children: []core.Node{
													core.Text{
														ContentFunc: func() string {
															n := 0
															for _, on := range checkedSig.Get() {
																if on {
																	n++
																}
															}
															return multiSubmitLabel(promptFn(), n)
														},
														StyleFunc: func() core.Style {
															return core.Style{
																Color:      a.paletteOf(cx).AccentFg,
																FontSize:   core.Points(13.5),
																FontWeight: core.FontWeightSemibold,
															}
														},
													},
												},
											},
										},
									}
								},
							},
							// Card footer: verification note / spinner + 1-tap Refresh & Terminal link
							core.View{
								Style: core.Style{
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifySpaceBetween,
									Gap:            Tokens.Space2,
									Padding:        core.Edges{Top: core.Points(2)},
								},
								Children: []core.Node{
									core.View{
										Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(6), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
										Children: []core.Node{
											core.Show{
												When: busy.Get,
												Then: func(cx *core.Scope) core.Node {
													return ui.Spinner{Size: 12, Variant: ui.SpinnerSpokes, Label: tr().AgentPromptSubmitting(), Tint: func() core.Color { return a.paletteOf(cx).Running }}
												},
											},
											core.Text{
												MaxLines: 1,
												ContentFunc: func() string {
													if busy.Get() {
														return tr().AgentPromptVerifying()
													}
													return tr().AgentPromptAutoVerify()
												},
												StyleFunc: func() core.Style {
													return core.Style{
														Color:    a.paletteOf(cx).TextMuted,
														FontSize: core.Points(11.5),
													}
												},
											},
										},
									},
									core.View{
										Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space2, FlexShrink: core.NoShrink},
										Children: []core.Node{
											base.Button{
												TestID: "chat-prompt-refresh",
												Label:  tr().AgentPromptRefreshOptions(),
												OnPress: func(core.PressEvent) {
													playSelectionHaptic(cx)
													a.InspectPrompt(itemFn().Key, itemFn().Terminal, true)
												},
												Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(4), Padding: core.Symmetric(core.Points(2), core.Points(4))},
												Children: []core.Node{
													ui.Icon(lucide.RefreshCw, 12, func() core.Color { return a.paletteOf(cx).TextMuted }),
													core.Text{
														Content: tr().AgentRefresh(),
														StyleFunc: func() core.Style {
															return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: core.Points(12)}
														},
													},
												},
											},
											base.Button{
												TestID: "chat-prompt-open-vt",
												Label:  tr().AgentOpenTerminal(),
												OnPress: func(core.PressEvent) {
													playSelectionHaptic(cx)
													if onOpenVT != nil {
														onOpenVT()
													}
												},
												Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(4), Padding: core.Symmetric(core.Points(2), core.Points(4))},
												Children: []core.Node{
													ui.Icon(lucide.Terminal, 12, func() core.Color { return a.paletteOf(cx).TextSecondary }),
													core.Text{
														Content: tr().AgentOpenTerminal(),
														StyleFunc: func() core.Style {
															return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: core.Points(12), FontWeight: core.FontWeightMedium}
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
				},
				Else: func(cx *core.Scope) core.Node {
					// Initial live terminal.read in flight: quiet loading state + safe Terminal fallback.
					return core.View{
						TestID: "chat-prompt-loading-" + itemFn().Key.String(),
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							return core.Style{
								Direction:      core.Row,
								AlignItems:     core.AlignCenter,
								JustifyContent: core.JustifySpaceBetween,
								Gap:            Tokens.Space2,
								Background:     pal.Surface,
								CornerRadius:   Tokens.RadiusCard,
								BorderWidth:    1,
								BorderColor:    pal.WarnSoft,
								Padding:        core.Symmetric(core.Points(12), core.Points(14)),
							}
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space2},
								Children: []core.Node{
									ui.Spinner{Size: 14, Variant: ui.SpinnerSpokes, Label: tr().AgentPromptReadingOptions(), Tint: func() core.Color { return a.paletteOf(cx).Warn }},
									core.Text{
										Content: tr().AgentPromptReadingOptionsLong(),
										StyleFunc: func() core.Style {
											return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption}
										},
									},
								},
							},
							base.Button{
								TestID: "chat-prompt-loading-vt",
								Label:  tr().AgentOpenTerminal(),
								OnPress: func(core.PressEvent) {
									if onOpenVT != nil {
										onOpenVT()
									}
								},
								Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(4)},
								Children: []core.Node{
									ui.Icon(lucide.Terminal, 13, func() core.Color { return a.paletteOf(cx).TextSecondary }),
									core.Text{
										Content: tr().AgentOpenTerminal(),
										StyleFunc: func() core.Style {
											return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightMedium}
										},
									},
								},
							},
						},
					}
				},
			}
		},
		Else: func(cx *core.Scope) core.Node {
			// When a live check already completed and failed to parse (or JSONL-triggered Pi question),
			// strictly degrade to safe "进入终端处理" + "重试读取" (zero blind Allow/Deny buttons).
			return core.Show{
				When: func() bool {
					return a.PromptInspectChecked(itemFn().Key) || card.Get().asking
				},
				Then: func(cx *core.Scope) core.Node {
					keyStr := itemFn().Key.String()
					return core.View{
						TestID: "chat-prompt-fallback-" + keyStr,
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							return core.Style{
								Background:   pal.Surface,
								CornerRadius: Tokens.RadiusCard,
								BorderWidth:  1,
								BorderColor:  pal.WarnSoft,
								Padding:      core.All(core.Points(13)),
								Gap:          core.Points(10),
							}
						},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string {
									it := itemFn()
									if line := firstLine(it.Terminal.Status, it.Terminal); line != "" {
										return line
									}
									return tr().AgentPromptUnparsed()
								},
								StyleFunc: func() core.Style {
									return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption}
								},
							},
							core.View{
								Style: core.Style{Direction: core.Row, Gap: Tokens.Space2},
								Children: []core.Node{
									base.Button{
										TestID: "chat-prompt-retry-" + keyStr,
										Label:  tr().AgentPromptRetryRead(),
										OnPress: func(core.PressEvent) {
											playSelectionHaptic(cx)
											a.InspectPrompt(itemFn().Key, itemFn().Terminal, true)
										},
										StyleFunc: func() core.Style {
											pal := a.paletteOf(cx)
											return core.Style{
												FlexGrow:       1,
												Height:         core.Pt(36),
												CornerRadius:   Tokens.RadiusCtrl,
												Background:     pal.SurfaceRaised,
												BorderWidth:    1,
												BorderColor:    pal.Border,
												AlignItems:     core.AlignCenter,
												JustifyContent: core.JustifyCenter,
											}
										},
										Children: []core.Node{
											core.Text{
												Content: tr().AgentPromptRetryRead(),
												StyleFunc: func() core.Style {
													return core.Style{Color: a.paletteOf(cx).Text, FontSize: core.Points(13), FontWeight: core.FontWeightMedium}
												},
											},
										},
									},
									base.Button{
										TestID: "attention-open-" + keyStr,
										Label:  tr().AgentPromptHandleInTerminal(),
										OnPress: func(core.PressEvent) {
											playSelectionHaptic(cx)
											if onOpenVT != nil {
												onOpenVT()
											}
										},
										StyleFunc: func() core.Style {
											pal := a.paletteOf(cx)
											return core.Style{
												FlexGrow:       1,
												Height:         core.Pt(36),
												CornerRadius:   Tokens.RadiusCtrl,
												Background:     pal.Accent,
												AlignItems:     core.AlignCenter,
												JustifyContent: core.JustifyCenter,
											}
										},
										Children: []core.Node{
											core.Text{
												Content: tr().AgentPromptHandleInTerminal(),
												StyleFunc: func() core.Style {
													return core.Style{Color: a.paletteOf(cx).AccentFg, FontSize: core.Points(13), FontWeight: core.FontWeightMedium}
												},
											},
										},
									},
								},
							},
						},
					}
				},
				Else: func(cx *core.Scope) core.Node {
					return InlineApprovalCard(cx, a, itemFn, func(TermKey) {
						if onOpenVT != nil {
							onOpenVT()
						}
					}, true)
				},
			}
		},
	}
}

// promptCardState is what the chat view's prompt card shows: the card, whether a screen read is in
// flight, and whether the transcript has a pending question.
type promptCardState struct {
	prompt      InteractivePrompt
	ok, loading bool
	asking      bool
}

// multiSubmitLabel names the multiSelect button: it moves to the next question, or after the last
// one submits the n options ticked.
func multiSubmitLabel(p InteractivePrompt, n int) string {
	switch {
	case p.ActiveTab < len(p.Tabs)-1:
		return tr().AgentPromptNextQuestion()
	case n > 0:
		return tr().AgentPromptSubmitN(n)
	default:
		return tr().AgentPromptSubmit()
	}
}

func harnessDisplayName(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "claude":
		return "Claude"
	case "antigravity":
		return "Antigravity"
	case "codex":
		return "Codex"
	case "pi":
		return "Pi"
	case "omp":
		return "OMP"
	default:
		return ""
	}
}

// renderPromptOptionList renders the vertical compact option stack shared by Chat Full cards
// and expanded Home/Inbox cards.
func renderPromptOptionList(
	cx *core.Scope,
	a *App,
	idPrefix string,
	keyStr string,
	promptFn func() InteractivePrompt,
	itemFn func() AggregatedTerminal,
	busy *core.Signal[bool],
	checkedSig *core.Signal[map[int]bool],
	otherDraft *core.Signal[string],
	expandedOtherIdx *core.Signal[int],
) core.Node {
	return core.View{
		Style: core.Style{Gap: core.Points(6)},
		Children: []core.Node{
			core.Each(
				func() []PromptOption { return promptFn().Options },
				func(o PromptOption) string { return fmt.Sprintf("%d:%s", o.Index, o.Label) },
				func(cx *core.Scope, optFn func() PromptOption, _ func() int) core.Node {
					opt0 := optFn()
					optIdx := opt0.Index
					p0 := promptFn()

					// In Question mode, render the NeedsText ("Other" / "Type something.") row directly as an inline input!
					if opt0.NeedsText && p0.Kind() == PromptKindQuestion {
						return renderInlineOtherInputRow(cx, a, idPrefix, keyStr, opt0, promptFn, itemFn, busy, otherDraft)
					}

					isChecked := func() bool {
						return checkedSig != nil && checkedSig.Get()[optIdx]
					}
					rowNode := base.Button{
						TestID: fmt.Sprintf("%sprompt-opt-%s-%d", idPrefix, keyStr, optIdx),
						Label:  opt0.Label,
						OnPress: func(core.PressEvent) {
							if busy.Get() {
								return
							}
							playSelectionHaptic(cx)
							p := promptFn()
							opt := optFn()
							if p.Kind() == PromptKindQuestion && p.MultiSelect {
								cur := checkedSig.Get()
								next := make(map[int]bool, len(cur)+1)
								for k, v := range cur {
									next[k] = v
								}
								next[opt.Index] = !next[opt.Index]
								checkedSig.Set(next)
								return
							}
							if opt.NeedsText {
								animateSpringLayout(cx)
								if expandedOtherIdx.Get() == opt.Index {
									expandedOtherIdx.Set(-1)
								} else {
									expandedOtherIdx.Set(opt.Index)
								}
								return
							}
							busy.Set(true)
							a.SubmitPromptChoice(itemFn().Key, PromptSubmitRequest{
								Expected:       p,
								OptionIndex:    opt.Index,
								RequireBlocked: itemFn().Terminal.StateWord() == "blocked",
							}, func(error) { busy.Set(false) })
						},
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							p := promptFn()
							opt := optFn()
							bg := pal.SurfaceRaised
							bc := pal.Border
							bw := core.Points(1)
							if p.Kind() == PromptKindQuestion && p.MultiSelect && isChecked() {
								bg = pal.RunningSoft
								bc = pal.Running
							} else {
								switch opt.Tone {
								case TonePrimary:
									bg = pal.Accent
									bc = pal.Accent
								case ToneDanger:
									bg = pal.DangerSoft
									bc = core.Transparent
									bw = 0
								}
							}
							return core.Style{
								Direction:    core.Row,
								AlignItems:   core.AlignCenter,
								Gap:          core.Points(10),
								MinHeight:    core.Pt(40),
								Padding:      core.Symmetric(core.Points(8), core.Points(11)),
								CornerRadius: Tokens.RadiusCtrl,
								Background:   bg,
								BorderWidth:  bw,
								BorderColor:  bc,
							}
						},
						Children: []core.Node{
							core.Show{
								When: func() bool {
									p := promptFn()
									return p.Kind() == PromptKindQuestion && p.MultiSelect
								},
								Then: func(cx *core.Scope) core.Node {
									return core.Show{
										When: isChecked,
										Then: func(cx *core.Scope) core.Node {
											return ui.Icon(lucide.SquareCheck, 16, func() core.Color { return a.paletteOf(cx).Running })
										},
										Else: func(cx *core.Scope) core.Node {
											return ui.Icon(lucide.Square, 16, func() core.Color { return a.paletteOf(cx).TextMuted })
										},
									}
								},
								Else: func(cx *core.Scope) core.Node {
									return core.Show{
										When: func() bool { return optFn().KeyHint != "" },
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													opt := optFn()
													bg := pal.Bg
													bc := pal.Border
													bw := core.Points(1)
													if opt.Tone == TonePrimary {
														bg = pal.AccentHover
														bc = core.Transparent
														bw = 0
													} else if opt.Tone == ToneDanger {
														bg = core.Transparent
														bc = pal.Danger
													}
													return core.Style{
														Width:          core.Pt(20),
														Height:         core.Pt(20),
														FlexShrink:     core.NoShrink,
														CornerRadius:   core.Points(5),
														Background:     bg,
														BorderWidth:    bw,
														BorderColor:    bc,
														AlignItems:     core.AlignCenter,
														JustifyContent: core.JustifyCenter,
													}
												},
												Children: []core.Node{
													core.Text{
														ContentFunc: func() string { return optFn().KeyHint },
														StyleFunc: func() core.Style {
															pal := a.paletteOf(cx)
															fg := pal.TextMuted
															switch optFn().Tone {
															case TonePrimary:
																fg = pal.AccentFg
															case ToneDanger:
																fg = pal.Danger
															}
															return core.Style{
																Color:      fg,
																FontSize:   core.Points(11),
																FontFamily: core.FontMonospace,
																FontWeight: core.FontWeightSemibold,
															}
														},
													},
												},
											}
										},
									}
								},
							},
							core.View{
								Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: core.Points(2)},
								Children: []core.Node{
									core.Text{
										ContentFunc: func() string { return optFn().Label },
										StyleFunc: func() core.Style {
											pal := a.paletteOf(cx)
											fg := pal.Text
											switch optFn().Tone {
											case TonePrimary:
												fg = pal.AccentFg
											case ToneDanger:
												fg = pal.Danger
											}
											return core.Style{
												Color:      fg,
												FontSize:   core.Points(13.5),
												FontWeight: core.FontWeightMedium,
											}
										},
									},
									core.Show{
										When: func() bool { return strings.TrimSpace(optFn().Description) != "" },
										Then: func(cx *core.Scope) core.Node {
											return core.Text{
												ContentFunc: func() string { return optFn().Description },
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													fg := pal.TextMuted
													if optFn().Tone == TonePrimary {
														fg = pal.AccentFg
													}
													return core.Style{
														Color:    fg,
														FontSize: core.Points(11.5),
													}
												},
											}
										},
									},
								},
							},
						},
					}

					// For Permission NeedsText options (e.g. Claude option 3), expand inline custom input below the tapped row.
					if opt0.NeedsText {
						return core.View{
							Style: core.Style{Gap: core.Points(6)},
							Children: []core.Node{
								rowNode,
								core.Show{
									When: func() bool { return expandedOtherIdx.Get() == optIdx },
									Then: func(cx *core.Scope) core.Node {
										return renderInlineOtherInputRow(cx, a, idPrefix, keyStr, opt0, promptFn, itemFn, busy, otherDraft)
									},
								},
							},
						}
					}
					return rowNode
				},
			),
		},
	}
}

func renderInlineOtherInputRow(
	cx *core.Scope,
	a *App,
	idPrefix string,
	keyStr string,
	opt PromptOption,
	promptFn func() InteractivePrompt,
	itemFn func() AggregatedTerminal,
	busy *core.Signal[bool],
	otherDraft *core.Signal[string],
) core.Node {
	submitCustom := func() {
		if busy.Get() {
			return
		}
		p := promptFn()
		txt := strings.TrimSpace(otherDraft.Get())
		if txt == "" && opt.Tone != ToneDanger {
			a.notifyToastWithKind(tr().AgentPromptEnterText(), toastWarn)
			return
		}
		playSelectionHaptic(cx)
		busy.Set(true)
		req := PromptSubmitRequest{
			Expected:       p,
			OptionIndex:    opt.Index,
			CustomText:     txt,
			RequireBlocked: itemFn().Terminal.StateWord() == "blocked",
		}
		a.SubmitPromptChoice(itemFn().Key, req, func(err error) {
			busy.Set(false)
			if err == nil {
				otherDraft.Set("")
			}
		})
	}

	placeholder := tr().AgentPromptOtherPlaceholder()
	if opt.Tone == ToneDanger {
		placeholder = tr().AgentPromptDenyPlaceholder()
	}

	return core.View{
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				Direction:    core.Row,
				AlignItems:   core.AlignCenter,
				Gap:          core.Points(6),
				Background:   pal.Bg,
				BorderWidth:  1,
				BorderColor:  pal.Border,
				CornerRadius: Tokens.RadiusCtrl,
				Padding:      core.Edges{Top: core.Points(4), Right: core.Points(6), Bottom: core.Points(4), Left: core.Points(10)},
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				Children: []core.Node{
					ui.Input{
						TestID:      idPrefix + "prompt-other-input-" + keyStr,
						Placeholder: placeholder,
						Value:       otherDraft.Get,
						OnChange:    otherDraft.Set,
						OnSubmit:    func(string) { submitCustom() },
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							return core.Style{
								Width:      core.Pct(100),
								MinHeight:  core.Pt(30),
								Background: core.Transparent,
								Color:      pal.Text,
								FontSize:   core.Points(13),
							}
						},
					},
				},
			},
			base.Button{
				TestID:  idPrefix + "prompt-other-submit-" + keyStr,
				Label:   tr().AgentSend(),
				OnPress: func(core.PressEvent) { submitCustom() },
				StyleFunc: func() core.Style {
					pal := a.paletteOf(cx)
					bg := pal.Accent
					if opt.Tone == ToneDanger && strings.TrimSpace(otherDraft.Get()) == "" {
						bg = pal.DangerSoft
					}
					return core.Style{
						FlexShrink:     core.NoShrink,
						Height:         core.Pt(28),
						Padding:        core.Symmetric(0, core.Points(11)),
						CornerRadius:   core.Points(7),
						Background:     bg,
						AlignItems:     core.AlignCenter,
						JustifyContent: core.JustifyCenter,
					}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if opt.Tone == ToneDanger && strings.TrimSpace(otherDraft.Get()) == "" {
								return tr().AgentDeny()
							}
							return tr().AgentSend()

						},
						StyleFunc: func() core.Style {
							pal := a.paletteOf(cx)
							fg := pal.AccentFg
							if opt.Tone == ToneDanger && strings.TrimSpace(otherDraft.Get()) == "" {
								fg = pal.Danger
							}
							return core.Style{
								Color:      fg,
								FontSize:   core.Points(12),
								FontWeight: core.FontWeightSemibold,
							}
						},
					},
				},
			},
		},
	}
}
