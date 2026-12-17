package main

import (
	"fmt"
	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"math"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"
	"github.com/nsgo-dev/nsgo/ui/diff"
)

const (
	chatInitialVisibleItems = 36
	chatVisibleStepItems    = 50
	// chatEarlierPrefetchScreens is how many screens from the top scrolling up starts paging in earlier turns.
	chatEarlierPrefetchScreens = 1.5
)

type activeDiffModal struct {
	Title string
	Tool  ChatToolCall
}

// RenderChatSession renders the Moshi-inspired + official NSGo ui/chat & ui/diff conversation view.
func RenderChatSession(
	cx *core.Scope,
	a *App,
	chatCtrl *ChatSessionController,
	termFn func() AggregatedTerminal,
	onSwitchToVT func(),
) core.Node {
	return RenderChatSessionWithCallbacks(cx, a, chatCtrl, termFn, onSwitchToVT, nil, nil, nil)
}

// RenderChatSessionWithCallbacks renders the conversation view with optional subagent navigation
// and quote-to-composer callbacks.
func RenderChatSessionWithCallbacks(
	cx *core.Scope,
	a *App,
	chatCtrl *ChatSessionController,
	termFn func() AggregatedTerminal,
	onSwitchToVT func(),
	onOpenSession func(TermKey),
	onQuoteReply func(string),
	composerInset func() core.Points,
) core.Node {
	if composerInset == nil {
		composerInset = func() core.Points { return 138 }
	}
	if chatCtrl == nil {
		return core.View{
			TestID: "chat-surface",
			Style:  core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
		}
	}

	convState := chat.NewConversationState(cx)
	highlighter := newAppHighlighter(cx)
	visibleLimit := core.NewSignal(cx, chatInitialVisibleItems)
	searchLimit := core.NewSignal(cx, chatInitialVisibleItems)
	query := core.NewMemo(cx, func() string {
		if chatCtrl.searchQuery == nil {
			return ""
		}
		return strings.ToLower(strings.TrimSpace(chatCtrl.searchQuery.Get()))
	}).Get
	cx.Effect(func() {
		_ = query()
		searchLimit.Set(chatInitialVisibleItems)
	})
	windowLimit := func() *core.Signal[int] {
		if query() != "" {
			return searchLimit
		}
		return visibleLimit
	}
	diffSheet := core.NewSignalFunc(cx, (*activeDiffModal)(nil), func(x, y *activeDiffModal) bool { return x == y })

	// readerOffsetY is where the reader is. The previous layout's content height and window edges
	// tell whether a change happened above the reader: the last turn is the same but the first
	// visible turn or the count hidden above changed (older history, its "load earlier" row).
	// Then the offset moves by the height difference so what they are reading stays put. Changes
	// at the bottom (new turns) and in place (a card expanding) never move the reader.
	var readerOffsetY, prevContentH core.Points
	var prevFirstID, prevLastID string
	prevHidden := -1
	var windowEdges func() (first, last string, hidden int)
	followAfterLayout := func(b core.Bounds) {
		var first, last string
		hidden := 0
		if windowEdges != nil {
			first, last, hidden = windowEdges()
		}
		if chatCtrl.following() {
			// An arrival glides what was there up; anything else (a turn growing, the composer
			// resizing) keeps the end in place at once.
			convState.Scroll().ScrollToEnd(chatCtrl.takeGlideToEnd())
		} else if prevContentH > 0 && last != "" && last == prevLastID && (first != prevFirstID || hidden != prevHidden) {
			if delta := b.Size.Height - prevContentH; delta != 0 {
				readerOffsetY += delta
				convState.Scroll().ScrollTo(core.Point{Y: readerOffsetY}, false)
			}
		}
		prevContentH, prevFirstID, prevLastID, prevHidden = b.Size.Height, first, last, hidden
	}
	readerCameToRest := func(ev core.ScrollEvent) {
		chatCtrl.readerScrolling = false
		if chatCtrl.scrolledUp != nil {
			chatCtrl.scrolledUp.Set(distanceFromLatest(ev) > 2)
		}
	}
	chatCtrl.SetScrollHook(func(animated bool) {
		convState.Scroll().ScrollToEnd(animated)
	})

	// Filter once per transcript or query change. Paging only slices the matches.
	matches := core.NewMemoFunc(cx, func() []ChatTurnItem {
		all := chatCtrl.Items()
		q := query()
		if q == "" {
			return all
		}
		filtered := make([]ChatTurnItem, 0)
		for _, it := range all {
			if chatItemMatchesQuery(it, q) {
				filtered = append(filtered, it)
			}
		}
		return filtered
	}, nil).Get
	hiddenLocalCount := func() int {
		return max(0, len(matches())-windowLimit().Get())
	}
	filteredItems := func() []ChatTurnItem {
		return matches()[hiddenLocalCount():]
	}
	// showEarlier reveals the next page of older turns: cached ones at once, then older lines of the
	// transcript. The reader's place is kept by followAfterLayout.
	showEarlier := func() {
		buffered := hiddenLocalCount() > 0
		limit := windowLimit()
		limit.Set(limit.Get() + chatVisibleStepItems)
		if !buffered {
			chatCtrl.LoadOlder()
		}
	}
	// Scrolling up near the top pages earlier turns in on its own, before the reader reaches the end
	// of what is shown, so reading back never stops at a button.
	var lastAutoEarlier time.Time
	autoEarlier := func(ev core.ScrollEvent) {
		if ev.Stale || ev.ContentSize.Height <= ev.Size.Height || ev.Offset.Y > ev.Size.Height*chatEarlierPrefetchScreens {
			return
		}
		if chatCtrl.scrolledUp == nil || !chatCtrl.scrolledUp.Get() && !chatCtrl.readerScrolling {
			return // only a reader's own scrolling, not a layout that put the top in view
		}
		if chatCtrl.IsLoadingOlder() || (hiddenLocalCount() == 0 && !chatCtrl.HasOlder()) {
			return
		}
		if time.Since(lastAutoEarlier) < 300*time.Millisecond {
			return
		}
		lastAutoEarlier = time.Now()
		showEarlier()
	}
	windowEdges = func() (string, string, int) {
		vis := filteredItems()
		if len(vis) == 0 {
			return "", "", 0
		}
		return vis[0].ID, vis[len(vis)-1].ID, hiddenLocalCount()
	}

	// Bind live motion to the transcript tail even when a search hides later items.
	liveItemID := core.NewMemo(cx, func() string {
		if termFn().Terminal.StateWord() == "working" {
			items := chatCtrl.Items()
			if len(items) > 0 {
				return items[len(items)-1].ID
			}
		}
		return ""
	}).Get

	// Child sub-sessions spawned from this session (via herdr-core Terminal.Parent).
	childSubsessions := func() []AggregatedTerminal {
		cur := termFn().Key
		if cur == (TermKey{}) {
			return nil
		}
		groups, _ := GroupSessions(a.aggTerms.Get())
		for _, g := range groups {
			if g.Primary.Key == cur {
				return g.Children
			}
		}
		return nil
	}

	parentKeyOfCurrent := func() (TermKey, string, bool) {
		cur := termFn()
		if cur.Terminal.Parent == nil || strings.TrimSpace(*cur.Terminal.Parent) == "" {
			return TermKey{}, "", false
		}
		pk := TermKey{InstanceID: cur.Key.InstanceID, Addr: strings.TrimSpace(*cur.Terminal.Parent)}
		if pt, ok := a.FindTerminal(pk); ok {
			return pk, pt.Terminal.Label(), true
		}
		return pk, pk.Addr, true
	}

	return core.View{
		TestID: "chat-surface",
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				MinHeight:  core.Pt(0),
				Position:   core.Relative,
				Background: pal.Bg,
			}
		},
		Children: []core.Node{
			core.Scroll{
				TestID:      "chat-transcript-scroll",
				Ref:         convState.Scroll(),
				EdgeEffects: core.EdgeEffects{Top: core.EdgeEffectSoft, Bottom: core.EdgeEffectSoft},
				Behavior:    core.ScrollBehavior{KeyboardDismissMode: core.KeyboardDismissInteractive},
				Style: core.Style{
					FlexGrow:   1,
					FlexShrink: core.Shrink(1),
					MinHeight:  core.Pt(0),
				},
				// Following pauses only where the reader's own scrolling comes to rest above the latest turn.
				// The platform also reports offsets the layout moved (the keyboard closing, the composer
				// shrinking after a send, older turns leaving the window), which must not pause it.
				OnScroll: func(ev core.ScrollEvent) {
					readerOffsetY = ev.Offset.Y
					if !ev.Stale && chatCtrl.scrolledUp != nil && distanceFromLatest(ev) <= 2 {
						chatCtrl.scrolledUp.Set(false)
					}
					autoEarlier(ev)
				},
				OnScrollDragStart: func(core.ScrollEvent) { chatCtrl.readerScrolling = true },
				OnScrollEnd:       readerCameToRest,
				OnMomentumEnd:     readerCameToRest,
				Children: []core.Node{
					core.View{
						OnLayout: followAfterLayout,
						StyleFunc: func() core.Style {
							return core.Style{
								Width:     core.Pct(100),
								MaxWidth:  core.Pt(Tokens.ChatMaxWidth),
								AlignSelf: core.AlignCenter,
								Padding:   core.Edges{Top: Tokens.Space3, Right: Tokens.PagePadX, Bottom: composerInset(), Left: Tokens.PagePadX},
								Gap:       core.Points(12),
							}
						},
						Children: []core.Node{
							// If viewing a child subagent terminal, offer 1-tap return to root session!
							core.Show{
								When: func() bool {
									_, _, ok := parentKeyOfCurrent()
									return ok && onOpenSession != nil && !chatCtrl.pinned
								},
								Then: func(cx *core.Scope) core.Node {
									return ActionButtonFunc(cx, a, "chat-back-parent-btn", func() string {
										_, lbl, _ := parentKeyOfCurrent()
										return tr().SessionBackToParent(lbl)
									}, ActionSecondary, func() {
										if pk, _, ok := parentKeyOfCurrent(); ok && onOpenSession != nil {
											onOpenSession(pk)
										}
									})
								},
							},
							// Source of the transcript and manual refresh.
							core.View{
								Style: core.Style{
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifySpaceBetween,
									Gap:            Tokens.Space2,
								},
								Children: []core.Node{
									core.Text{
										MaxLines: 1,
										ContentFunc: func() string {
											t := termFn()
											parts := []string{t.Key.Addr}
											if t.Relayed && t.RelayVia != "" {
												parts = append(parts, tr().SessionRelayVia(t.RelayVia))
											}
											if d := shortPath(t.Terminal.CurrentDir()); d != "" {
												parts = append(parts, d)
											}
											return strings.Join(parts, " · ")
										},
										StyleFunc: func() core.Style {
											pal := a.paletteOf(cx)
											return core.Style{
												FlexGrow:   1,
												FlexShrink: core.Shrink(1),
												MinWidth:   core.Pt(0),
												Color:      pal.TextMuted,
												FontSize:   Tokens.FontMonoMeta,
												FontFamily: core.FontMonospace,
											}
										},
									},
									core.View{
										Style: core.Style{
											Direction:  core.Row,
											AlignItems: core.AlignCenter,
											Gap:        Tokens.Space1,
											FlexShrink: core.NoShrink,
										},
										Children: []core.Node{
											core.Show{
												When: func() bool {
													if a.catalogRev != nil {
														_ = a.catalogRev.Get()
													}
													return chatCtrl.ContextUsage().Valid()
												},
												Then: func(cx *core.Scope) core.Node {
													ringColor := func() core.Color {
														pal := a.paletteOf(cx)
														ratio := chatCtrl.ContextUsage().Ratio()
														if ratio >= 0.90 {
															return pal.Danger
														}
														if ratio >= 0.75 {
															return pal.Warn
														}
														return pal.Running
													}
													return base.Button{
														TestID: "chat-context-pill",
														LabelFunc: func() string {
															if lbl := chatCtrl.ContextUsage().DetailLabel(); lbl != "" {
																return lbl
															}
															return tr().SessionContextUsage()
														},
														OnPress: func(core.PressEvent) {
															playSelectionHaptic(cx)
															if lbl := chatCtrl.ContextUsage().DetailLabel(); lbl != "" {
																a.notifyToastWithKind(lbl, toastInfo)
															}
														},
														StyleFunc: func() core.Style {
															pal := a.paletteOf(cx)
															bg := pal.SurfaceRaised
															ratio := chatCtrl.ContextUsage().Ratio()
															if ratio >= 0.90 {
																bg = pal.DangerSoft
															} else if ratio >= 0.75 {
																bg = pal.WarnSoft
															}
															return core.Style{
																Direction:    core.Row,
																AlignItems:   core.AlignCenter,
																Gap:          core.Points(5),
																Padding:      core.Symmetric(core.Points(3), core.Points(7)),
																CornerRadius: Tokens.RadiusPill,
																Background:   bg,
															}
														},
														Children: []core.Node{
															ui.ProgressRing{
																Size:      12,
																LineWidth: 2,
																Value: func() float32 {
																	if a.catalogRev != nil {
																		_ = a.catalogRev.Get()
																	}
																	u := chatCtrl.ContextUsage()
																	if !u.Valid() {
																		return 0
																	}
																	pct := u.Percent()
																	if pct < 3 {
																		return 3
																	}
																	return pct
																},
																Tint: ringColor,
															},
															core.Text{
																MaxLines: 1,
																ContentFunc: func() string {
																	if a.catalogRev != nil {
																		_ = a.catalogRev.Get()
																	}
																	return chatCtrl.ContextUsage().Label()
																},
																StyleFunc: func() core.Style {
																	pal := a.paletteOf(cx)
																	col := pal.TextMuted
																	ratio := chatCtrl.ContextUsage().Ratio()
																	if ratio >= 0.90 {
																		col = pal.Danger
																	} else if ratio >= 0.75 {
																		col = pal.Warn
																	}
																	return core.Style{
																		Color:      col,
																		FontSize:   Tokens.FontMonoMeta,
																		FontFamily: core.FontMonospace,
																		FontWeight: core.FontWeightMedium,
																	}
																},
															},
														},
													}
												},
											},
											// A fixed 28pt square: the spinner replaces the icon in place while syncing,
											// so the row never changes width.
											base.Button{
												TestID: "chat-source-pill",
												Label:  tr().SessionRefreshTranscript(),
												OnPress: func(core.PressEvent) {
													playSelectionHaptic(cx)
													chatCtrl.ManualRefreshAsync()
												},
												Style: core.Style{
													Width:          core.Pt(28),
													Height:         core.Pt(28),
													FlexShrink:     core.NoShrink,
													AlignItems:     core.AlignCenter,
													JustifyContent: core.JustifyCenter,
													CornerRadius:   Tokens.RadiusPill,
												},
												StyleFunc: func() core.Style {
													pal := a.paletteOf(cx)
													if chatCtrl.IsActivelySyncing() {
														return core.Style{Background: pal.AccentSoft}
													}
													return core.Style{Background: pal.SurfaceRaised}
												},
												Children: []core.Node{
													core.Show{
														When: chatCtrl.IsActivelySyncing,
														Then: func(cx *core.Scope) core.Node {
															return ui.Spinner{
																TestID: "chat-source-spinner",
																Size:   12,
																Label:  tr().SessionSyncing(),
															}
														},
														Else: func(cx *core.Scope) core.Node {
															return ui.Icon(lucide.RefreshCw, 12, func() core.Color { return a.paletteOf(cx).TextMuted })
														},
													},
												},
											},
										},
									},
								},
							},
							// Pagination loader: reveals buffered in-memory items in 0ms first, then fetches older remote JSONL lines
							core.Show{
								When: func() bool { return hiddenLocalCount() > 0 || chatCtrl.HasOlder() },
								Then: func(cx *core.Scope) core.Node {
									return ActionButtonFunc(cx, a, "chat-load-older-btn", func() string {
										if hid := hiddenLocalCount(); hid > 0 {
											if query() != "" {
												return tr().SessionExpandOlderMatches(hid)
											}
											return tr().SessionExpandOlderCached(hid)
										}
										if chatCtrl.IsLoadingOlder() {
											return tr().SessionLoadingOlder()
										}
										return tr().SessionLoadOlderRemaining(chatCtrl.OlderRemaining())
									}, ActionSecondary, func() {
										animateSpringLayout(cx)
										showEarlier()
									})
								},
							},
							// A filter miss says nothing about whether a transcript exists.
							core.Show{
								When: func() bool { return query() != "" && len(matches()) == 0 && chatCtrl.itemCount() > 0 },
								Then: func(cx *core.Scope) core.Node {
									return EmptyStateCard(cx, a, tr().SessionSearchNoResultsTitle(), tr().SessionSearchNoResultsBody(), "chat-search-reset", tr().SessionClearKeyword(), func() {
										chatCtrl.searchQuery.Set("")
									})
								},
							},
							// Empty / Loading guidance card
							core.Show{
								When: func() bool { return chatCtrl.Source() == SourceLoading && chatCtrl.itemCount() == 0 },
								Then: func(cx *core.Scope) core.Node {
									return ui.Skeleton{TestID: "chat-history-skeleton", Label: tr().SessionSyncingTranscript(), Lines: 3, Style: core.Style{Padding: core.All(Tokens.Space3)}}
								},
							},
							// Several sessions in the pane's folder and nothing to tell which is its own: ask.
							core.Show{
								When: func() bool {
									return chatCtrl.Source() != SourceLoading && chatCtrl.itemCount() == 0 && len(chatCtrl.SessionChoices()) > 0
								},
								Then: func(cx *core.Scope) core.Node {
									name := harnessDisplayName(DetectHarnessKind(termFn().Terminal))
									if name == "" {
										name = "agent"
									}
									return SessionPickerCard(cx, a, name, chatCtrl.SessionChoices(), chatCtrl.PickSession, onSwitchToVT)
								},
							},
							core.Show{
								When: func() bool {
									return chatCtrl.Source() != SourceLoading && chatCtrl.itemCount() == 0 && len(chatCtrl.SessionChoices()) == 0
								},
								Then: func(cx *core.Scope) core.Node {
									// The title says which of three cases this is: an agent with nothing said yet,
									// a shell (which never keeps a conversation), or an agent whose transcript
									// cannot be found (the body says why).
									title, body := tr().SessionEmptyTitle(), tr().SessionEmptyBody()
									if isPlainTerminal(termFn()) {
										title, body = tr().SessionShellEmptyTitle(), tr().SessionShellEmptyBody()
									} else if reason := chatCtrl.NoTranscriptReason(); reason != "" {
										title, body = tr().SessionNoTranscriptTitle(), reason
									}
									return EmptyStateCard(
										cx,
										a,
										title,
										body,
										"chat-empty-switch-vt",
										tr().SessionSwitchToTerminal(),
										onSwitchToVT,
									)
								},
							},
							// Conversation items
							core.Each(
								filteredItems,
								func(it ChatTurnItem) string { return it.ID },
								func(cx *core.Scope, itemFn func() ChatTurnItem, _ func() int) core.Node {
									it0 := itemFn()
									isLive := func() bool { return it0.ID == liveItemID() }
									var turn core.Node
									switch it0.Role {
									case RoleUser:
										turn = renderChatUserBubble(cx, a, chatCtrl, itemFn, termFn, onSwitchToVT)
									case RoleThinking:
										turn = chat.Reasoning{
											TestID: "chat-thinking-" + it0.ID, Conversation: convState,
											Text:  func() string { return itemFn().Text },
											Label: func() string { return tr().SessionThinking() }, Summary: func() string { return thinkingSummary(itemFn()) },
											Status: func() chat.Status {
												if isLive() {
													return chat.Running
												}
												return chat.Completed
											},
										}
									case RoleMarker:
										turn = renderChatMarker(cx, a, it0)
									case RoleToolGroup:
										turn = renderChatToolGroup(cx, a, chatCtrl, highlighter, itemFn, isLive, func(title string, tc ChatToolCall) {
											diffSheet.Set(&activeDiffModal{Title: title, Tool: tc})
										})
									default:
										turn = renderChatAssistantCard(cx, a, highlighter, itemFn, termFn, isLive, onQuoteReply)
									}
									return chatTurnEntrance(cx, a, chatCtrl, it0.ID, turn)
								},
							),
							core.Show{
								When: func() bool { return !chatCtrl.pinned && len(workingLines(termFn().Terminal, chatCtrl.Items())) > 0 },
								Then: func(cx *core.Scope) core.Node {
									return core.View{
										TestID: "chat-subagent-pill",
										Role:   core.RoleStatus,
										Style:  core.Style{AlignSelf: core.AlignStart, Direction: core.Column, Gap: core.Points(6)},
										Children: []core.Node{
											core.Each(
												func() []hc.WorkingRecord { return workingLines(termFn().Terminal, chatCtrl.Items()) },
												func(r hc.WorkingRecord) string { return r.ID },
												func(cx *core.Scope, rFn func() hc.WorkingRecord, _ func() int) core.Node {
													// A pill opens its subagent's own chat once the machine has shown it has one.
													opener := func() func() {
														r := rFn()
														return chatCtrl.subagentOpener(r.ID, r.Title)
													}
													return core.View{
														TestID: "chat-subagent-" + rFn().ID,
														Role:   core.RoleButton,
														OnPress: func(core.PressEvent) {
															if open := opener(); open != nil {
																playSelectionHaptic(cx)
																open()
															}
														},
														StyleFunc: func() core.Style {
															return core.Style{
																AlignSelf:    core.AlignStart,
																Direction:    core.Row,
																AlignItems:   core.AlignCenter,
																Gap:          core.Points(6),
																Padding:      core.Symmetric(core.Points(4), core.Points(10)),
																CornerRadius: Tokens.RadiusPill,
																Background:   a.paletteOf(cx).SurfaceRaised,
															}
														},
														Children: []core.Node{
															ui.Spinner{Size: 11, Variant: ui.SpinnerSpokes, Label: tr().SessionWorkingInBackground(), Tint: func() core.Color { return a.paletteOf(cx).Running }},
															core.Show{
																When: func() bool { return recordKindLabel(rFn().ID, recordKinds(chatCtrl.Items())) != "" },
																Then: func(cx *core.Scope) core.Node {
																	return core.Text{
																		TestID:      "chat-subagent-kind-" + rFn().ID,
																		MaxLines:    1,
																		ContentFunc: func() string { return recordKindLabel(rFn().ID, recordKinds(chatCtrl.Items())) },
																		StyleFunc: func() core.Style {
																			return core.Style{FlexShrink: core.NoShrink, Color: a.paletteOf(cx).Text, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightSemibold}
																		},
																	}
																},
															},
															core.Text{
																ContentFunc: func() string { return rFn().Title },
																MaxLines:    1,
																StyleFunc: func() core.Style {
																	return core.Style{Color: a.paletteOf(cx).TextSecondary, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightMedium, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
																},
															},
															core.Show{
																When: func() bool { return opener() != nil },
																Then: func(cx *core.Scope) core.Node {
																	return ui.Icon(lucide.ChevronRight, 12, func() core.Color { return a.paletteOf(cx).TextMuted })
																},
															},
														},
													}
												},
											),
										},
									}
								},
							},
							renderChatActivityRow(cx, a, func() string {
								if chatCtrl.pinned {
									return "" // the working line is the parent's
								}
								return chatCtrl.activity(termFn().Terminal)
							}),
							// Moshi-inspired Subagent Strip (SessionChatSubagentStrip)
							core.Show{
								When: func() bool { return !chatCtrl.pinned && len(childSubsessions()) > 0 },
								Then: func(cx *core.Scope) core.Node {
									return renderSubagentStrip(cx, a, childSubsessions, onOpenSession)
								},
							},
							// Inline multi-option permission / AskUserQuestion card anchored directly at conversation bottom
							core.Show{
								When: func() bool {
									if chatCtrl.pinned {
										return false // answering goes to the parent's terminal, never from a subagent's chat
									}
									if termFn().Terminal.NeedsYou() {
										return true
									}
									_, hasPQ := chatCtrl.PendingQuestionTool()
									return hasPQ
								},
								Then: func(cx *core.Scope) core.Node {
									return ChatInteractivePromptCard(cx, a, termFn, chatCtrl, onSwitchToVT)
								},
							},
						},
					},
				},
			},
			// Progressive bottom edge blur behind the floating glass composer (official NSGo ui/chat)
			chat.FloatingEdgeBar(cx, convState.Scroll()),
			// Floating Glass Scroll-to-Bottom button (stays clear of the floating composer)
			core.Show{
				When: func() bool {
					// A search with no matches leaves nothing to scroll to.
					if query() != "" && len(matches()) == 0 {
						return false
					}
					return chatCtrl.scrolledUp != nil && chatCtrl.scrolledUp.Get()
				},
				Then: func(cx *core.Scope) core.Node {
					seenWhenScrolledUp := chatCtrl.itemCount()
					return core.View{
						StyleFunc: func() core.Style {
							return core.Style{
								Position: core.Absolute,
								Right:    core.Pt(16),
								Bottom:   core.Pt(composerInset()),
							}
						},
						Children: []core.Node{
							// Counts turns that arrived since the reader scrolled up.
							ActionButtonFunc(cx, a, "chat-scroll-bottom-fab", func() string {
								if n := len(chatCtrl.Items()) - seenWhenScrolledUp; n > 0 {
									return tr().SessionNewMessages(n)
								}
								return tr().SessionLatest()
							}, ActionPrimary, func() {
								chatCtrl.ScrollToBottom()
							}),
						},
					}
				},
			},
			// A picture from the conversation, full screen.
			renderChatImageViewer(cx, a, chatCtrl),
			// Swipe-dismissable Fullscreen Diff Sheet (official NSGo ui/diff + ui.Sheet)
			core.Presence{
				When: func() bool { return diffSheet.Get() != nil },
				Then: func(cx *core.Scope) core.Node {
					modal := diffSheet.Get()
					if modal == nil {
						return nil
					}
					tc := modal.Tool
					return SheetModal(cx, a, "sheet-diff-viewer", modal.Title, "sheet-diff-close", func() {
						diffSheet.Set(nil)
					}, []core.Node{
						renderToolDiffBlock(cx, tc, 480),
					})
				},
			},
		},
	}
}

