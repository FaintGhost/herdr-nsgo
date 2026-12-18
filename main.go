// Command herdr-nsgo is a cross-platform mobile and desktop client for herdr-core:
// concurrent multi-instance SSH + framed binary VT multiplexing, Agent semantic approval
// cards, TOFU security pinning, and Quiet Studio Light/Dark design system.
package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"
)

func main() {
	// The system may start the app just for a background check, before any view (background_alerts.go).
	core.OnBackgroundRefresh(backgroundCheck)
	nsgo.Run(Root)
}

const (
	maxWarmChatControllers = 6
	maxPrefetchedSessions  = 8
	prefetchTTL            = 60 * time.Second
)

// uiController owns reactive navigation, modal state, and the active SessionTerminal / ChatSessionController lifecycle.
type uiController struct {
	app    *App
	rootCx *core.Scope // the root scope: layout animations go to its tree
	// sessionMountKey is the session the mounted session page was built for: its MatchID names it,
	// and switching sessions inside the page keeps the page. openedFromRow asks that page to fade
	// its content in once it has opened out of the row.
	sessionMountKey TermKey
	openedFromRow   bool
	launch          launchRise           // the home screen's rise at launch, spent by the first one
	activeTab       *core.Signal[string] // home, inbox, instances
	activeSession   *core.Signal[TermKey]
	activeTerm      *core.Signal[*SessionTerminal]
	activeChat      *core.Signal[*ChatSessionController]
	// subagentChat is the subagent chat open over the session's, read-only, or nil.
	subagentChat    *core.Signal[*subagentChat]
	sessionMode     *core.Signal[string] // "chat" or "vt"
	sessionModes    map[TermKey]string   // per-session remembered mode during app session
	autoTerminal    map[TermKey]string   // sessions shown as terminal because they have no transcript -> reason
	subPage         *core.Signal[string] // "", settings, tokens
	showNewSession  *core.Signal[bool]
	failoverToastAt map[string]time.Time // CanonicalID -> last relay-fallback notice
	showAddInstance *core.Signal[bool]
	editingHost     *core.Signal[hc.Host]
	suggestedFrom   *core.Signal[Suggestion] // the relay suggestion the add form was opened from
	attachGen       atomic.Uint64
	attachBusy      atomic.Uint64 // the attach generation with no answer yet, the deferred first attach included; 0 when none

	// Warm in-memory ChatSessionController LRU for 0ms parent<->child & recent session switching.
	warmChats     map[TermKey]*ChatSessionController
	warmOrder     []TermKey
	pendingAttach func() // chat mode's deferred first VT attach until it fires; the switch to the terminal fires it early
	// pageDepthShown is the depth (pageDepth) of the full-screen page last shown, to tell going deeper from going back.
	pageDepthShown int

	// Off-UI-thread prefetched transcripts for child sub-sessions / parent session.
	prefetchMu    sync.Mutex
	warmPrefetch  map[TermKey]prefetchedTranscript
	prefetchInFly map[TermKey]bool
}

// Root is the NSGo entry point.
func Root(cx *core.Scope) core.Node {
	return RootWithApp(cx, NewApp(cx))
}

// RootWithApp builds the complete responsive shell bound to app (also used by nsgotest).
func RootWithApp(cx *core.Scope, app *App) core.Node {
	node, _ := rootWithController(cx, app)
	return node
}

// vtInitialHistory is how many history lines a terminal attach asks for first: a few screens,
// about 30 KB, so a long link shows the terminal quickly. Scrolling up loads more (doubling).
const vtInitialHistory = 300

