package main

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/base/dragdrop"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// homeScreen renders the Quiet Studio attention-priority Home tab:
// borderless top header, pill host filters directly on Bg, and grouped inset cards
// ("需要你" inline approvals -> "运行中" -> collapsible "就绪与空闲" -> subtle "已结束"),
// with active-time (newest/oldest) sorting and long-press drag-to-reorder.
func (u *uiController) homeScreen(cx *core.Scope, wide bool) core.Node {
	a := u.app
	showSearch := core.NewSignal(cx, a.searchQuery.GetUntracked() != "")
	showSortSheet := core.NewSignal(cx, false)
	draggingKey := core.NewSignal(cx, "")
	dropTargetKey := core.NewSignal(cx, "")
	dropTargetAfter := core.NewSignal(cx, false)

	searching := func() bool { return strings.TrimSpace(a.searchQuery.Get()) != "" }
	// Search opens matching sections and children without changing the reader's normal layout.
	expandedGroups := core.NewSignalFunc(cx, map[string]bool{}, nil)
	searchGroups := core.NewSignalFunc(cx, map[string]bool{}, nil)
	setQuery := func(q string) {
		a.searchQuery.Set(q)
		searchGroups.Set(map[string]bool{})
	}
	toggleSearch := func() {
		animateSpringLayout(cx)
		if showSearch.Get() {
			setQuery("")
		}
		showSearch.Set(!showSearch.Get())
	}
	groupState := func() *core.Signal[map[string]bool] {
		if searching() {
			return searchGroups
		}
		return expandedGroups
	}
	expanded := func(key string, defaultOpen bool) bool {
		if open, ok := groupState().Get()[key]; ok {
			return open
		}
		return searching() || defaultOpen
	}
	toggleGroup := func(key string, open bool) {
		animateSpringLayout(cx)
		playSelectionHaptic(cx)
		state := groupState()
		next := maps.Clone(state.Get())
		next[key] = !open
		state.Set(next)
	}
	showIdle := func() bool { return expanded("idle", true) }
	showFinished := func() bool { return expanded("finished", false) }

	activeAllCount := func() int {
		active, _ := GroupSessions(a.aggTerms.Get())
		return len(active)
	}

	countForInstance := func(instID string) int {
		active, _ := GroupSessions(a.aggTerms.Get())
		n := 0
		for _, g := range active {
			if g.Primary.Key.InstanceID == instID {
				n++
			}
		}
		return n
	}

	// Section titles, rows and empty states share one filter and sort per update.
	filtered := core.NewMemoFunc(cx, a.FilteredTerminals, nil).Get
	type buckets struct {
		working, rest []SessionGroup
		finished      []AggregatedTerminal
	}
	grouped := core.NewMemoFunc(cx, func() buckets {
		var working, rest []SessionGroup
		active, fin := GroupSessions(filtered())
		mode := a.SessionSort()
		order := a.ManualSessionOrder()
		live := a.LiveActiveMap()
		if mode == SortManual {
			return buckets{working: SortSessionGroups(active, mode, order, live), finished: fin}
		}
		for _, g := range active {
			// A session waiting on you already has its card under 需要你: a second row for it
			// would list it as ready and idle. One with sub-sessions keeps its row, which holds them.
			if g.Primary.Terminal.NeedsYou() && len(g.Children) == 0 {
				continue
			}
			isWorking := g.Primary.Terminal.StateWord() == "working" || g.ActiveChildren > 0
			if isWorking {
				working = append(working, g)
			} else {
				rest = append(rest, g)
			}
		}
		working = SortSessionGroups(working, mode, order, live)
		rest = SortSessionGroups(rest, mode, order, live)
		return buckets{working: working, rest: rest, finished: fin}
	}, nil).Get
	needsYouShown := func() bool {
		for _, it := range filtered() {
			if it.Terminal.NeedsYou() {
				return true
			}
		}
		return false
	}
	allVisibleGroupKeys := func() []string {
		w, r := grouped().working, grouped().rest
		keys := make([]string, 0, len(w)+len(r))
		for _, g := range w {
			keys = append(keys, g.Primary.CanonicalID())
		}
		for _, g := range r {
			keys = append(keys, g.Primary.CanonicalID())
		}
		return keys
	}

	renderSessionGroupItem := func(cx *core.Scope, item func() SessionGroup, idx func() int) core.Node {
		// The row follows its session across routes (relay and direct), so its key is read when used.
		rootKey := func() string { return item().Primary.CanonicalID() }
		isExpanded := func() bool {
			g := item()
			return expanded(rootKey(), g.AttentionChildren > 0)
		}

		dropIndicator := func(show func() bool) core.Node {
			return core.Show{
				When: show,
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						StyleFunc: func() core.Style {
							return core.Style{
								Height:       core.Pt(2),
								Margin:       core.Symmetric(0, Tokens.Space3),
								CornerRadius: Tokens.RadiusPill,
								Background:   a.paletteOf(cx).Running,
							}
						},
					}
				},
			}
		}

		rowContent := core.View{
			StyleFunc: func() core.Style {
				var op core.Opacity
				if draggingKey.Get() == rootKey() {
					op = core.Alpha(0.42)
				}
				return core.Style{
					Direction:  core.Row,
					AlignItems: core.AlignCenter,
					Opacity:    op,
				}
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					Children: []core.Node{
						SessionRow(cx, a, func() AggregatedTerminal { return item().Primary }, func() bool {
							return u.activeSession.Get() == item().Primary.Key
						}, func(k TermKey) {
							u.openSession(cx, k)
						}),
					},
				},
				core.Show{
					When: func() bool { return a.SessionSort() == SortManual },
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							Style: core.Style{
								Padding:    core.Edges{Right: 10, Left: 2},
								FlexShrink: core.NoShrink,
							},
							Children: []core.Node{
								core.Icon{
									SVG: iconGrip,
									StyleFunc: func() core.Style {
										return core.Style{Width: core.Pt(15), Height: core.Pt(15), Color: a.paletteOf(cx).TextMuted}
									},
								},
							},
						}
					},
				},
			},
		}

		draggableRow := dragdrop.Target{
			Accept: func(data any) bool {
				k, ok := data.(string)
				return ok && k != "" && k != rootKey()
			},
			OnEnter: func(ev dragdrop.Event) {
				dropTargetKey.Set(rootKey())
				dropTargetAfter.Set(ev.Position.Y > 30)
			},
			OnMove: func(ev dragdrop.Event) {
				if dropTargetKey.GetUntracked() != rootKey() {
					dropTargetKey.Set(rootKey())
				}
				dropTargetAfter.Set(ev.Position.Y > 30)
			},
			OnLeave: func(dragdrop.Event) {
				if dropTargetKey.GetUntracked() == rootKey() {
					dropTargetKey.Set("")
				}
			},
			OnDrop: func(ev dragdrop.Event) {
				fromKey, _ := ev.Data.(string)
				after := ev.Position.Y > 30
				dropTargetKey.Set("")
				draggingKey.Set("")
				if fromKey != "" && fromKey != rootKey() {
					animateSpringLayout(cx)
					playSelectionHaptic(cx)
					a.ReorderSession(fromKey, rootKey(), allVisibleGroupKeys(), after)
					a.notifyToastWithKind(tr().HomeSortUpdatedToast(), toastSuccess)
				}
			},
			View: core.View{
				Children: []core.Node{
					dropIndicator(func() bool { return dropTargetKey.Get() == rootKey() && !dropTargetAfter.Get() }),
					dragdrop.Source{
						Activation: dragdrop.AfterLongPress,
						Threshold:  4,
						Data:       func() any { return rootKey() },
						OnStart: func(any) {
							draggingKey.Set(rootKey())
							if cx != nil && !cx.Env().Simulated() {
								cx.PlayHaptic(core.HapticMedium)
							}
						},
						OnEnd: func(dragdrop.Result) {
							draggingKey.Set("")
							dropTargetKey.Set("")
						},
						Preview: func(any) core.Node {
							return core.View{
								StyleFunc: func() core.Style {
									pal := a.paletteOf(cx)
									return core.Style{
										Direction:    core.Row,
										AlignItems:   core.AlignCenter,
										Gap:          Tokens.Space2,
										Background:   pal.GlassSurface,
										BorderWidth:  1,
										BorderColor:  pal.GlassBorder,
										CornerRadius: Tokens.RadiusCard,
										Padding:      core.Symmetric(Tokens.Space2, Tokens.Space3),
										ShadowColor:  pal.Overlay,
										ShadowOffset: core.Point{Y: 6},
										ShadowRadius: 16,
									}
								},
								Children: []core.Node{
									HarnessBrandIcon(cx, a, func() hc.Terminal { return item().Primary.Terminal }, "", 15),
									core.Text{
										MaxLines:    1,
										ContentFunc: func() string { return item().Primary.Terminal.Label() },
										StyleFunc: func() core.Style {
											return core.Style{
												Color:      a.paletteOf(cx).Text,
												FontSize:   Tokens.FontRowTitle,
												FontWeight: core.FontWeightMedium,
											}
										},
									},
								},
							}
						},
						View: core.View{
							DelayLongPress: 280 * time.Millisecond,
							Children:       []core.Node{rowContent},
						},
					},
					dropIndicator(func() bool { return dropTargetKey.Get() == rootKey() && dropTargetAfter.Get() }),
				},
			},
		}

		return core.View{
			Children: []core.Node{
				core.Show{
					When: func() bool { return idx() > 0 },
					Then: func(cx *core.Scope) core.Node { return InsetDivider(cx, a, 34) },
				},
				draggableRow,
				// Sub-sessions disclosure row when parent spawned child terminals
				core.Show{
					When: func() bool { return len(item().Children) > 0 },
					Then: func(cx *core.Scope) core.Node {
						return core.View{
							Style: core.Style{
								Padding: core.Edges{Left: 34, Bottom: Tokens.Space2},
								Gap:     Tokens.Space1,
							},
							Children: []core.Node{
								core.View{
									TestID: "subsessions-toggle-" + rootKey(),
									Role:   core.RoleButton,
									OnPress: func(core.PressEvent) {
										toggleGroup(rootKey(), isExpanded())
									},
									StyleFunc: func() core.Style {
										return core.Style{
											Direction:  core.Row,
											AlignItems: core.AlignCenter,
											AlignSelf:  core.AlignStart,
											Gap:        core.Points(4),
											Padding:    core.Symmetric(core.Points(4), core.Points(2)),
										}
									},
									Children: []core.Node{
										core.Icon{
											SVG: iconChildTerm,
											StyleFunc: func() core.Style {
												pal := a.paletteOf(cx)
												fg := pal.TextMuted
												if item().AttentionChildren > 0 {
													fg = pal.Warn
												}
												return core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: fg}
											},
										},
										core.Text{
											ContentFunc: func() string {
												return subTerminalsSummary(item())
											},
											StyleFunc: func() core.Style {
												pal := a.paletteOf(cx)
												fg := pal.TextMuted
												if item().AttentionChildren > 0 {
													fg = pal.Warn
												}
												return core.Style{
													Color:      fg,
													FontSize:   Tokens.FontMonoMeta,
													FontWeight: core.FontWeightMedium,
												}
											},
										},
										core.Show{
											When: isExpanded,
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
									When: isExpanded,
									Then: func(cx *core.Scope) core.Node {
										return core.View{
											StyleFunc: func() core.Style {
												pal := a.paletteOf(cx)
												return core.Style{
													Borders:     core.Edges{Left: 2},
													BorderColor: pal.Separator,
													Padding:     core.Edges{Left: Tokens.Space2},
												}
											},
											Children: []core.Node{
												core.Each(
													func() []AggregatedTerminal { return item().Children },
													func(ch AggregatedTerminal) string { return ch.CanonicalID() },
													func(cx *core.Scope, chItem func() AggregatedTerminal, chIdx func() int) core.Node {
														return core.View{
															Children: []core.Node{
																core.Show{
																	When: func() bool { return chIdx() > 0 },
																	Then: func(cx *core.Scope) core.Node { return InsetDivider(cx, a, 14) },
																},
																SessionRow(cx, a, chItem, func() bool {
																	return u.activeSession.Get() == chItem().Key
																}, func(k TermKey) {
																	u.openSession(cx, k)
																}),
															},
														}
													},
												),
											},
										}
									},
								},
							},
						}
					},
				},
			},
		}
	}

	headerRight := []core.Node{
		IconTap(cx, a, "home-sort-btn", tr().HomeSortBtn(), iconSort, func() {
			playSelectionHaptic(cx)
			showSortSheet.Set(true)
		}),
		IconTap(cx, a, "home-search-btn", tr().HomeSearchSessions(), iconSearch, toggleSearch),
		IconTap(cx, a, "fab-new-session", tr().HomeNewSession(), iconPlus, func() {
			u.showNewSession.Set(true)
		}),
	}
	if !wide {
		headerRight = append(headerRight, IconTap(cx, a, "home-settings-btn", tr().HomeSettings(), iconSettings, func() {
			u.subPage.Set("settings")
		}))
	}

	bottomPad := core.Points(96)
	if wide {
		bottomPad = Tokens.Space6
	}

	rising := u.launch.take()

	return core.View{
		TestID: "screen-home",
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
			core.View{
				Style:    core.Style{Animated: homeRise(cx, rising, 0)},
				Children: []core.Node{TopHeaderSyncing(cx, a, func() string { return "herdr" }, headerRight)},
			},
			// Borderless horizontal instance filter pills directly on canvas Bg
			core.View{Style: core.Style{Animated: homeRise(cx, rising, 1)}, Children: []core.Node{core.Scroll{
				Horizontal:    true,
				NoShrink:      true,
				HideIndicator: true,
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Direction: core.Row,
							Gap:       Tokens.Space2,
							Padding:   core.Edges{Top: Tokens.Space1, Bottom: Tokens.Space2, Left: Tokens.PagePadX, Right: Tokens.PagePadX},
						},
						Children: []core.Node{
							FilterPill(cx, a, "pill-all", func() string {
								return tr().HomeFilterAll(activeAllCount())
							}, func() bool {
								return a.activeInstanceFilter.Get() == ""
							}, nil, func() {
								animateSpringLayout(cx)
								a.activeInstanceFilter.Set("")
							}),
							core.Each(
								func() []InstanceSnapshot { return a.instances.Get() },
								func(s InstanceSnapshot) string { return s.InstanceID },
								func(cx *core.Scope, item func() InstanceSnapshot, _ func() int) core.Node {
									s0 := item()
									return FilterPill(cx, a, "pill-inst-"+s0.InstanceID, func() string {
										cur := item()
										return fmt.Sprintf("%s (%d)", cur.InstanceName, countForInstance(cur.InstanceID))
									}, func() bool {
										return a.activeInstanceFilter.Get() == item().InstanceID
									}, func() bool {
										return item().Online
									}, func() {
										animateSpringLayout(cx)
										id := item().InstanceID
										if a.activeInstanceFilter.Get() == id {
											a.activeInstanceFilter.Set("")
										} else {
											a.activeInstanceFilter.Set(id)
										}
									})
								},
							),
							core.Show{
								When: func() bool { return a.SessionSort() != SortActiveNewest },
								Then: func(cx *core.Scope) core.Node {
									return FilterPill(cx, a, "home-sort-pill", func() string {
										return tr().HomeSortPill(a.SessionSort().Label())
									}, func() bool { return true }, nil, func() {
										playSelectionHaptic(cx)
										showSortSheet.Set(true)
									})
								},
							},
						},
					},
				},
			}}},
			// Collapsible live search box on canvas Bg
			core.Show{
				When: showSearch.Get,
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{
							Direction: core.Row, AlignItems: core.AlignCenter, Gap: Tokens.Space1,
							Padding: core.Edges{Top: Tokens.Space1, Bottom: Tokens.Space2, Left: Tokens.PagePadX, Right: Tokens.PagePadX},
						},
						Children: []core.Node{
							ui.Input{
								TestID:      "home-search",
								Label:       tr().HomeSearchSessions(),
								AutoFocus:   a.searchQuery.GetUntracked() == "",
								Placeholder: tr().HomeSearchPlaceholder(),
								Value:       a.searchQuery.Get,
								OnChange:    setQuery,
								StyleFunc: func() core.Style {
									pal := a.paletteOf(cx)
									return core.Style{
										FlexGrow:     1,
										FlexShrink:   core.Shrink(1),
										MinWidth:     core.Pt(0),
										MinHeight:    core.Pt(Tokens.SizeTouch),
										Background:   pal.Surface,
										Color:        pal.Text,
										CornerRadius: Tokens.RadiusCtrl,
										BorderColor:  pal.Border,
										BorderWidth:  1,
									}
								},
							},
							IconTap(cx, a, "home-search-close", tr().HomeSearchClose(), iconClose, toggleSearch),
						},
					}
				},
			},
			// Main scrollable feed wrapped in dragdrop.Area for long-press drag-to-reorder
			core.View{TestID: "home-rise-feed", Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Animated: homeRise(cx, rising, 2)}, Children: []core.Node{dragdrop.Area{
				Children: []core.Node{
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
									Gap: Tokens.SectionGap,
								},
								Children: []core.Node{
									// Offline/error instance alert banner
									core.Show{
										When: func() bool {
											for _, inst := range a.instances.Get() {
												if inst.State == stateFailed && inst.Problem != "" {
													return true
												}
											}
											return false
										},
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													return core.Style{
														Background:   pal.Surface,
														BorderColor:  pal.DangerSoft,
														BorderWidth:  1,
														CornerRadius: Tokens.RadiusCard,
														Padding:      core.All(core.Points(14)),
														Gap:          Tokens.Space2,
													}
												},
												Children: []core.Node{
													core.Text{
														ContentFunc: func() string {
															for _, inst := range a.instances.Get() {
																if inst.State == stateFailed && inst.Problem != "" {
																	return tr().HomeInstProblem(inst.InstanceName, inst.Problem)
																}
															}
															return ""
														},
														StyleFunc: func() core.Style {
															pal := a.paletteOf(cx)
															return core.Style{
																Color:    pal.Danger,
																FontSize: Tokens.FontCaption,
															}
														},
													},
													ActionButton(cx, a, "home-reconnect-btn", tr().HomeReconnectAll(), ActionSecondary, func() {
														a.Reconnect()
													}),
												},
											}
										},
									},
									// Section 1: "需要你" (top-priority waiting / approval cards)
									core.Show{
										When: func() bool {
											for _, it := range filtered() {
												if it.Terminal.NeedsYou() {
													return true
												}
											}
											return false
										},
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												Style: core.Style{Gap: Tokens.Space2},
												Children: []core.Node{
													SectionHeaderTinted(cx, a, func() string {
														n := 0
														for _, it := range filtered() {
															if it.Terminal.NeedsYou() {
																n++
															}
														}
														return tr().HomeNeedsYou(n)
													}, func(p Palette) core.Color { return p.Warn }, nil),
													core.Each(
														func() []AggregatedTerminal {
															var out []AggregatedTerminal
															for _, it := range filtered() {
																if it.Terminal.NeedsYou() {
																	out = append(out, it)
																}
															}
															return out
														},
														func(it AggregatedTerminal) string { return it.Key.String() },
														func(cx *core.Scope, item func() AggregatedTerminal, _ func() int) core.Node {
															return InlineApprovalCard(cx, a, item, func(k TermKey) {
																u.openSession(cx, k)
															}, false)
														},
													),
												},
											}
										},
									},
									// Cold-start connecting skeleton (shown while dialing with no cached sessions yet)
									core.Show{
										When: func() bool {
											b := grouped()
											syncing, _ := a.SyncStatus()
											return len(b.working) == 0 && len(b.rest) == 0 && !needsYouShown() && syncing && !searching()
										},
										Then: func(cx *core.Scope) core.Node {
											return HomeSkeletonFeed(cx, a, "home-connecting-skeleton")
										},
									},
									core.Show{
										When: func() bool { return searching() && len(filtered()) == 0 },
										Then: func(cx *core.Scope) core.Node {
											return EmptyStateCard(cx, a, tr().HomeSearchEmptyTitle(), tr().HomeSearchEmptyBody(), "home-search-reset", tr().HomeSearchClear(), func() { setQuery("") })
										},
									},
									// Empty state when neither working nor idle sessions match current filter (and not initial dialing)
									core.Show{
										When: func() bool {
											b := grouped()
											syncing, _ := a.SyncStatus()
											if syncing || searching() {
												return false
											}
											return len(b.working) == 0 && len(b.rest) == 0 && !needsYouShown()
										},
										Then: func(cx *core.Scope) core.Node {
											return EmptyStateCard(cx, a,
												tr().HomeEmptyTitle(),
												tr().HomeEmptyBody(),
												"home-empty-new-btn", tr().HomeNewSession(), func() {
													u.showNewSession.Set(true)
												},
											)
										},
									},
									// Section 2: "运行中" (or unified "活跃会话" when in manual drag-reorder mode)
									core.Show{
										When: func() bool {
											return len(grouped().working) > 0
										},
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												Style: core.Style{Gap: Tokens.Space2},
												Children: []core.Node{
													SectionHeader(cx, a, func() string {
														if a.SessionSort() == SortManual {
															return tr().HomeActiveSessions(len(grouped().working))
														}
														return tr().HomeRunning(len(grouped().working))
													}, nil),
													GroupCard(cx, a, "home-group-working", []core.Node{
														core.Each(
															func() []SessionGroup {
																return grouped().working
															},
															func(g SessionGroup) string { return g.Primary.CanonicalID() },
															renderSessionGroupItem,
														),
													}),
												},
											}
										},
									},
									// Section 3: "就绪与空闲" (Grouped inset card with subtle right collapse text+chevron)
									core.Show{
										When: func() bool {
											return len(grouped().rest) > 0
										},
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												Style: core.Style{Gap: Tokens.Space2},
												Children: []core.Node{
													SectionHeader(cx, a, func() string {
														return tr().HomeReadyIdle(len(grouped().rest))
													}, core.View{
														TestID: "home-idle-toggle",
														Role:   core.RoleButton,
														OnPress: func(core.PressEvent) {
															toggleGroup("idle", showIdle())
														},
														Style: core.Style{
															Direction:  core.Row,
															AlignItems: core.AlignCenter,
															Gap:        core.Points(3),
															Padding:    core.Symmetric(core.Points(4), core.Points(4)),
														},
														Children: []core.Node{
															core.Text{
																ContentFunc: func() string {
																	if showIdle() {
																		return tr().HomeCollapse()
																	}
																	return tr().HomeExpand()
																},
																StyleFunc: func() core.Style {
																	return core.Style{
																		Color:      a.paletteOf(cx).TextMuted,
																		FontSize:   Tokens.FontSection,
																		FontWeight: core.FontWeightMedium,
																	}
																},
															},
															core.Show{
																When: showIdle,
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
													}),
													core.Show{
														When: showIdle,
														Then: func(cx *core.Scope) core.Node {
															return GroupCard(cx, a, "home-group-idle", []core.Node{
																core.Each(
																	func() []SessionGroup {
																		return grouped().rest
																	},
																	func(g SessionGroup) string { return g.Primary.CanonicalID() },
																	renderSessionGroupItem,
																),
															})
														},
													},
												},
											}
										},
									},
									// Section 4: Subtle collapsible finished sessions disclosure
									core.Show{
										When: func() bool {
											return len(grouped().finished) > 0
										},
										Then: func(cx *core.Scope) core.Node {
											return core.View{
												Style: core.Style{Gap: Tokens.Space2},
												Children: []core.Node{
													core.View{
														TestID: "home-finished-toggle",
														Role:   core.RoleButton,
														OnPress: func(core.PressEvent) {
															toggleGroup("finished", showFinished())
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
																	// The chevron says open or closed; the title stays a title.
																	return tr().HomeFinishedSessions(len(grouped().finished))
																},
																StyleFunc: func() core.Style {
																	return core.Style{
																		Color:      a.paletteOf(cx).TextMuted,
																		FontSize:   Tokens.FontSection,
																		FontWeight: core.FontWeightMedium,
																	}
																},
															},
															core.Show{
																When: showFinished,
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
														When: showFinished,
														Then: func(cx *core.Scope) core.Node {
															return GroupCard(cx, a, "home-group-finished", []core.Node{
																core.Each(
																	func() []AggregatedTerminal {
																		return grouped().finished
																	},
																	func(it AggregatedTerminal) string { return it.CanonicalID() },
																	func(cx *core.Scope, item func() AggregatedTerminal, idx func() int) core.Node {
																		return core.View{
																			Children: []core.Node{
																				core.Show{
																					When: func() bool { return idx() > 0 },
																					Then: func(cx *core.Scope) core.Node { return InsetDivider(cx, a, 34) },
																				},
																				SessionRow(cx, a, item, func() bool {
																					return u.activeSession.Get() == item().Key
																				}, func(k TermKey) {
																					u.openSession(cx, k)
																				}),
																			},
																		}
																	},
																),
															})
														},
													},
												},
											}
										},
									},
								},
							},
						},
					},
				},
			}}},
			// Sort Mode Bottom Sheet
			core.Presence{
				When: showSortSheet.Get,
				Then: func(cx *core.Scope) core.Node {
					pickSort := func(mode SessionSortMode, toast string) {
						animateSpringLayout(cx)
						playSelectionHaptic(cx)
						a.SetSessionSort(mode)
						showSortSheet.Set(false)
						if toast != "" {
							a.notifyToastWithKind(toast, toastSuccess)
						}
					}
					modeBadge := func(m SessionSortMode) string {
						if a.SessionSort() == m {
							return tr().HomeSortCurrent()
						}
						return ""
					}
					return SheetModal(cx, a, "home-sort-sheet", tr().HomeSortSheetTitle(), "home-sort-close", func() { showSortSheet.Set(false) }, []core.Node{
						GroupCard(cx, a, "", []core.Node{
							SheetListRow(cx, a, "sort-mode-newest", tr().HomeSortNewest(), modeBadge(SortActiveNewest), iconSort, false, false, func() {
								pickSort(SortActiveNewest, tr().HomeSortNewestToast())
							}),
							InsetDivider(cx, a, 14),
							SheetListRow(cx, a, "sort-mode-oldest", tr().HomeSortOldest(), modeBadge(SortActiveOldest), iconSort, false, false, func() {
								pickSort(SortActiveOldest, tr().HomeSortOldestToast())
							}),
							InsetDivider(cx, a, 14),
							SheetListRow(cx, a, "sort-mode-manual", tr().HomeSortManual(), modeBadge(SortManual), iconGrip, false, false, func() {
								pickSort(SortManual, tr().HomeSortManualToast())
							}),
						}),
					})
				},
			},
		},
	}
}

// subTerminalsSummary is a group row's line about its sub-terminals: how many run, and how many
// wait on you apart from them, so a child stuck on an approval never reads as running.
func subTerminalsSummary(g SessionGroup) string {
	running := g.ActiveChildren - g.AttentionChildren
	s := tr().HomeSubTerminals(len(g.Children))
	if running > 0 {
		s = tr().HomeSubTerminalsActive(len(g.Children), running)
	}
	if g.AttentionChildren > 0 {
		s += tr().HomeSubTerminalsWaiting(g.AttentionChildren)
	}
	return s
}