// Motion for chat feedback, after ui-moments' Paper Plane: an ease-out for things that arrive and an
// ease-in for things that leave.
var (
	chatEaseOut = core.BezierEasing(core.Curve{X1: 0.16, Y1: 1, X2: 0.3, Y2: 1})
	chatEaseIn  = core.BezierEasing(core.Curve{X1: 0.5, Y1: 0, X2: 0.75, Y2: 0})
)

// chatTurnEntrance plays a turn's planned entrance (chat_entrance.go): a first load's turns rise into
// place, a turn that arrives later is revealed top to bottom. Every other turn, and all of them
// under reduced motion, shows as it is.
func chatTurnEntrance(cx *core.Scope, a *App, chatCtrl *ChatSessionController, id string, turn core.Node) core.Node {
	if chatCtrl == nil {
		return turn
	}
	e, ok := chatCtrl.claimTurnEntrance(id)
	if !ok || ui.ReduceMotion(cx) {
		return turn
	}
	if e.Arrival {
		return chatTurnReveal(cx, a, id, e.Delay, turn)
	}
	op := core.NewAnimatedValue(cx, 0)
	y := core.NewAnimatedValue(cx, 12)
	sc := core.NewAnimatedValue(cx, 0.98)
	cx.StartAnimation(core.Sequence(core.Delay(e.Delay), core.Parallel(
		core.Timing(op, 1, core.TimingConfig{Duration: 180 * time.Millisecond, Easing: chatEaseOut}),
		core.Spring(y, 0, chatArriveSpring),
		core.Spring(sc, 1, chatArriveSpring),
	)), nil)
	return core.View{
		TestID:   "chat-enter-" + id,
		Style:    core.Style{Animated: &core.AnimatedStyle{Opacity: op, TranslateY: y, Scale: sc}},
		Children: []core.Node{turn},
	}
}