func rootWithController(cx *core.Scope, app *App) (core.Node, *uiController) {
	registerAppFonts(cx)
	u := &uiController{
		app:             app,
		rootCx:          cx,
		activeTab:       core.NewSignal(cx, "home"),
		activeSession:   core.NewSignal(cx, TermKey{}),
		activeTerm:      core.NewSignal[*SessionTerminal](cx, nil),
		activeChat:      core.NewSignal[*ChatSessionController](cx, nil),
		subagentChat:    core.NewSignal[*subagentChat](cx, nil),
		sessionMode:     core.NewSignal(cx, "chat"),
		sessionModes:    make(map[TermKey]string),
		autoTerminal:    make(map[TermKey]string),
		subPage:         core.NewSignal(cx, ""),
		showNewSession:  core.NewSignal(cx, false),
		showAddInstance: core.NewSignal(cx, false),
		editingHost:     core.NewSignal(cx, hc.Host{UseLocalKey: true}),
		suggestedFrom:   core.NewSignal(cx, Suggestion{}),
		warmChats:       make(map[TermKey]*ChatSessionController),
		warmPrefetch:    make(map[TermKey]prefetchedTranscript),
		prefetchInFly:   make(map[TermKey]bool),
	}

	u.followTranscriptAvailability(cx)

	app.OnPoolSync(func() {
		cur := u.activeSession.Get()
		// Seamless direct <-> relay hot-switch: if the currently viewed session migrated
		// between a direct core (macmini::t1) and a federated relay (kr::mac-mini/t1),
		// rebind activeSession, ChatSessionController, and VT stream in place with zero flicker.
		if cur != (TermKey{}) {
			if nextKey, nextTerm, migrated := app.ResolveRouteKey(cur); migrated {
				u.migrateActiveSession(cur, nextKey, nextTerm)
				cur = nextKey
			}
		}
		// Proactively inspect up to 4 blocked terminals for Home/Inbox compact expand toggles.
		inspected := 0
		for _, it := range app.aggTerms.GetUntracked() {
			if it.Terminal.StateWord() != "blocked" {
				app.ClearPromptCache(it.Key)
			} else if inspected < 4 {
				app.InspectPrompt(it.Key, it.Terminal, false)
				inspected++
			}
		}
		if cur == (TermKey{}) {
			return
		}
		if chat := u.activeChat.Get(); chat != nil {
			chat.RefreshAsync()
		}
		// If a session auto-opened in VT before terminal metadata arrived (e.g. cold reconnect
		// or freshly spawned agent) and the user never manually chose VT, upgrade to Chat mode.
		if u.sessionMode.Get() == "vt" {
			if _, explicit := u.sessionModes[cur]; !explicit && u.autoTerminal[cur] == "" {
				if at, ok := app.FindTerminal(cur); ok && IsAgentTerminal(at.Terminal) {
					u.sessionMode.Set("chat")
				}
			}
		}
		// Re-attach VT live ANSI stream automatically after SSH reconnects so VT never stays
		// frozen on a dead stream or temporary plain-text read fallback.
		// A finished terminal has no stream to come back to: reattaching only fails again.
		finished := false
		if at, ok := app.FindTerminal(cur); ok && at.Terminal.Finished() {
			finished = true
		}
		if st := u.activeTerm.Get(); st != nil && !finished && !isAway() && !st.Attached() && u.attachBusy.Load() == 0 && app.clientForKey(cur) != nil {
			st.ReattachIfDetached(app.vtFontSize.Get())
		}
	})

	// Open session directly when user taps a system notification (closing any open sheets).
	app.OnNotificationOpen(func(k TermKey) {
		app.post(func() {
			u.showNewSession.Set(false)
			u.showAddInstance.Set(false)
			u.subPage.Set("")
			u.openSession(cx, k)
		})
	})

	if cx != nil {
		// Release active VT attach stream and warm chat controllers on app exit.
		cx.Cleanup(func() {
			u.closeSession()
			u.closeAllWarmChats()
		})

		// Foreground wakeup & network change fast reconnect (<500ms wakeup target).
		// Ignore brief focus drops (e.g. pulling down the notification shade) when all SSH instances are already online.
		lastLifecycle := core.LifecycleActive
		wasBackground := false
		var inactiveSince time.Time
		// awayGen counts trips to the background, so a timer from an earlier one does nothing.
		awayGen := 0
		cx.Effect(func() {
			lc := cx.Env().Lifecycle()
			switch lc {
			case core.LifecycleBackground:
				if !wasBackground {
					awayGen++
					gen := awayGen
					time.AfterFunc(awayAfter, func() {
						app.post(func() {
							if gen == awayGen && wasBackground {
								u.goAway()
							}
						})
					})
				}
				wasBackground = true
				app.setInFront(false)
				if inactiveSince.IsZero() {
					inactiveSince = time.Now()
				}
			case core.LifecycleInactive:
				if inactiveSince.IsZero() {
					inactiveSince = time.Now()
				}
			case core.LifecycleActive:
				if lastLifecycle != core.LifecycleActive {
					away := time.Duration(0)
					if !inactiveSince.IsZero() {
						away = time.Since(inactiveSince)
					}
					bg := wasBackground
					wasBackground = false
					awayGen++
					inactiveSince = time.Time{}
					u.comeBack(app.vtFontSize.GetUntracked())
					app.setInFront(true)
					app.RefreshNotificationPermission()
					app.resumeKeepAlive()
					didSync := app.OnForegroundResume(bg, away)
					if chat := u.activeChat.Get(); chat != nil {
						if didSync {
							chat.ManualRefreshAsync()
						} else {
							chat.RefreshAsync()
						}
					}
				}
			}
			lastLifecycle = lc
		})
		var lastNet core.Network
		var netSeen bool
		cx.OnNetworkChange(func(n core.Network) {
			if !netSeen {
				netSeen = true
				lastNet = n
				if app.HasOfflineEnabledInstance() {
					app.BeginResumeSync()
				}
				return
			}
			if n == lastNet && !app.HasOfflineEnabledInstance() {
				return
			}
			lastNet = n
			app.BeginResumeSync()
		})

		// Native Android hardware/gesture back press handling.
		cx.OnBackPress(func() bool {
			if u.subagentChat.Get() != nil {
				u.closeSubagent()
				return true
			}
			if u.showNewSession.Get() {
				u.showNewSession.Set(false)
				return true
			}
			if u.showAddInstance.Get() {
				u.showAddInstance.Set(false)
				return true
			}
			if sp := u.subPage.Get(); sp == "tokens" || strings.HasPrefix(sp, "settings-") {
				u.subPage.Set("settings")
				return true
			}
			if u.subPage.Get() != "" {
				u.subPage.Set("")
				return true
			}
			if u.activeSession.Get() != (TermKey{}) {
				u.closeSession()
				return true
			}
			return false
		})
	}

	// Render active primary tab content (shared by phone floating shell and wide 280px sidebar).
	tabContent := func(cx *core.Scope, wide bool) core.Node {
		return core.Show{
			When: func() bool { return u.activeTab.Get() == "inbox" },
			Then: func(cx *core.Scope) core.Node { return u.inboxScreen(cx, wide) },
			Else: func(cx *core.Scope) core.Node {
				return core.Show{
					When: func() bool { return u.activeTab.Get() == "instances" },
					Then: func(cx *core.Scope) core.Node { return u.instancesScreen(cx, wide) },
					Else: func(cx *core.Scope) core.Node { return u.homeScreen(cx, wide) },
				}
			},
		}
	}

	// Compact phone shell: primary tab feed with floating glass capsule TabBar overlaid at bottom.
	phoneTabShell := func(cx *core.Scope) core.Node {
		return core.View{
			Style: core.Style{
				Position:   core.Relative,
				FlexGrow:   1,
				FlexShrink: core.Shrink(1),
				MinHeight:  core.Pt(0),
				Width:      core.Pct(100),
				Height:     core.Pct(100),
			},
			Children: []core.Node{
				core.View{
					Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Overflow: core.Hidden},
					Children: []core.Node{
						tabContent(cx, false),
					},
				},
				TabBar(cx, app, u.activeTab),
			},
		}
	}

	isWide := func() bool {
		if cx == nil {
			return false
		}
		return cx.Env().Window().Width >= Tokens.WideBreakpoint
	}

	hasAnyInstance := func() bool {
		return len(app.instances.Get()) > 0 || len(app.Hosts()) > 0
	}

	// A phone opens from its launch screen: cover the first frame with it and let it go (launch.go).
	launches := !ui.ReduceMotion(cx) && !isWide()
	launchCovering := core.NewSignal(cx, launches)
	u.launch.active = launches

	rootView := func(cx *core.Scope) core.Node {
		return core.View{
			StyleFunc: func() core.Style {
				pal := app.paletteOf(cx)
				return core.Style{
					Width:      core.Pct(100),
					Height:     core.Pct(100),
					Background: pal.Bg,
					Position:   core.Relative,
				}
			},
			Children: []core.Node{
				// Main page layer: Settings / Theme / Fonts / Tokens -> Onboarding (if 0 instances) -> Wide Split Pane or Compact Phone Shell
				core.Show{
					When: func() bool { return u.subPage.Get() != "" },
					Then: func(cx *core.Scope) core.Node {
						return core.Dynamic(func(cx *core.Scope) core.Node {
							page := u.subPage.Get()
							depth := pageDepth(page)
							enter := pageEnter(cx, depth >= u.pageDepthShown)
							u.pageDepthShown = depth
							var screen core.Node
							switch page {
							case "tokens":
								screen = u.tokensGalleryScreen(cx)
							case "settings-theme":
								screen = u.settingsThemeScreen(cx)
							case "settings-fonts":
								screen = u.settingsFontsScreen(cx)
							case "settings-snippets":
								screen = u.settingsSnippetsScreen(cx)
							case "settings-key":
								screen = u.settingsKeyScreen(cx)
							case "settings-hosts":
								screen = u.settingsHostsScreen(cx)
							default:
								screen = u.settingsScreen(cx)
							}
							return pageLayer(cx, enter, screen)
						})
					},
					Else: func(cx *core.Scope) core.Node {
						// Back from Settings, the tabs come in from the left; at launch they are just there.
						var enter *core.AnimatedStyle
						if u.pageDepthShown > 0 {
							enter = pageEnter(cx, false)
						}
						u.pageDepthShown = 0
						return pageLayer(cx, enter, core.Show{
							When: func() bool { return !hasAnyInstance() },
							Then: func(cx *core.Scope) core.Node { return u.onboardingScreen(cx) },
							Else: func(cx *core.Scope) core.Node {
								return core.Show{
									When: isWide,
									Then: func(cx *core.Scope) core.Node {
										// Wide >=680px 3-pane layout (56px WideNavRail + 280px Sidebar + Right Live Session Pane)
										return core.View{
											TestID: "split-pane-layout",
											Style:  core.Style{Direction: core.Row, FlexGrow: 1, Width: core.Pct(100), Height: core.Pct(100)},
											Children: []core.Node{
												WideNavRail(cx, app, u.activeTab, func() {
													u.subPage.Set("settings")
												}),
												core.View{
													StyleFunc: func() core.Style {
														pal := app.paletteOf(cx)
														return core.Style{
															Width:       core.Pt(Tokens.SidebarWidth),
															Height:      core.Pct(100),
															Borders:     core.Edges{Right: 1},
															BorderColor: pal.Separator,
															Overflow:    core.Hidden,
														}
													},
													Children: []core.Node{tabContent(cx, true)},
												},
												core.View{
													Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Height: core.Pct(100)},
													Children: []core.Node{
														core.Show{
															When: func() bool { return u.activeSession.Get() != (TermKey{}) },
															Then: func(cx *core.Scope) core.Node { return u.sessionScreen(cx, false) },
															Else: func(cx *core.Scope) core.Node {
																return core.View{
																	Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Padding: core.All(Tokens.Space6)},
																	Children: []core.Node{
																		EmptyStateCard(cx, app, tr().HomePickSessionTitle(), tr().HomePickSessionBody(), "", "", nil),
																	},
																}
															},
														},
													},
												},
											},
										}
									},
									Else: func(cx *core.Scope) core.Node {
										// Compact phone layout: Session pushes full-screen over floating 3-Tab shell
										return core.Show{
											When: func() bool { return u.activeSession.Get() != (TermKey{}) },
											Then: func(cx *core.Scope) core.Node { return u.sessionScreen(cx, true) },
											Else: phoneTabShell,
										}
									},
								}
							},
						})
					},
				},
				// Modal sheets layer
				core.Presence{
					When: u.showNewSession.Get,
					Then: func(cx *core.Scope) core.Node { return u.newSessionSheet(cx) },
				},
				core.Presence{
					When: u.showAddInstance.Get,
					Then: func(cx *core.Scope) core.Node { return u.addInstanceModal(cx) },
				},
				core.Presence{
					When: func() bool { return app.textPick.Get().text != "" },
					Then: func(cx *core.Scope) core.Node { return textPickSheet(cx, app) },
				},
				// Root-level floating toast overlay (zero layout shift across all screens & sheets)
				FloatingToastOverlay(cx, app),
				// The launch screen's hand-over to the app (launch.go), over everything, once.
				core.Show{
					When: launchCovering.Get,
					Then: func(cx *core.Scope) core.Node { return launchCover(cx, func() { launchCovering.Set(false) }) },
				},
			},
		}
	}

	// The whole tree is built in the language on screen and again when it changes (Settings >
	// 语言 or the system's), so every word follows; the controller's state lives above it.
	return core.Dynamic(func(cx *core.Scope) core.Node {
		lang := i18n.Language(cx)
		setShownLang(lang)
		core.Untracked(cx, func() struct{} {
			// A background check words its notifications in it, with no view to ask.
			if v, _ := cx.Storage().GetItem(bgLangKey); v != lang {
				cx.Storage().SetItem(bgLangKey, lang)
			}
			return struct{}{}
		})
		return core.Untracked(cx, func() core.Node { return rootView(cx) })
	}), u
}

// followTranscriptAvailability shows the real terminal while an agent pane has no readable
// transcript, with a one-line reason, and returns to chat once the transcript is found. These
// automatic switches never pin a mode; a mode the user picked always wins.
func (u *uiController) followTranscriptAvailability(cx *core.Scope) {
	cx.Effect(func() {
		chat := u.activeChat.Get()
		if chat == nil {
			return
		}
		reason := chat.NoTranscriptReason()
		if len(chat.SessionChoices()) > 0 {
			// The chat asks which session this pane is; the terminal would hide the question.
			reason = ""
		}
		src := chat.Source()
		key := u.activeSession.GetUntracked()
		if key == (TermKey{}) {
			return
		}
		if _, explicit := u.sessionModes[key]; explicit {
			return
		}
		mode := u.sessionMode.GetUntracked()
		switch {
		case reason != "" && mode == "chat":
			if u.autoTerminal[key] != reason {
				u.app.notifyToastWithKind(reason, toastInfo)
			}
			u.autoTerminal[key] = reason
			u.showMode("vt")
		case reason == "" && (src == SourceJSONL || len(chat.SessionChoices()) > 0) && mode == "vt" && u.autoTerminal[key] != "":
			delete(u.autoTerminal, key)
			u.showMode("chat")
		}
	})
}