// An arriving turn is revealed by a veil of the conversation's background sliding off it downward,
// its top edge a soft gradient, so the text shows line by line as if being written.
const (
	chatRevealEdge     = 28 // points of gradient at the veil's top
	chatRevealPerPoint = 1600 * time.Microsecond
	chatRevealMin      = 320 * time.Millisecond
	chatRevealMax      = 900 * time.Millisecond
	chatRevealLead     = 60 * time.Millisecond // the fade-in starts the veil moving
)

var chatRevealEasing = core.BezierEasing(core.Curve{X1: 0.33, Y1: 0, X2: 0.4, Y2: 1})

// chatRevealDuration is how long the veil takes over a turn h points tall.
func chatRevealDuration(h core.Points) time.Duration {
	return min(max(time.Duration(float64(h)*float64(chatRevealPerPoint)), chatRevealMin), chatRevealMax)
}

func chatTurnReveal(cx *core.Scope, a *App, id string, delay time.Duration, turn core.Node) core.Node {
	op := core.NewAnimatedValue(cx, 0)
	veilY := core.NewAnimatedValue(cx, -chatRevealEdge)
	revealed := core.NewSignal(cx, false)
	started := false
	start := func(b core.Bounds) {
		if started || b.Size.Height <= 0 {
			return
		}
		started = true
		h := b.Size.Height
		cx.StartAnimation(core.Sequence(core.Delay(delay), core.Parallel(
			core.Timing(op, 1, core.TimingConfig{Duration: 200 * time.Millisecond, Easing: chatEaseOut}),
			core.Sequence(core.Delay(chatRevealLead),
				core.Timing(veilY, float64(h)+4, core.TimingConfig{Duration: chatRevealDuration(h), Easing: chatRevealEasing})),
		)), func(bool) { revealed.Set(true) })
	}
	return core.View{
		TestID:   "chat-enter-" + id,
		OnLayout: start,
		Style:    core.Style{Position: core.Relative, Overflow: core.Hidden, Animated: &core.AnimatedStyle{Opacity: op}},
		Children: []core.Node{
			turn,
			core.Show{When: func() bool { return !revealed.Get() }, Then: func(cx *core.Scope) core.Node {
				return core.View{
					TestID:        "chat-reveal-" + id,
					PointerEvents: core.PointerEventsNone,
					Style: core.Style{
						Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0),
						Animated: &core.AnimatedStyle{TranslateY: veilY},
					},
					StyleFunc: func() core.Style {
						bg := a.paletteOf(cx).Bg
						return core.Style{Gradients: []core.Gradient{{Kind: core.GradientLinear, Angle: 180, Stops: []core.ColorStop{
							{Color: bg.Faded(0), At: core.Pt(0)},
							{Color: bg, At: core.Pt(chatRevealEdge)},
							{Color: bg, At: core.Pct(100)},
						}}}}
					},
				}
			}},
		},
	}
}