func (u *uiController) setSessionMode(mode string) {
	if mode != "chat" && mode != "vt" {
		return
	}
	if u.sessionMode.Get() == mode {
		return
	}
	playSelectionHaptic(u.app.cx)
	if mode != "chat" {
		u.closeSubagent()
	}
	cur := u.activeSession.Get()
	if cur != (TermKey{}) {
		u.sessionModes[cur] = mode
		delete(u.autoTerminal, cur)
	}
	u.showMode(mode)
}

// showMode switches the session body between chat and terminal without recording a choice.
func (u *uiController) showMode(mode string) {
	if u.sessionMode.GetUntracked() == mode {
		return
	}
	u.sessionMode.Set(mode)
	if mode == "vt" {
		if fn := u.pendingAttach; fn != nil {
			fn()
		}
		if st := u.activeTerm.Get(); st != nil && !st.Attached() && u.attachBusy.Load() == 0 {
			st.ReattachIfDetached(u.app.vtFontSize.Get())
		}
		return
	}
	if mode == "chat" {
		if chat := u.activeChat.Get(); chat != nil && chat.Source() == SourceLoading {
			chat.RefreshAsync()
		}
	}
}

func (u *uiController) parkWarmChat(key TermKey, chat *ChatSessionController) {
	if key == (TermKey{}) || chat == nil || chat.isClosed() {
		return
	}
	chat.PauseLoop()
	// The search bar belongs to the session screen, which closes even when the transcript stays warm.
	if chat.searchQuery != nil {
		chat.searchQuery.Set("")
	}
	if u.warmChats == nil {
		u.warmChats = make(map[TermKey]*ChatSessionController)
	}
	if existing, ok := u.warmChats[key]; ok && existing != chat {
		existing.Close()
	}
	u.warmChats[key] = chat
	kept := u.warmOrder[:0]
	for _, k := range u.warmOrder {
		if k != key {
			kept = append(kept, k)
		}
	}
	kept = append(kept, key)
	if len(kept) > maxWarmChatControllers {
		evict := kept[0]
		kept = append([]TermKey(nil), kept[1:]...)
		if old, ok := u.warmChats[evict]; ok {
			delete(u.warmChats, evict)
			old.Close()
		}
	}
	u.warmOrder = kept
}

func (u *uiController) takeWarmChat(key TermKey) *ChatSessionController {
	chat, ok := u.warmChats[key]
	if !ok || chat == nil || chat.isClosed() {
		delete(u.warmChats, key)
		return nil
	}
	delete(u.warmChats, key)
	kept := u.warmOrder[:0]
	for _, k := range u.warmOrder {
		if k != key {
			kept = append(kept, k)
		}
	}
	u.warmOrder = kept
	return chat
}

func (u *uiController) closeAllWarmChats() {
	for k, c := range u.warmChats {
		if c != nil {
			c.Close()
		}
		delete(u.warmChats, k)
	}
	u.warmOrder = nil
}

func (u *uiController) takePrefetched(key TermKey) (prefetchedTranscript, bool) {
	u.prefetchMu.Lock()
	defer u.prefetchMu.Unlock()
	p, ok := u.warmPrefetch[key]
	if !ok {
		return prefetchedTranscript{}, false
	}
	delete(u.warmPrefetch, key)
	if time.Since(p.FetchedAt) > prefetchTTL {
		return prefetchedTranscript{}, false
	}
	return p, true
}

// prefetchRelatedSessions warms child sub-sessions (and parent) off the UI thread after a brief delay
// so the active session gets first crack at the SSH mux while sibling/child switches become 0ms.
func (u *uiController) prefetchRelatedSessions(activeKey TermKey) {
	if u.app == nil || u.app.TranscriptBackend() == nil {
		return
	}
	cur, ok := u.app.FindTerminal(activeKey)
	if !ok {
		return
	}
	var targets []AggregatedTerminal
	seen := map[TermKey]bool{activeKey: true}
	all := u.app.aggTerms.GetUntracked()

	// 1. Direct child sub-sessions of activeKey (highest priority).
	for _, it := range all {
		if it.Key.InstanceID != activeKey.InstanceID || seen[it.Key] {
			continue
		}
		if it.Terminal.Parent != nil && strings.TrimSpace(*it.Terminal.Parent) == activeKey.Addr && IsAgentTerminal(it.Terminal) {
			seen[it.Key] = true
			targets = append(targets, it)
		}
	}
	// 2. Parent session if activeKey is itself a child sub-session.
	if cur.Terminal.Parent != nil {
		if pAddr := strings.TrimSpace(*cur.Terminal.Parent); pAddr != "" {
			pk := TermKey{InstanceID: activeKey.InstanceID, Addr: pAddr}
			if !seen[pk] {
				if pt, ok := u.app.FindTerminal(pk); ok && IsAgentTerminal(pt.Terminal) {
					seen[pk] = true
					targets = append(targets, pt)
				}
			}
		}
	}
	if len(targets) == 0 {
		return
	}
	if len(targets) > 3 {
		targets = targets[:3]
	}

	// Skip targets that are already warm in memory or freshly prefetched.
	var toFetch []AggregatedTerminal
	u.prefetchMu.Lock()
	for _, t := range targets {
		if _, isWarm := u.warmChats[t.Key]; isWarm {
			continue
		}
		if p, ok := u.warmPrefetch[t.Key]; ok && time.Since(p.FetchedAt) < prefetchTTL {
			continue
		}
		if u.prefetchInFly[t.Key] {
			continue
		}
		u.prefetchInFly[t.Key] = true
		toFetch = append(toFetch, t)
	}
	u.prefetchMu.Unlock()
	if len(toFetch) == 0 {
		return
	}

	backend := u.app.TranscriptBackend()
	resolver := u.app.transcriptResolver
	snapshots := u.app.snapshots
	gen := u.attachGen.Load()

	time.AfterFunc(220*time.Millisecond, func() {
		defer func() {
			u.prefetchMu.Lock()
			for _, t := range toFetch {
				delete(u.prefetchInFly, t.Key)
			}
			u.prefetchMu.Unlock()
		}()
		if u.attachGen.Load() != gen {
			return
		}
		var wg sync.WaitGroup
		for _, target := range toFetch {
			wg.Add(1)
			go func(at AggregatedTerminal) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				if pref, ok := PrefetchTranscript(ctx, at.Key, at.Terminal, backend, resolver, snapshots); ok {
					u.prefetchMu.Lock()
					if len(u.warmPrefetch) >= maxPrefetchedSessions {
						var oldestKey TermKey
						var oldestAt time.Time
						for k, v := range u.warmPrefetch {
							if oldestKey == (TermKey{}) || v.FetchedAt.Before(oldestAt) {
								oldestKey = k
								oldestAt = v.FetchedAt
							}
						}
						delete(u.warmPrefetch, oldestKey)
					}
					u.warmPrefetch[at.Key] = pref
					u.prefetchMu.Unlock()
				}
			}(target)
		}
		wg.Wait()
	})
}