// renderChatActivityRow says what the agent is doing ("发送中", "思考中", …) as the conversation's
// last line, where the reply will appear, rather than in the composer.
func renderChatActivityRow(cx *core.Scope, a *App, phase func() string) core.Node {
	return core.Show{When: func() bool { return phase() != "" }, Then: func(cx *core.Scope) core.Node {
		var anim *core.AnimatedStyle
		if !ui.ReduceMotion(cx) {
			op := core.NewAnimatedValue(cx, 0)
			y := core.NewAnimatedValue(cx, 6)
			cx.StartAnimation(core.Parallel(
				core.Timing(op, 1, core.TimingConfig{Duration: 220 * time.Millisecond, Easing: chatEaseOut}),
				core.Spring(y, 0, MoshiToastSpring),
			), nil)
			anim = &core.AnimatedStyle{Opacity: op, TranslateY: y}
		}
		return core.View{
			TestID:     "chat-activity-row",
			Role:       core.RoleStatus,
			Accessible: true,
			LabelFunc:  phase,
			Style: core.Style{
				Direction:  core.Row,
				AlignItems: core.AlignCenter,
				Gap:        core.Points(8),
				Padding:    core.Edges{Top: 2, Bottom: 6, Left: 2},
				MinWidth:   core.Pt(0),
				Animated:   anim,
			},
			Children: []core.Node{
				chat.Shimmer{Text: phase, Size: 13, Style: core.Style{FlexShrink: core.Shrink(1)}},
			},
		}
	}}
}

func renderPulseDot(cx *core.Scope, colorFn func() core.Color) core.Node {
	st := core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 3.5, FlexShrink: core.NoShrink}
	if cx != nil && !ui.ReduceMotion(cx) {
		v := core.NewAnimatedValue(cx, 1)
		stops := make([]float64, 13)
		for k := range stops {
			p := float64(k) / 12.0
			stops[k] = 0.4 + 0.6*(1+math.Sin(p*2*math.Pi))/2
		}
		cx.StartAnimation(core.AtFrameRate(core.ValueKeyframes(
			v,
			core.KeyframeTiming{Duration: time.Second, Iterations: core.Forever},
			core.Stops(stops...)...,
		), 30), nil)
		st.Animated = &core.AnimatedStyle{Opacity: v}
	}
	return core.View{
		Style: st,
		StyleFunc: func() core.Style {
			return core.Style{Background: colorFn()}
		},
	}
}

// workingLines is what the chat shows as working in the background: each subagent and background task
// core reports working, by title; or, from a core that reports none, how many subagents the transcript
// has started and not finished while the agent works.
func workingLines(t hc.Terminal, items []ChatTurnItem) []hc.WorkingRecord {
	if recs := t.WorkingRecords(); len(recs) > 0 {
		return recs
	}
	if n := workingSubagents(items); n > 0 && t.StateWord() == "working" {
		// Counted from the transcript, this line is no one subagent: its id never names a file.
		return []hc.WorkingRecord{{ID: "(transcript)", Title: tr().SessionSubagentsWorking(n)}}
	}
	return nil
}

func renderSubagentStrip(
	cx *core.Scope,
	a *App,
	childrenFn func() []AggregatedTerminal,
	onOpenSession func(TermKey),
) core.Node {
	return GroupCard(cx, a, "chat-subagent-strip", []core.Node{
		core.View{
			Style: core.Style{Padding: core.All(core.Points(12)), Gap: Tokens.Space2},
			Children: []core.Node{
				core.View{
					Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(6)},
					Children: []core.Node{
						renderPulseDot(cx, func() core.Color { return a.paletteOf(cx).Running }),
						core.Icon{
							SVG: iconChildTerm,
							StyleFunc: func() core.Style {
								return core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: a.paletteOf(cx).Running}
							},
						},
						core.Text{
							MaxLines: 1,
							ContentFunc: func() string {
								kids := childrenFn()
								running := 0
								for _, ch := range kids {
									if ch.Terminal.StateWord() == "working" || ch.Terminal.NeedsYou() {
										running++
									}
								}
								if running > 0 {
									return tr().SessionChildTerminalsRunning(running, len(kids))
								}
								return tr().SessionChildTerminals(len(kids))
							},
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{
									FlexGrow:   1,
									FlexShrink: core.Shrink(1),
									MinWidth:   core.Pt(0),
									Color:      pal.Text,
									FontSize:   Tokens.FontMonoMeta,
									FontWeight: core.FontWeightMedium,
								}
							},
						},
					},
				},
				core.Scroll{
					Horizontal:    true,
					NoShrink:      true,
					HideIndicator: true,
					Children: []core.Node{
						core.View{
							Style: core.Style{Direction: core.Row, Gap: core.Points(6)},
							Children: []core.Node{
								core.Each(
									childrenFn,
									func(ch AggregatedTerminal) string { return ch.Key.String() },
									func(cx *core.Scope, chFn func() AggregatedTerminal, _ func() int) core.Node {
										ch0 := chFn()
										return FilterPill(cx, a, "subagent-chip-"+ch0.Key.String(), func() string {
											cur := chFn()
											_, _, stLbl := stateColor(a.paletteOf(cx), cur.Terminal.StateWord())
											return fmt.Sprintf("%s · %s", cur.Terminal.Label(), stLbl)
										}, func() bool {
											return chFn().Terminal.StateWord() == "working" || chFn().Terminal.NeedsYou()
										}, nil, func() {
											if onOpenSession != nil {
												onOpenSession(chFn().Key)
											}
										})
									},
								),
							},
						},
					},
				},
			},
		},
	})
}