// migrateActiveSession transparently rebinds the currently open Chat/VT session when its
// route switches between direct (macmini::t1) and relayed (kr::mac-mini/t1) for the same core.
func (u *uiController) migrateActiveSession(oldKey, nextKey TermKey, nextTerm AggregatedTerminal) {
	if oldKey == nextKey || nextKey == (TermKey{}) {
		return
	}
	if mode, ok := u.sessionModes[oldKey]; ok {
		if _, exists := u.sessionModes[nextKey]; !exists {
			u.sessionModes[nextKey] = mode
		}
		delete(u.sessionModes, oldKey)
	}
	if reason, ok := u.autoTerminal[oldKey]; ok {
		if _, exists := u.autoTerminal[nextKey]; !exists {
			u.autoTerminal[nextKey] = reason
		}
		delete(u.autoTerminal, oldKey)
	}
	if warm, ok := u.warmChats[oldKey]; ok {
		delete(u.warmChats, oldKey)
		if _, exists := u.warmChats[nextKey]; !exists {
			warm.RebindKey(nextKey)
			u.warmChats[nextKey] = warm
		}
		for i, k := range u.warmOrder {
			if k == oldKey {
				u.warmOrder[i] = nextKey
			}
		}
	}
	u.activeSession.Set(nextKey)
	u.app.SetActiveSession(nextKey)
	if chat := u.activeChat.Get(); chat != nil {
		chat.RebindKey(nextKey)
	}
	if sc := u.subagentChat.Get(); sc != nil {
		sc.ctrl.RebindKey(nextKey) // same file, read over the session's new route
	}
	if st := u.activeTerm.Get(); st != nil {
		st.RebindKey(nextKey)
		if u.pendingAttach == nil {
			st.ForceReattach(u.app.vtFontSize.Get())
		}
	}
	// Moving onto a direct route is silent: the session's meta line shows the route. Falling back to a
	// relay is worth a word, once a minute per session so a flapping link does not nag.
	if !nextTerm.Relayed {
		return
	}
	id := nextTerm.CanonicalID()
	if last, ok := u.failoverToastAt[id]; ok && time.Since(last) < failoverToastGap {
		return
	}
	if u.failoverToastAt == nil {
		u.failoverToastAt = map[string]time.Time{}
	}
	u.failoverToastAt[id] = time.Now()
	via := nextTerm.RelayVia
	if via == "" {
		via = nextKey.InstanceID
	}
	u.app.notifyToastWithKind(tr().HomeRelayFailover(via), toastWarn)
}

// failoverToastGap spaces out relay-fallback notices for one session.
const failoverToastGap = time.Minute

// openSession attaches to key (in observe mode by default), reusing warm controllers / prefetched sub-sessions
// for 0ms parent<->child switching and deferring VT attach in Chat mode so Chat first paint gets full bandwidth.
// Always binds SessionTerminal and ChatSessionController signals to the root app scope (u.app.cx),
// never an ephemeral row/button child scope that gets disposed on navigation.
func (u *uiController) openSession(_ *core.Scope, key TermKey) {
	if nextKey, _, migrated := u.app.ResolveRouteKey(key); migrated {
		key = nextKey
	}
	u.closeSubagent()
	prevKey := u.activeSession.Get()
	if prevKey == (TermKey{}) {
		u.openedFromRow = u.animateSessionSwitch(motionOpen)
	}
	u.pendingAttach = nil
	if prevChat := u.activeChat.Get(); prevChat != nil {
		if prevKey != (TermKey{}) && prevKey != key {
			u.parkWarmChat(prevKey, prevChat)
		} else if prevKey == key {
			// Re-opening same key: keep warm temporarily so we reuse below.
			u.parkWarmChat(prevKey, prevChat)
		} else {
			prevChat.Close()
		}
		u.activeChat.Set(nil)
	}
	if prev := u.activeTerm.Get(); prev != nil {
		prev.Close()
		u.activeTerm.Set(nil)
		if prevKey != (TermKey{}) && u.app.frameCacheOn.Get() && u.app.cache != nil && u.app.snapshots != nil {
			if snapBytes, ok := u.app.cache.Get(prevKey); ok && len(snapBytes) > 0 {
				u.app.snapshots.SaveVT(prevKey, snapBytes)
			}
		}
	}
	u.activeSession.Set(key)
	u.app.SetActiveSession(key)
	u.app.TouchSessionActivity(key)

	// Determine initial mode: explicit user choice -> Agent/JSONL="chat" / Shell="vt".
	// Never cache an auto-detected default "vt" into u.sessionModes so a transient metadata
	// miss (e.g. Claude running a subprocess or cold reconnect) cannot permanently trap it in VT!
	mode, remembered := u.sessionModes[key]
	if !remembered {
		isAgent := false
		if at, ok := u.app.FindTerminal(key); ok && IsAgentTerminal(at.Terminal) {
			isAgent = true
		} else if warm, hasWarm := u.warmChats[key]; hasWarm && warm.hasTranscript() {
			// A transcript kept warm from the last visit: an agent briefly hidden behind a
			// subprocess. Every session leaves a warm chat behind, so a plain shell's (with no
			// transcript) says nothing and the shell reopens in its terminal.
			isAgent = true
		} else if u.app.snapshots != nil {
			if snap, ok := u.app.snapshots.LoadChat(key); ok && snap.Source == SourceJSONL && len(snap.Items) > 0 {
				isAgent = true
			}
		}
		if isAgent {
			mode = "chat"
		} else {
			mode = "vt"
		}
	}
	u.sessionMode.Set(mode)

	rootCX := u.app.cx
	var cache *FrameCache
	if u.app.frameCacheOn.Get() {
		cache = u.app.cache
		// Cold-start 0ms VT snapshot seed: if LRU memory cache doesn't have key yet, load persisted VT bytes!
		if _, hasMem := cache.Get(key); !hasMem && u.app.snapshots != nil {
			if rawVT, ok := u.app.snapshots.LoadVT(key); ok && len(rawVT) > 0 {
				cache.Put(key, rawVT)
			}
		}
	}
	enableGhostty := rootCX != nil && !rootCX.Env().Simulated()
	observe := u.app.observeDefault.Get()
	st := NewSessionTerminal(rootCX, key, 100, 32, observe, cache, enableGhostty)

	chatCtrl := u.takeWarmChat(key)
	reusedWarm := chatCtrl != nil
	if reusedWarm {
		chatCtrl.SetVTFallback(func() string { return st.Screen().PlainText() })
	} else {
		chatCtrl = NewChatSessionController(
			rootCX,
			key,
			u.app.TranscriptBackend(),
			u.app.transcriptResolver,
			func() string { return st.Screen().PlainText() },
		)
		hydrated := false
		if pref, ok := u.takePrefetched(key); ok {
			hydrated = chatCtrl.HydratePrefetch(pref)
		}
		if !hydrated && u.app.frameCacheOn.Get() && u.app.snapshots != nil {
			var live *hc.Terminal
			if u.app.pool.ClientFor(key.InstanceID) != nil {
				if at, ok := u.app.FindTerminal(key); ok {
					live = &at.Terminal
				}
			}
			chatCtrl.SeedFromSnapshot(u.app.snapshots, live)
		}
	}
	chatCtrl.SetSubagentOpener(u.openSubagent)
	chatCtrl.SetActivityScreen(func() string {
		if st.rev != nil {
			_ = st.rev.Get()
		}
		return st.Screen().PlainText()
	})
	chatCtrl.SetContextWindowLookup(func(model string) int {
		ck := chatCtrl.Key()
		at, _ := u.app.FindTerminalSafe(ck)
		return u.app.LookupModelContextWindow(ck.InstanceID, DetectHarnessKind(at.Terminal), model)
	})

	attachWithMode := func(obs bool, cols, rows int) {
		gen := u.attachGen.Add(1)
		u.attachBusy.Store(gen)
		settled := func() { u.attachBusy.CompareAndSwap(gen, 0) }
		curKey := st.Key()
		client, effAddr, effKey := u.app.ResolveTransport(curKey)
		if client == nil {
			st.SetDiag(tr().HomeDiagOffline())
			settled()
			return
		}
		if cols <= 0 {
			cols = 100
		}
		if rows <= 0 {
			rows = 32
		}
		st.SetDiag(tr().HomeDiagConnecting(effAddr))
		initHist := vtInitialHistory
		if u.sessionMode.Get() == "chat" {
			initHist = 250
		}
		go func(hist int, attachKey TermKey, attachAddr string) {
			defer settled()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			stream, res, err := client.Attach(ctx, hc.AttachParams{
				Terminal:            attachAddr,
				Observe:             obs,
				ResizeNotifications: true,
				History:             hist,
				Cols:                cols,
				Rows:                rows,
			})
			if err != nil {
				if u.attachGen.Load() != gen {
					return
				}
				if rpc, ok := errors.AsType[*hc.RPCError](err); ok && rpc.Kind() == "not_found" {
					u.app.pool.RefreshInstance(attachKey.InstanceID)
					u.app.post(func() {
						if u.attachGen.Load() == gen && st.diag != nil {
							st.diag.Set(tr().HomeDiagNotFound(attachAddr))
						}
					})
					return
				}
				// A finished terminal has no live stream; its last screen is all there is, and the
				// session screen already says it ended, so no line is needed above it.
				ended := false
				if rpc, ok := errors.AsType[*hc.RPCError](err); ok && rpc.Kind() == "finished" {
					ended = true
					st.SetDiag("")
				} else {
					st.SetDiag(tr().HomeDiagSnapshot())
				}
				if r, rerr := client.Read(ctx, attachAddr, 200); rerr == nil && r.Text != "" {
					if !ended {
						st.SetDiag("")
					}
					st.FeedPlaintextFallback([]byte(strings.ReplaceAll(r.Text, "\n", "\r\n")))
					u.app.post(func() { st.ScrollToBottom() })
					return
				}
				if u.attachGen.Load() == gen {
					st.SetDiag(tr().HomeDiagAttachFailed(explain(err)))
				}
				return
			}
			// Atomic token check (safe off UI thread): drop stream if user switched away.
			if u.attachGen.Load() != gen {
				_ = stream.Close()
				return
			}
			st.Attach(stream, res.Terminal.Cols, res.Terminal.Rows)
			// Only fall back to plain-text terminal.read if the ANSI attach stream produced zero bytes after 2.5s.
			time.AfterFunc(2500*time.Millisecond, func() {
				if u.attachGen.Load() != gen {
					return
				}
				if !st.HasReceivedBytes() {
					rctx, rcancel := context.WithTimeout(context.Background(), 6*time.Second)
					defer rcancel()
					r, rerr := client.Read(rctx, attachAddr, 500)
					if rerr == nil && r.Text != "" && !st.HasReceivedBytes() {
						st.FeedPlaintextFallback([]byte(strings.ReplaceAll(r.Text, "\n", "\r\n")))
						u.app.post(func() { st.ScrollToBottom() })
					} else if rerr != nil {
						st.SetDiag(tr().HomeDiagSnapshotFailed(rerr.Error()))
					} else if !st.HasReceivedBytes() {
						st.SetDiag(tr().HomeDiagNoOutput())
					}
				} else {
					u.app.post(func() { st.ScrollToBottom() })
				}
			})
		}(initHist, effKey, effAddr)
	}

	var historyDepth atomic.Int32
	historyDepth.Store(vtInitialHistory)
	st.SetLoadMore(func() {
		client, effAddr, _ := u.app.ResolveTransport(st.Key())
		if client == nil {
			return
		}
		nextLines := int(historyDepth.Load()) * 2
		if nextLines > 16000 {
			nextLines = 16000
		}
		historyDepth.Store(int32(nextLines))
		st.SetHistoryHint(tr().HomeHistoryLoading())
		go func(readAddr string) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			r, err := client.Read(ctx, readAddr, nextLines)
			if err != nil {
				st.SetHistoryHint(tr().HomeHistoryFailed())
				return
			}
			if r.Text != "" {
				st.Screen().ReplaceHistory([]byte(strings.ReplaceAll(r.Text, "\n", "\r\n")))
				st.bumpRevImmediate()
			}
			if r.Complete || nextLines >= 16000 {
				st.SetHistoryHint(tr().HomeHistoryAll())
			} else {
				st.SetHistoryHint(tr().HomeHistoryMore())
			}
		}(effAddr)
	})

	st.SetReattach(attachWithMode)
	u.activeTerm.Set(st)
	u.activeChat.Set(chatCtrl)
	if reusedWarm {
		chatCtrl.ResumeLoop()
	} else {
		chatCtrl.StartLoop()
	}
	if at, ok := u.app.FindTerminal(key); ok {
		u.app.PrefetchAgentCatalog(key, at.Terminal, nil)
	}
	if mode == "chat" {
		// Defer VT attach briefly in Chat mode so the JSONL first paint gets 100% of SSH channel priority.
		openGen := u.attachGen.Add(1)
		u.attachBusy.Store(openGen)
		var fired atomic.Bool
		doAttach := func() {
			if !fired.CompareAndSwap(false, true) {
				return
			}
			if u.activeTerm.GetUntracked() == st {
				u.pendingAttach = nil
			}
			if u.attachGen.Load() != openGen {
				return
			}
			attachWithMode(observe, 100, 32)
		}
		u.pendingAttach = doAttach
		time.AfterFunc(320*time.Millisecond, func() {
			u.app.post(doAttach)
		})
	} else {
		attachWithMode(observe, 100, 32)
	}
	u.prefetchRelatedSessions(key)
}