func deliveryBadge(cx *core.Scope, a *App, chat *ChatSessionController, id string, termFn func() AggregatedTerminal, onSwitchToVT func()) core.Node {
	canPromote := core.NewMemo(cx, func() bool {
		t := termFn().Terminal
		return t.StateWord() == "working" && DetectHarnessKind(t) == "pi" && chat.CanSteerItem(id)
	}).Get
	// A plain shell keeps no transcript, so nothing will ever confirm the message: once the terminal
	// took it, it is sent, and its output is on the terminal.
	plain := func() bool { return isPlainTerminal(termFn()) }
	label := func() string {
		msg, ok := chat.pendingDelivery(id)
		switch {
		case !ok:
			return ""
		case msg.promoting:
			return tr().SessionSteerRequesting()
		case canPromote():
			return tr().SessionQueued()
		case plain():
			return tr().SessionSentToTerminal()
		case msg.unconfirmed:
			return tr().SessionDeliveryUnconfirmed()
		case msg.mode == string(chatQueue):
			switch termFn().Terminal.StateWord() {
			case "working", "blocked":
				return tr().SessionQueuedAfterTurn()
			}
			return tr().SessionQueuedUnconfirmed()
		case msg.mode == string(chatSteer):
			return tr().SessionSteerUnconfirmed()
		default:
			return tr().SessionAwaitingConfirm()
		}
	}
	action := func(cx *core.Scope, testID, title string, fn func()) core.Node {
		return base.Button{
			TestID: testID, Label: title,
			OnPress: func(core.PressEvent) { playSelectionHaptic(cx); fn() },
			StyleFunc: func() core.Style {
				return core.Style{Padding: core.Symmetric(Tokens.Space2, Tokens.Space3), CornerRadius: Tokens.RadiusPill, Background: a.paletteOf(cx).AccentSoft}
			},
			Children: []core.Node{core.Text{Content: title, Selectable: core.SelectableOff, StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).Accent, FontSize: Tokens.FontMonoMeta, FontWeight: core.FontWeightSemibold}
			}}},
		}
	}
	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyEnd, Gap: Tokens.Space2},
		Children: []core.Node{
			core.Text{ContentFunc: label, Selectable: core.SelectableOff, StyleFunc: func() core.Style {
				return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontMonoMeta}
			}},
			core.Show{
				When: canPromote,
				Then: func(cx *core.Scope) core.Node {
					return action(cx, "chat-steer-"+id, tr().SessionSteer(), func() { chat.promote(a, id) })
				},
				Else: func(cx *core.Scope) core.Node {
					return core.Show{
						When: func() bool {
							msg, ok := chat.pendingDelivery(id)
							return ok && !msg.promoting && onSwitchToVT != nil && (msg.unconfirmed || msg.mode != "" || plain())
						},
						Then: func(cx *core.Scope) core.Node {
							title := tr().SessionViewTerminal()
							if plain() {
								title = tr().SessionSeeOutput()
							}
							return action(cx, "chat-check-"+id, title, onSwitchToVT)
						},
					}
				},
			},
		},
	}
}

// isPlainTerminal reports whether the pane is a known terminal that runs no agent: a shell or
// any other program whose output only the terminal shows.
func isPlainTerminal(at AggregatedTerminal) bool {
	return at.Terminal.Address != "" && !IsAgentTerminal(at.Terminal)
}

// userBubbleHeader names who wrote a user-role turn when it was not the person: a child
// session's report or a background task's notice. It is empty for their own words.
func userBubbleHeader(it ChatTurnItem) string {
	switch {
	case it.Notice != "":
		return it.Notice
	case it.FromAgent == "hc":
		return tr().SessionFromChildTerminal()
	case it.FromAgent != "":
		return tr().SessionFromChildTerminalNamed(it.FromAgent)
	}
	return ""
}

// userTextShown is a sent message as its bubble shows it: the marker that stands for each picture
// ("[图片附件]", which matching the transcript's echo relies on) in the language on screen.
func userTextShown(t string) string {
	const marker = "[图片附件]"
	if m := tr().SessionImageMarker(); m != marker && strings.Contains(t, marker) {
		return strings.ReplaceAll(t, marker, m)
	}
	return t
}

// userBubbleText is what a sent message's bubble says: its text without the lines that only
// pointed the agent at the pictures shown above it.
func userBubbleText(it ChatTurnItem) string {
	if len(it.Images) > 0 {
		return userTextShown(userTextBesideImages(it.Text))
	}
	return userTextShown(it.Text)
}

// userBubbleVisible is false for a message that was only pictures: the thumbnails stand alone.
func userBubbleVisible(it ChatTurnItem) bool {
	return len(it.Images) == 0 || userBubbleText(it) != "" || userBubbleHeader(it) != "" || it.Optimistic
}

func chatItemMatchesQuery(it ChatTurnItem, q string) bool {
	if strings.Contains(strings.ToLower(it.Text), q) || strings.Contains(strings.ToLower(userBubbleHeader(it)), q) {
		return true
	}
	for _, tc := range it.Tools {
		if strings.Contains(strings.ToLower(tc.Name+" "+tc.Target+" "+tc.Output+" "+tc.DiffFile), q) {
			return true
		}
	}
	return false
}

func renderChatUserBubble(cx *core.Scope, a *App, chatCtrl *ChatSessionController, itemFn func() ChatTurnItem, termFn func() AggregatedTerminal, onSwitchToVT func()) core.Node {
	it0 := itemFn()
	// A message just sent rises into place; history and re-mounts stay still.
	var arrive, arriveScale *core.AnimatedStyle
	if it0.Optimistic && chatCtrl != nil && chatCtrl.claimEntrance(it0.ID) && !ui.ReduceMotion(cx) {
		op := core.NewAnimatedValue(cx, 0)
		y := core.NewAnimatedValue(cx, 18)
		sc := core.NewAnimatedValue(cx, 0.94)
		cx.StartAnimation(core.Parallel(
			core.Timing(op, 1, core.TimingConfig{Duration: 180 * time.Millisecond, Easing: chatEaseOut}),
			core.Spring(y, 0, chatArriveSpring),
			core.Spring(sc, 1, chatArriveSpring),
		), nil)
		arrive = &core.AnimatedStyle{Opacity: op, TranslateY: y}
		arriveScale = &core.AnimatedStyle{Scale: sc} // on the bubble itself, which sits at the row's right edge
	}
	return chat.Message{
		Outgoing: true,
		Children: []core.Node{
			core.View{
				TestID: "chat-user-" + it0.ID,
				// The row spans the conversation so the bubble's width cap is bounded by the screen; left to
				// shrink to its text, Android measured long messages wider than the phone and clipped them.
				Style: core.Style{Width: core.Pct(100), Padding: core.Edges{Left: 32}, AlignItems: core.AlignEnd, Gap: core.Points(4), Animated: arrive},
				Children: []core.Node{
					// Pictures sent with the message sit above its text; a tap opens one full screen.
					renderChatImageStrip(cx, a, chatCtrl, "chat-user-images-"+it0.ID, func() []ChatImage { return itemFn().Images }, core.AlignEnd),
					core.Show{When: func() bool { return userBubbleVisible(itemFn()) }, Then: func(cx *core.Scope) core.Node {
						return core.View{
							TestID:      "chat-user-bubble-" + it0.ID,
							Selectable:  !pickTextByLongPress,
							OnLongPress: func(core.PressEvent) { a.openTextPick(cx, tr().SessionSelectText(), userBubbleText(itemFn()), false) },
							Style:       core.Style{Animated: arriveScale},
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{
									FlexShrink:   core.Shrink(1),
									MinWidth:     core.Pt(0),
									MaxWidth:     core.Pt(540),
									Background:   pal.SurfaceRaised,
									BorderWidth:  1,
									BorderColor:  pal.Border,
									CornerRadius: 16,
									Padding:      core.Symmetric(core.Points(10), core.Points(14)),
									Gap:          core.Points(4),
								}
							},
							Children: []core.Node{
								core.Show{
									When: func() bool { return userBubbleHeader(itemFn()) != "" },
									Then: func(cx *core.Scope) core.Node {
										return core.Text{
											TestID:      "chat-user-header-" + it0.ID,
											MaxLines:    1,
											Selectable:  core.SelectableOff,
											ContentFunc: func() string { return userBubbleHeader(itemFn()) },
											StyleFunc: func() core.Style {
												pal := a.paletteOf(cx)
												return core.Style{
													Color:      pal.TextMuted,
													FontSize:   Tokens.FontMonoMeta,
													FontWeight: core.FontWeightMedium,
													FontFamily: core.FontMonospace,
												}
											},
										}
									},
								},
								core.Text{
									Selectable:  chatSelectable(),
									ContentFunc: func() string { return userBubbleText(itemFn()) },
									StyleFunc: func() core.Style {
										pal := a.paletteOf(cx)
										fs := a.BodyFontSize()
										return core.Style{
											Color:          pal.Text,
											SelectionColor: pal.AccentSoft,
											FontSize:       fs,
											LineHeight:     fs + 7,
											FontFamily:     a.BodyFontFamily(),
										}
									},
								},
								core.Show{
									When: func() bool {
										if !itemFn().Optimistic {
											return false
										}
										_, ok := chatCtrl.pendingDelivery(it0.ID)
										return ok
									},
									Then: func(cx *core.Scope) core.Node {
										return deliveryBadge(cx, a, chatCtrl, it0.ID, termFn, onSwitchToVT)
									},
								},
							},
						}
					}},
					// When it was sent, then a quiet 1-tap copy, below the outgoing message.
					core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
						chatTimeText(cx, a, "chat-user-time-"+it0.ID, itemFn),
						chat.Actions{
							TestID: "chat-user-actions-" + it0.ID,
							Text:   func() string { return userBubbleText(itemFn()) },
						},
					}},
				},
			},
		},
	}
}