// closeSession releases the active VT attach stream, parks Chat in the warm LRU, and updates persistent snapshot caches.
func (u *uiController) closeSession() {
	u.closeSubagent()
	u.attachGen.Add(1)
	u.pendingAttach = nil
	curKey := u.activeSession.Get()
	if prevChat := u.activeChat.Get(); prevChat != nil {
		if curKey != (TermKey{}) {
			u.parkWarmChat(curKey, prevChat)
		} else {
			prevChat.Close()
		}
		u.activeChat.Set(nil)
	}
	if prev := u.activeTerm.Get(); prev != nil {
		prev.Close()
		u.activeTerm.Set(nil)
		if curKey != (TermKey{}) && u.app.frameCacheOn.Get() && u.app.cache != nil && u.app.snapshots != nil {
			if snapBytes, ok := u.app.cache.Get(curKey); ok && len(snapBytes) > 0 {
				u.app.snapshots.SaveVT(curKey, snapBytes)
			}
		}
	}
	if curKey != (TermKey{}) {
		if curKey == u.sessionMountKey {
			u.animateSessionSwitch(motionClose)
		} else {
			// The page's MatchID names the session it opened with; matching it would close into another row.
			u.animateSessionSwitch(motionCloseUnmatched)
		}
	}
	u.activeSession.Set(TermKey{})
	u.app.SetActiveSession(TermKey{})
}

// animateSessionSwitch animates the commit that swaps the phone's tab shell and session page: the
// row and the page share sessionMatchID, so one opens out of the other. Side by side both stay on
// screen, and with reduced motion nothing travels.
func (u *uiController) animateSessionSwitch(a core.LayoutAnimation) bool {
	cx := u.rootCx
	if cx == nil || ui.ReduceMotion(cx) || cx.Env().Window().Width >= Tokens.WideBreakpoint {
		return false
	}
	cx.AnimateLayout(a)
	return true
}