func renderToolIndicator(cx *core.Scope, a *App, tool func() ChatToolCall, isLive func() bool) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		t := tool()
		// The row's own icon says what kind of step it is; a spinner or a cross takes its place while
		// it runs or once it failed.
		icon, label := toolKindIcon(t), tr().SessionToolNoResult()
		ink := func() core.Color { return a.paletteOf(cx).TextMuted }
		switch {
		case t.IsError:
			icon, label = lucide.X, tr().SessionToolFailed()
			ink = func() core.Color { return a.paletteOf(cx).Danger }
		case t.HasResult || t.Output != "":
			label = tr().SessionToolDone()
			ink = func() core.Color { return a.paletteOf(cx).TextSecondary }
		case isLive():
			return ui.Spinner{Size: 14, Variant: ui.SpinnerSpokes, Label: tr().SessionToolRunning(), Tint: func() core.Color { return a.paletteOf(cx).Running }}
		}
		return core.View{Accessible: true, Label: label, Children: []core.Node{ui.Icon(icon, 14, ink)}}
	})
}

type indexedChatTool struct {
	Key   string
	Index int
	Tool  ChatToolCall
}

// renderOpenSubagentRow is the row that opens the chat of the subagent an Agent call started, shown
// once the machine has shown it has a transcript. In a tool card it sits under a separator; under a
// collapsed group's summary it stands on its own.
func renderOpenSubagentRow(cx *core.Scope, a *App, chatCtrl *ChatSessionController, testID string, tc func() ChatToolCall, inCard bool) core.Node {
	opener := func() func() {
		t := tc()
		if t.AgentID == "" {
			return nil
		}
		return chatCtrl.subagentOpener(t.AgentID, nonEmpty(t.Target, tr().SessionSubagent()))
	}
	return core.Show{
		When: func() bool { return opener() != nil },
		Then: func(cx *core.Scope) core.Node {
			label := tr().SessionViewSubagentChat()
			if !inCard {
				label += " · " + singleLineClip(nonEmpty(tc().Target, tr().SessionSubagent()), 40)
			}
			return core.View{
				TestID: testID,
				Role:   core.RoleButton,
				Label:  label,
				OnPress: func(core.PressEvent) {
					if open := opener(); open != nil {
						playSelectionHaptic(cx)
						open()
					}
				},
				StyleFunc: func() core.Style {
					st := core.Style{
						Direction:  core.Row,
						AlignItems: core.AlignCenter,
						Gap:        core.Points(6),
						MinHeight:  core.Pt(Tokens.SizeTouch),
						Padding:    core.Symmetric(0, core.Points(12)),
					}
					if inCard {
						st.Borders = core.Edges{Top: 1}
						st.BorderColor = a.paletteOf(cx).Separator
					} else {
						st.Padding = core.Symmetric(0, core.Points(2))
					}
					return st
				},
				Children: []core.Node{
					core.Text{
						Content:  label,
						MaxLines: 1,
						StyleFunc: func() core.Style {
							return core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Color: a.paletteOf(cx).Accent, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightMedium}
						},
					},
					ui.Icon(lucide.ChevronRight, 12, func() core.Color { return a.paletteOf(cx).Accent }),
				},
			}
		},
	}
}

func renderToolDiffBlock(_ *core.Scope, tc ChatToolCall, maxH core.Points) core.Node {
	oldVal := tc.DiffOld
	newVal := tc.DiffNew
	patchVal := tc.DiffPatch
	lang := tc.DiffFile
	if lang == "" {
		lang = tc.Target
	}
	dv := diff.View{
		Language:   lang,
		Unified:    true,
		SoftWrap:   true,
		Selectable: true,
		FontSize:   Tokens.FontMonoMeta,
		LineHeight: 18,
	}
	if patchVal != "" {
		dv.Patch = func() string { return patchVal }
	} else {
		dv.OldValue = func() string { return oldVal }
		dv.NewValue = func() string { return newVal }
	}
	return core.Scroll{
		Style:    core.Style{MaxHeight: core.Pt(maxH), FlexShrink: core.Shrink(1), CornerRadius: Tokens.RadiusKey, Overflow: core.Hidden},
		Children: []core.Node{dv},
	}
}

// renderChatMarker draws a divider for a conversation event: compacted, or context cleared.
func renderChatMarker(cx *core.Scope, a *App, it ChatTurnItem) core.Node {
	rule := func() core.Node {
		return core.View{StyleFunc: func() core.Style {
			return core.Style{FlexGrow: 1, Height: core.Pt(1), Background: a.paletteOf(cx).Border}
		}}
	}
	return core.View{
		TestID: "chat-marker-" + it.ID,
		Role:   core.RoleStatus,
		Style:  core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: core.Points(10), Padding: core.Symmetric(core.Points(6), 0)},
		Children: []core.Node{
			rule(),
			core.Text{
				Content: it.Text,
				StyleFunc: func() core.Style {
					return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: Tokens.FontCaption}
				},
			},
			rule(),
		},
	}
}

// readableToolDetail is a tool's detail line in words: its summary when that is prose, never a
// raw parameter object, and nothing when it only repeats the target.
func readableToolDetail(tc ChatToolCall) string {
	d := strings.TrimSpace(tc.InputSummary)
	if d == "" || strings.HasPrefix(d, "{") || strings.HasPrefix(d, "[") || d == strings.TrimSpace(tc.Target) {
		return ""
	}
	return d
}

func renderChatToolGroup(
	cx *core.Scope,
	a *App,
	chatCtrl *ChatSessionController,
	highlighter textview.Highlighter,
	itemFn func() ChatTurnItem,
	isLive func() bool,
	onOpenDiff func(title string, tc ChatToolCall),
) core.Node {
	groupID := itemFn().ID
	// Several steps in a row start collapsed to one summary line ("执行了 3 条命令，编辑了 2 个文件");
	// tapping it lists them. A single step shows as its own card.
	stepsKey := groupID + "#steps"
	multi := func() bool { return len(itemFn().Tools) >= 2 }
	listed := func() bool { return !multi() || chatCtrl.IsExpanded(stepsKey) }
	summaryScale := newPressScale(cx)
	return core.View{
		Style: core.Style{Gap: core.Points(5)},
		Children: []core.Node{
			core.Show{
				When: multi,
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID:      "chat-tool-summary-" + groupID,
						Role:        core.RoleButton,
						OnPressDown: func(core.PressEvent) { pressSpringTo(cx, summaryScale, 0.985) },
						OnPressUp:   func(core.PressEvent) { pressSpringTo(cx, summaryScale, 1.0) },
						OnPress: func(core.PressEvent) {
							pressSpringTo(cx, summaryScale, 1.0)
							playSelectionHaptic(cx)
							animateSpringLayout(cx)
							chatCtrl.ToggleExpanded(stepsKey)
						},
						Style: core.Style{
							Direction:  core.Row,
							AlignItems: core.AlignCenter,
							Gap:        core.Points(6),
							MinHeight:  core.Pt(28),
							Padding:    core.Symmetric(core.Points(2), core.Points(2)),
						},
						Children: []core.Node{
							core.Dynamic(func(cx *core.Scope) core.Node {
								icon := lucide.ChevronRight
								if chatCtrl.IsExpanded(stepsKey) {
									icon = lucide.ChevronDown
								}
								return ui.Icon(icon, 12, func() core.Color { return a.paletteOf(cx).TextMuted })
							}),
							core.Text{
								MaxLines:    2,
								ContentFunc: func() string { return stepSummary(itemFn().Tools) },
								StyleFunc: func() core.Style {
									pal := a.paletteOf(cx)
									col := pal.TextSecondary
									if isLive() {
										col = pal.Accent
									}
									return core.Style{Color: col, FontSize: Tokens.FontCaption, FontWeight: core.FontWeightMedium, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
								},
							},
						},
					}
				},
			},
			// A collapsed group still offers the chats of the subagents its Agent calls started.
			core.Show{When: func() bool { return !listed() }, Then: func(cx *core.Scope) core.Node {
				return core.Each(
					func() []indexedChatTool {
						var out []indexedChatTool
						for i, tc := range itemFn().Tools {
							if tc.AgentID != "" {
								out = append(out, indexedChatTool{Key: fmt.Sprintf("%s#%d", groupID, i), Index: i, Tool: tc})
							}
						}
						return out
					},
					func(it indexedChatTool) string { return it.Key },
					func(cx *core.Scope, entryFn func() indexedChatTool, _ func() int) core.Node {
						tc := func() ChatToolCall { return entryFn().Tool }
						return renderOpenSubagentRow(cx, a, chatCtrl, fmt.Sprintf("chat-open-subagent-%s-%d", groupID, entryFn().Index), tc, false)
					},
				)
			}},
			core.Show{When: listed, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Gap: core.Points(5)}, Children: []core.Node{core.Each(
					func() []indexedChatTool {
						tools := itemFn().Tools
						out := make([]indexedChatTool, len(tools))
						for i, tc := range tools {
							out[i] = indexedChatTool{
								Key:   fmt.Sprintf("%s#%d", groupID, i),
								Index: i,
								Tool:  tc,
							}
						}
						return out
					},
					func(it indexedChatTool) string { return it.Key },
					func(cx *core.Scope, entryFn func() indexedChatTool, _ func() int) core.Node {
						initEntry := entryFn()
						expandKey := initEntry.Key
						testID := fmt.Sprintf("chat-tool-%s-%d", groupID, initEntry.Index)
						openDiffID := fmt.Sprintf("chat-open-diff-%s-%d", groupID, initEntry.Index)
						getTC := func() ChatToolCall { return entryFn().Tool }
						scale := newPressScale(cx)

						return core.View{
							StyleFunc: func() core.Style {
								pal := a.paletteOf(cx)
								return core.Style{
									Background:   pal.Surface,
									BorderWidth:  1,
									BorderColor:  pal.Border,
									CornerRadius: core.Points(12),
									Overflow:     core.Hidden,
								}
							},
							Children: []core.Node{
								core.View{
									TestID:      testID,
									Role:        core.RoleButton,
									OnPressDown: func(core.PressEvent) { pressSpringTo(cx, scale, 0.985) },
									OnPressUp:   func(core.PressEvent) { pressSpringTo(cx, scale, 1.0) },
									OnPress: func(core.PressEvent) {
										pressSpringTo(cx, scale, 1.0)
										playSelectionHaptic(cx)
										animateSpringLayout(cx)
										chatCtrl.ToggleExpanded(expandKey)
									},
									Style: core.Style{
										Direction:  core.Row,
										AlignItems: core.AlignCenter,
										Gap:        Tokens.Space2,
										MinHeight:  core.Pt(Tokens.SizeTouch),
										Padding:    core.Symmetric(Tokens.Space2, core.Points(12)),
										Animated:   pressAnimStyle(scale),
									},
									Children: []core.Node{
										renderToolIndicator(cx, a, getTC, isLive),
										core.Text{
											MaxLines:    1,
											ContentFunc: func() string { return singleLineClip(toolKindLabel(getTC()), 24) },
											StyleFunc: func() core.Style {
												pal := a.paletteOf(cx)
												fg := pal.Text
												if getTC().IsError {
													fg = pal.Danger
												}
												return core.Style{
													FlexShrink: core.NoShrink,
													Color:      fg,
													FontSize:   Tokens.FontCaption,
													FontWeight: core.FontWeightSemibold,
												}
											},
										},
										core.Text{
											MaxLines:    1,
											ContentFunc: func() string { return toolRowTarget(getTC(), chatCtrl.Items) },
											StyleFunc: func() core.Style {
												pal := a.paletteOf(cx)
												return core.Style{
													FlexGrow:   1,
													FlexShrink: core.Shrink(1),
													MinWidth:   core.Pt(0),
													Color:      pal.TextSecondary,
													FontSize:   Tokens.FontMonoMeta,
													FontFamily: core.FontMonospace,
												}
											},
										},
										// Quiet Studio DIFF capsule indicator when tool modified code
										core.Show{
											When: func() bool { return getTC().HasDiff() },
											Then: func(cx *core.Scope) core.Node {
												return core.View{
													StyleFunc: func() core.Style {
														pal := a.paletteOf(cx)
														return core.Style{
															FlexShrink:   core.NoShrink,
															Background:   pal.RunningSoft,
															CornerRadius: core.Points(4),
															Padding:      core.Symmetric(core.Points(2), core.Points(6)),
														}
													},
													Children: []core.Node{
														core.Text{
															Content: "DIFF",
															StyleFunc: func() core.Style {
																return core.Style{
																	Color:      a.paletteOf(cx).Running,
																	FontSize:   core.Points(10),
																	FontWeight: core.FontWeightSemibold,
																	FontFamily: core.FontMonospace,
																}
															},
														},
													},
												}
											},
										},
										core.Show{
											When: func() bool { return chatCtrl.IsExpanded(expandKey) },
											Then: func(cx *core.Scope) core.Node {
												return core.Icon{
													SVG: iconChevronD,
													StyleFunc: func() core.Style {
														return core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink, Color: a.paletteOf(cx).TextMuted}
													},
												}
											},
											Else: func(cx *core.Scope) core.Node {
												return core.Icon{
													SVG: iconChevronR,
													StyleFunc: func() core.Style {
														return core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink, Color: a.paletteOf(cx).TextMuted}
													},
												}
											},
										},
									},
								},
								// An Agent call opens the chat of the subagent it started.
								renderOpenSubagentRow(cx, a, chatCtrl, fmt.Sprintf("chat-open-subagent-%s-%d", groupID, initEntry.Index), getTC, true),
								// Pictures the step brought back, such as a screenshot it took or an image it read.
								core.Show{
									When: func() bool { return len(toolImages(getTC())) > 0 },
									Then: func(cx *core.Scope) core.Node {
										return core.View{
											Style: core.Style{Padding: core.Edges{Left: 12, Right: 12, Bottom: 10}},
											Children: []core.Node{
												renderChatImageStrip(cx, a, chatCtrl, fmt.Sprintf("chat-tool-images-%s-%d", groupID, initEntry.Index), func() []ChatImage { return toolImages(getTC()) }, core.AlignStart),
											},
										}
									},
								},
								core.Show{
									When: func() bool { return chatCtrl.IsExpanded(expandKey) },
									Then: func(cx *core.Scope) core.Node {
										return core.View{
											StyleFunc: func() core.Style {
												pal := a.paletteOf(cx)
												return core.Style{
													Padding:     core.All(core.Points(12)),
													Borders:     core.Edges{Top: 1},
													BorderColor: pal.Separator,
													Gap:         core.Points(6),
												}
											},
											Children: []core.Node{
												// Inline syntax-highlighted Unified Diff + Fullscreen Diff Sheet launcher!
												core.Show{
													When: func() bool { return getTC().HasDiff() },
													Then: func(cx *core.Scope) core.Node {
														tc := getTC()
														return core.View{
															Style: core.Style{Gap: core.Points(6)},
															Children: []core.Node{
																core.View{
																	Style: core.Style{
																		Direction:      core.Row,
																		AlignItems:     core.AlignCenter,
																		JustifyContent: core.JustifySpaceBetween,
																	},
																	Children: []core.Node{
																		core.Text{
																			MaxLines: 1,
																			ContentFunc: func() string {
																				t := getTC()
																				if t.DiffFile != "" {
																					return shortPath(t.DiffFile)
																				}
																				return t.Target
																			},
																			StyleFunc: func() core.Style {
																				return core.Style{
																					FlexGrow:   1,
																					FlexShrink: core.Shrink(1),
																					MinWidth:   core.Pt(0),
																					Color:      a.paletteOf(cx).TextSecondary,
																					FontSize:   Tokens.FontMonoMeta,
																					FontFamily: core.FontMonospace,
																				}
																			},
																		},
																		FilterPill(cx, a, openDiffID, func() string { return tr().SessionFullscreenDiff() }, func() bool { return true }, nil, func() {
																			if onOpenDiff != nil {
																				t := getTC()
																				title := t.Target
																				if t.DiffFile != "" {
																					title = shortPath(t.DiffFile)
																				}
																				if title == "" {
																					title = t.Name + " Diff"
																				}
																				onOpenDiff(title, t)
																			}
																		}),
																	},
																},
																renderToolDiffBlock(cx, tc, 240),
															},
														}
													},
												},
												core.Show{
													When: func() bool { return !getTC().HasDiff() && readableToolDetail(getTC()) != "" },
													Then: func(cx *core.Scope) core.Node {
														return core.Text{
															ContentFunc: func() string { return readableToolDetail(getTC()) },
															StyleFunc: func() core.Style {
																pal := a.paletteOf(cx)
																return core.Style{
																	Color:      pal.TextMuted,
																	FontSize:   Tokens.FontMonoMeta,
																	FontFamily: core.FontMonospace,
																}
															},
														}
													},
												},
												core.Show{
													When: func() bool { return !getTC().HasDiff() || getTC().Output != "" },
													Then: func(cx *core.Scope) core.Node {
														return core.Dynamic(func(cx *core.Scope) core.Node {
															tc := getTC()
															out := tc.Output
															if !tc.IsError && out != "" && len(out) <= 16*1024 {
																if lang := toolOutputLanguage(tc); lang != "" {
																	return core.Scroll{
																		Style: core.Style{MaxHeight: core.Pt(240), FlexShrink: core.Shrink(1)},
																		Children: []core.Node{core.View{
																			OnLongPress: func(core.PressEvent) { a.openTextPick(cx, tr().SessionToolOutput(), getTC().Output, true) },
																			Children: []core.Node{ui.TextView{
																				MarkdownFunc: func() string { return fencedCodeMarkdown(lang, getTC().Output) },
																				Highlighter:  highlighter,
																				Selectable:   !pickTextByLongPress,
																				Options:      textview.Options{NoMath: true, NoHTML: true},
																				StyleOf: func(part textview.Part) core.Style {
																					pal := a.paletteOf(cx)
																					switch part {
																					case textview.PartRoot:
																						return core.Style{Gap: 0}
																					case textview.PartCodeBlock:
																						return core.Style{Background: pal.Bg, BorderColor: pal.Separator, CornerRadius: Tokens.RadiusKey}
																					case textview.PartCodeBlockScroll:
																						return core.Style{Padding: core.Symmetric(8, 10)}
																					case textview.PartCodeBlockCode:
																						return core.Style{FontSize: Tokens.FontMonoMeta, LineHeight: 18}
																					}
																					return core.Style{}
																				},
																				CodeBlockActions: []textview.CodeAction{
																					{ID: textview.CopyAction, Label: tr().CommonCopy()},
																				},
																			}}},
																		},
																	}
																}
															}
															return core.View{
																TestID:      "chat-tool-output",
																Selectable:  !pickTextByLongPress,
																OnLongPress: func(core.PressEvent) { a.openTextPick(cx, tr().SessionToolOutput(), getTC().Output, true) },
																Children: []core.Node{
																	core.Text{
																		Selectable: chatSelectable(),
																		ContentFunc: func() string {
																			curOut := getTC().Output
																			if curOut == "" {
																				if getTC().HasResult {
																					return tr().SessionNoOutput()
																				}
																				return tr().SessionNoOutputYet()
																			}
																			return curOut
																		},
																		StyleFunc: func() core.Style {
																			pal := a.paletteOf(cx)
																			fg := pal.TextSecondary
																			if getTC().IsError {
																				fg = pal.Danger
																			}
																			return core.Style{
																				Color:          fg,
																				SelectionColor: pal.AccentSoft,
																				FontSize:       Tokens.FontMonoMeta,
																				FontFamily:     core.FontMonospace,
																			}
																		},
																	},
																},
															}
														})
													},
												},
											},
										}
									},
								},
							},
						}
					},
				),
				}}
			}},
		},
	}
}

func renderChatAssistantCard(
	cx *core.Scope,
	a *App,
	highlighter textview.Highlighter,
	itemFn func() ChatTurnItem,
	termFn func() AggregatedTerminal,
	streamingFn func() bool,
	onQuoteReply func(string),
) core.Node {
	cardID := itemFn().ID

	return core.View{TestID: "chat-assistant-" + cardID,
		OnLongPress: func(core.PressEvent) { a.openTextPick(cx, tr().SessionSelectText(), userBubbleText(itemFn()), false) },
		Style:       core.Style{MinWidth: core.Pt(0), Gap: 4, Padding: core.Edges{Top: 4, Bottom: 6}},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				isStreaming := streamingFn != nil && streamingFn()
				return ui.TextView{
					MarkdownFunc: func() string { return itemFn().Text },
					Highlighter:  highlighter,
					Selectable:   !pickTextByLongPress,
					Options:      textview.Options{Streaming: isStreaming},
					StyleOf: func(part textview.Part) core.Style {
						pal := a.paletteOf(cx)
						fs := a.BodyFontSize()
						monoFS := core.Points(a.vtFontSize.Get())
						switch part {
						case textview.PartRoot:
							return core.Style{FontSize: fs, LineHeight: fs + 8, Color: pal.Text, SelectionColor: pal.AccentSoft, FontFamily: a.BodyFontFamily()}
						case textview.PartCodeBlock:
							return core.Style{Background: pal.Surface, BorderWidth: 1, BorderColor: pal.Border, CornerRadius: Tokens.RadiusCtrl}
						case textview.PartCodeBlockCode:
							return core.Style{FontSize: monoFS, LineHeight: monoFS + 7, SelectionColor: pal.AccentSoft, FontFamily: a.MonoFontFamily()}
						case textview.PartCode:
							return core.Style{FontFamily: a.MonoFontFamily()}
						}
						return core.Style{}
					},
					CodeBlockActions: []textview.CodeAction{
						{ID: textview.CopyAction, Label: tr().CommonCopy()},
					},
					RenderCodeBlockAction: func(_ *core.Scope, act textview.CodeBlockAction) core.Node {
						return core.Text{
							ContentFunc: func() string {
								if act.Done() {
									return tr().SessionCopiedCheck()
								}
								return tr().CommonCopy()
							},
						}
					},
					OnLinkPress: func(ev textview.LinkPressEvent) {
						u := strings.TrimSpace(ev.URL)
						if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
							if cx != nil {
								cx.OpenURL(u, nil)
							}
						} else if u != "" && cx != nil {
							cx.SetClipboard(u)
							a.notifyToastWithKind(tr().SessionCopiedLink(u), toastSuccess)
						}
					},
				}
			}),
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
				core.Text{MaxLines: 1, ContentFunc: func() string {
					// The same short name as the composer's model chip, so one model reads one way.
					if model := itemFn().Model; model != "" {
						if short := ShortModelLabel(model); short != "" {
							return short
						}
						return model
					}
					return termFn().Terminal.AppName()
				}, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), FontSize: Tokens.FontMonoMeta}, StyleFunc: ui.Colored(func() core.Color { return a.paletteOf(cx).TextMuted })},
				chatTimeText(cx, a, "chat-time-"+cardID, itemFn),
				chat.Actions{
					TestID: "chat-actions-" + cardID,
					Text:   func() string { return itemFn().Text },
					Children: func() []core.Node {
						if onQuoteReply == nil {
							return nil
						}
						return []core.Node{
							chat.IconAction{
								TestID: "chat-quote-" + cardID,
								Label:  tr().SessionQuoteReply(),
								Icon:   func() *core.SVG { return iconQuote },
								OnPress: func() {
									playSelectionHaptic(cx)
									onQuoteReply(itemFn().Text)
								},
							},
						}
					}(),
				},
			}},
		},
	}
}

// chatTimeText is a message's time in the muted meta style, or nothing when the transcript
// keeps no times.
func chatTimeText(cx *core.Scope, a *App, testID string, itemFn func() ChatTurnItem) core.Node {
	return core.Show{
		When: func() bool { return !itemFn().At.IsZero() },
		Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID:      testID,
				MaxLines:    1,
				Selectable:  core.SelectableOff,
				ContentFunc: func() string { return chatTimeLabel(itemFn().At, time.Now()) },
				Style:       core.Style{FlexShrink: core.Shrink(0), FontSize: Tokens.FontMonoMeta, FontFamily: core.FontMonospace},
				StyleFunc:   ui.Colored(func() core.Color { return a.paletteOf(cx).TextMuted }),
			}
		},
	}
}

// distanceFromLatest is how far the scroll view rests above the end of its content.
func distanceFromLatest(ev core.ScrollEvent) core.Points {
	return ev.ContentSize.Height - ev.Offset.Y - ev.Size.Height
}
