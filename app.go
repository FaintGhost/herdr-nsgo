package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/herdr/herdr-nsgo/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/updater"
	"golang.org/x/crypto/ssh"
)

// Connection states, as the UI shows them.
const (
	stateOff      = "disconnected"
	stateDialing  = "connecting"
	stateOnline   = "connected"
	stateFailed   = "error"
	stateReplaced = "connected"
)

const (
	hostsKey          = "herdr-nsgo.hosts.v2"
	legacyHostsKey    = "herdr-nsgo.hosts"
	prefsKey          = "herdr-nsgo.prefs.v1"
	snippetsKey       = "herdr-nsgo.snippets.v1"
	localPrivKeyID    = "herdr-nsgo.local.ed25519.priv"
	localPubKeyKey    = "herdr-nsgo.local.ed25519.pub"
	doneAckStorageKey = "herdr-nsgo.done.ack.v1"
)

// Snippet is a reusable quick-send command or prompt template.
type Snippet struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Binding bool   `json:"binding,omitzero"`
	Text    string `json:"text"`
}

// AppPrefs persists user appearance, font, and terminal behavior settings.
type AppPrefs struct {
	ThemeMode      ThemeMode      `json:"theme_mode"`
	ThemePreset    ThemePreset    `json:"theme_preset,omitempty"`
	VTThemeMode    VTThemeMode    `json:"vt_theme_mode"`
	VTColorScheme  VTColorScheme  `json:"vt_color_scheme,omitempty"`
	VTFontSize     float32        `json:"vt_font_size"`
	BodyFont       BodyFontPreset `json:"body_font,omitempty"`
	MonoFont       MonoFontPreset `json:"mono_font,omitempty"`
	BodyFontSize   float32        `json:"body_font_size,omitempty"`
	ObserveDefault bool           `json:"observe_default"`
	FrameCacheOn   bool           `json:"frame_cache_on"`
	NotifyAlerts   bool           `json:"notify_alerts"`
	// KeepAlive is Android's 后台保持连接: a foreground service keeps the links up after the
	// person leaves the app (keep_alive.go). Off unless they switch it on.
	KeepAlive bool `json:"keep_alive,omitempty"`
	// AutoUpdate is the Android build's own 自动检查更新: there the app reads its appcast itself
	// (self_update.go), so NSGo's updater preference does not apply. LastUpdateCheck is Unix seconds.
	AutoUpdate         bool            `json:"auto_update"`
	LastUpdateCheck    int64           `json:"last_update_check,omitempty"`
	DefaultSendMode    chatSubmitMode  `json:"default_send_mode,omitempty"`
	SessionSort        SessionSortMode `json:"session_sort,omitempty"`
	ManualSessionOrder []string        `json:"manual_session_order,omitempty"`
	// Language is the app's language: "" follows the system, else "zh-Hans" or "en".
	Language string `json:"language,omitempty"`
}

func defaultPrefs() AppPrefs {
	return AppPrefs{
		ThemeMode:       ThemeLight,
		ThemePreset:     PresetStudio,
		VTThemeMode:     VTFollowTheme,
		VTColorScheme:   VTSchemeGraphite,
		VTFontSize:      12,
		BodyFont:        BodyFontSans,
		MonoFont:        MonoFontJetBrains,
		BodyFontSize:    15,
		ObserveDefault:  true,
		FrameCacheOn:    true,
		NotifyAlerts:    true,
		AutoUpdate:      true,
		DefaultSendMode: chatQueue,
		SessionSort:     SortActiveNewest,
	}
}

// defaultSnippets are the phrases a fresh install offers, in the language on screen. Once the
// person saves their own list (snippetsKey), theirs stay as written in any language.
func defaultSnippets() []Snippet { return defaultSnippetsIn(tr()) }

func defaultSnippetsIn(m locales.Messages) []Snippet {
	return []Snippet{
		{ID: "git-status", Label: "git status", Text: "git status --short"},
		{ID: "git-diff", Label: "git diff", Text: "git diff --stat"},
		{ID: "continue", Label: m.AppSnippetContinueLabel(), Text: m.AppSnippetContinueText()},
		{ID: "tests", Label: m.AppSnippetTestsLabel(), Text: m.AppSnippetTestsText()},
		{ID: "summary", Label: m.AppSnippetSummaryLabel(), Text: m.AppSnippetSummaryText()},
	}
}

type toastKind uint8

const (
	toastInfo toastKind = iota
	toastSuccess
	toastWarn
	toastError
)

type toastNotice struct {
	Msg  string
	Kind toastKind
	Seq  uint64
}

// toastText is a lowercased toast split into words, so English keywords match whole words only.
type toastText struct {
	list []string
	text string // the words joined by single spaces, with a space at each end
}

func toastWords(low string) toastText {
	low = strings.ReplaceAll(low, "’", "'")
	list := strings.FieldsFunc(low, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' })
	return toastText{list: list, text: " " + strings.Join(list, " ") + " "}
}

// toastInProgress reports a toast about work under way (正在…, "Uploading …"), which stays up longer.
func toastInProgress(msg string) bool {
	s := strings.TrimSpace(msg)
	if strings.HasPrefix(s, "正在") {
		return true
	}
	words := toastWords(strings.ToLower(s)).list
	if len(words) == 0 {
		return false
	}
	switch w := words[0]; w {
	case "nothing", "something", "everything", "anything":
		return false
	default:
		return len(w) >= 6 && strings.HasSuffix(w, "ing")
	}
}

func toastDurationFor(kind toastKind, msg string) time.Duration {
	switch kind {
	case toastError:
		return 4000 * time.Millisecond
	case toastWarn:
		return 2800 * time.Millisecond
	case toastSuccess:
		return 2000 * time.Millisecond
	default:
		if toastInProgress(msg) {
			return 5000 * time.Millisecond
		}
		return 2400 * time.Millisecond
	}
}

// App owns the multi-instance CorePool, secrets, TOFU store, preferences, LRU frame cache,
// snippets, and reactive NSGo signals read by all 8 screens.
type App struct {
	cx      *core.Scope
	secrets SecretBackend
	tofu    *hc.TOFUStore
	// hostKeyAsked is the host keys already asked about in this run, by instance and fingerprint
	// (raiseHostKeyAsks). UI thread only.
	hostKeyAsked map[string]bool
	pool         *CorePool
	cache        *FrameCache
	snapshots    *SnapshotStore

	// Primary v1.0 multi-instance signals
	instances            *core.Signal[[]InstanceSnapshot]
	aggTerms             *core.Signal[[]AggregatedTerminal]
	activeInstanceFilter *core.Signal[string] // "" = all
	searchQuery          *core.Signal[string]
	inboxFilter          *core.Signal[string]
	themeMode            *core.Signal[ThemeMode]
	language             *core.Signal[string] // "" = system
	themePreset          *core.Signal[ThemePreset]
	vtThemeMode          *core.Signal[VTThemeMode]
	vtColorScheme        *core.Signal[VTColorScheme]
	vtFontSize           *core.Signal[float32]
	selfUpdate           *core.Signal[selfUpdateState]
	bodyFont             *core.Signal[BodyFontPreset]
	monoFont             *core.Signal[MonoFontPreset]
	bodyFontSize         *core.Signal[float32]
	observeDefault       *core.Signal[bool]
	frameCacheOn         *core.Signal[bool]
	notifyAlerts         *core.Signal[bool]
	keepAliveOn          *core.Signal[bool]
	keepAliveProblem     *core.Signal[keepAliveProblem]
	keepAlive            keepAlive
	// inFront is whether the views are in front (UI thread): with the keep-alive service, whether
	// the live connections raise alerts or background checks do (background_alerts.go).
	inFront            bool
	autoUpdate         *core.Signal[bool]
	lastUpdateCheck    int64
	notifPerm          *core.Signal[core.NotificationPermission]
	defaultSendMode    *core.Signal[chatSubmitMode]
	sessionSort        *core.Signal[SessionSortMode]
	manualSessionOrder *core.Signal[[]string]
	snippets           *core.Signal[[]Snippet]
	tofuRecords        *core.Signal[[]hc.TOFURecord]
	pausedHosts        *core.Signal[[]hc.Host]                             // machines turned off for now (Host.Enabled false)
	routeViews         *core.Signal[map[string][]RouteView]                // each machine's routes by CoreID, refreshed every probe
	discover           func(via string, m hc.MachineView) (hc.Host, error) // tests stand in for the relay lookup
	testConn           func(hc.Host) (hc.HelloResult, int64, error)        // tests stand in for TestConnection's dial
	relayExec          func(via string, p hc.ExecParams) (hc.ExecResult, error)
	localPubKey        *core.Signal[string]
	localKeyTrouble    *core.Signal[string] // localKeyUnreadable and its kin, "" when the key is fine
	toastMsg           *core.Signal[string]
	toast              *core.Signal[toastNotice]
	textPick           *core.Signal[textPick] // what a long press opened for selecting (text_pick.go)
	resuming           *core.Signal[bool]
	showingHomeCache   *core.Signal[bool]
	sessionModels      *core.Signal[map[TermKey]string]
	sessionEfforts     *core.Signal[map[TermKey]string]
	catalogRev         *core.Signal[uint64]
	promptRev          *core.Signal[uint64]
	completedReports   *core.Signal[map[TermKey]bool]
	ackDone            *core.Signal[map[string]string]

	// Compatibility signals for legacy tests / v0.1.0 screens until Task 6 removes screens.go
	conn       *core.Signal[string]
	problem    *core.Signal[string]
	coreName   *core.Signal[string]
	terms      *core.Signal[[]hc.Terminal]
	machines   *core.Signal[[]hc.MachineView]
	texts      *core.Signal[map[string]string]
	composes   *core.Signal[map[string]string]
	chatImages *core.Signal[map[TermKey]chatImageDraft]
	filter     *core.Signal[string]

	mu                    sync.Mutex
	hosts                 []hc.Host
	cachedSnaps           []InstanceSnapshot
	homeCache             []InstanceSnapshot // the session list remembered from the last run, while cold-starting
	cachedAgg             []AggregatedTerminal
	lastHomeSave          time.Time
	resumeGen             uint64
	toastSeq              uint64
	toastTimer            *time.Timer
	toastDurationOverride time.Duration
	notifPrompted         bool
	catalogFetchInFly     map[string]bool
	catalogFetchedAt      map[string]time.Time
	promptCache           map[TermKey]promptCacheEntry
	promptInFly           map[TermKey]promptRead
	promptGen             map[TermKey]uint64
	prevTermStates        map[TermKey]string
	prevTermSigs          map[TermKey]string
	lastActiveMS          map[TermKey]uint64
	canonicalByKey        map[TermKey]string
	activeByCanonical     map[string]TermKey
	activeSessionKey      TermKey
	alerts                *alertTracker
	onNotify              func(TermKey)
	onPoolSync            func()
	transcriptResolver    *TranscriptResolver
	transcriptBackend     TranscriptBackend
	chatSending           map[TermKey]bool // sessions with a chat send still on its way
}

// NewApp wires state, secrets, TOFU store, preferences, snippets, and starts CorePool.
func NewApp(cx *core.Scope) *App {
	prefs := loadPrefs(cx)
	// The chosen language first: the phrases a fresh install offers are read in it just below.
	if cx != nil {
		if l := normalizeLanguage(prefs.Language); l != "" {
			cx.SetLocale(l)
		}
	}
	a := &App{
		cx:                   cx,
		secrets:              NewSecretStore(cx),
		tofu:                 NewStorageTOFUStore(cx),
		cache:                NewFrameCache(24),
		snapshots:            NewSnapshotStore(cx),
		alerts:               newAlertTracker(),
		transcriptResolver:   NewTranscriptResolver(),
		instances:            core.NewSignalFunc(cx, []InstanceSnapshot(nil), nil),
		aggTerms:             core.NewSignalFunc(cx, []AggregatedTerminal(nil), nil),
		activeInstanceFilter: core.NewSignal(cx, ""),
		searchQuery:          core.NewSignal(cx, ""),
		inboxFilter:          core.NewSignal(cx, ""),
		themeMode:            core.NewSignal(cx, prefs.ThemeMode),
		language:             core.NewSignal(cx, normalizeLanguage(prefs.Language)),
		themePreset:          core.NewSignal(cx, prefs.ThemePreset),
		vtThemeMode:          core.NewSignal(cx, prefs.VTThemeMode),
		vtColorScheme:        core.NewSignal(cx, prefs.VTColorScheme),
		vtFontSize:           core.NewSignal(cx, prefs.VTFontSize),
		selfUpdate:           core.NewSignal(cx, selfUpdateState{}),
		bodyFont:             core.NewSignal(cx, prefs.BodyFont),
		monoFont:             core.NewSignal(cx, prefs.MonoFont),
		bodyFontSize:         core.NewSignal(cx, prefs.BodyFontSize),
		observeDefault:       core.NewSignal(cx, prefs.ObserveDefault),
		frameCacheOn:         core.NewSignal(cx, prefs.FrameCacheOn),
		notifyAlerts:         core.NewSignal(cx, prefs.NotifyAlerts),
		keepAliveOn:          core.NewSignal(cx, prefs.KeepAlive),
		keepAliveProblem:     core.NewSignal(cx, keepAliveFine),
		autoUpdate:           core.NewSignal(cx, prefs.AutoUpdate),
		lastUpdateCheck:      prefs.LastUpdateCheck,
		notifPerm:            core.NewSignal(cx, core.NotificationsNotAsked),
		defaultSendMode:      core.NewSignal(cx, prefs.DefaultSendMode),
		sessionSort:          core.NewSignal(cx, prefs.SessionSort),
		manualSessionOrder:   core.NewSignalFunc(cx, append([]string(nil), prefs.ManualSessionOrder...), nil),
		snippets:             core.NewSignalFunc(cx, loadSnippets(cx), nil),
		tofuRecords:          core.NewSignalFunc(cx, []hc.TOFURecord(nil), nil),
		pausedHosts:          core.NewSignalFunc(cx, []hc.Host(nil), nil),
		routeViews:           core.NewSignalFunc(cx, map[string][]RouteView(nil), nil),
		localPubKey:          core.NewSignal(cx, ""),
		localKeyTrouble:      core.NewSignal(cx, ""),
		toastMsg:             core.NewSignal(cx, ""),
		toast:                core.NewSignal(cx, toastNotice{}),
		textPick:             core.NewSignal(cx, textPick{}),
		resuming:             core.NewSignal(cx, false),
		showingHomeCache:     core.NewSignal(cx, false),
		sessionModels:        core.NewSignalFunc(cx, map[TermKey]string{}, nil),
		sessionEfforts:       core.NewSignalFunc(cx, map[TermKey]string{}, nil),
		catalogRev:           core.NewSignal(cx, uint64(0)),
		promptRev:            core.NewSignal(cx, uint64(0)),
		completedReports:     core.NewSignalFunc(cx, map[TermKey]bool{}, nil),
		ackDone:              core.NewSignalFunc(cx, loadDoneAcks(cx), nil),
		catalogFetchInFly:    make(map[string]bool),
		catalogFetchedAt:     make(map[string]time.Time),
		promptCache:          make(map[TermKey]promptCacheEntry),
		promptInFly:          make(map[TermKey]promptRead),
		promptGen:            make(map[TermKey]uint64),
		prevTermStates:       make(map[TermKey]string),

		conn:       core.NewSignal(cx, stateOff),
		problem:    core.NewSignal(cx, ""),
		coreName:   core.NewSignal(cx, ""),
		terms:      core.NewSignalFunc(cx, []hc.Terminal(nil), nil),
		machines:   core.NewSignalFunc(cx, []hc.MachineView(nil), nil),
		texts:      core.NewSignalFunc(cx, map[string]string{}, nil),
		composes:   core.NewSignalFunc(cx, map[string]string{}, nil),
		chatImages: core.NewSignalFunc(cx, map[TermKey]chatImageDraft{}, nil),
		filter:     core.NewSignal(cx, ""),
	}

	if cx != nil {
		cx.SetTheme(AppThemeFor(prefs.ThemePreset))
		ApplyAppearance(cx, prefs.ThemeMode)
	}
	a.transcriptResolver.SetSnapshotStore(a.snapshots)

	a.tofuRecords.Set(a.tofu.List())
	a.tofu.OnChange(func() {
		a.post(func() { a.tofuRecords.Set(a.tofu.List()) })
	})
	a.ensureLocalKey()

	a.pool = NewCorePool(func(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		if dialHostForTest != nil {
			return dialHostForTest(ctx, h)
		}
		resolved := a.resolveCredentials(h)
		return hc.DialWithTOFU(ctx, resolved, a.tofu)
	}, func() {
		a.syncPoolToSignals()
	})
	a.pool.OnRoutes(func(routes map[string][]RouteView) {
		a.post(func() { a.routeViews.Set(routes) })
	})
	a.pool.OnNeedsYou(func(at AggregatedTerminal) {
		a.dispatchAlertNotification(at)
	})

	if cx != nil {
		cx.Cleanup(func() {
			a.mu.Lock()
			if a.toastTimer != nil {
				a.toastTimer.Stop()
				a.toastTimer = nil
			}
			a.mu.Unlock()
			a.pool.Close()
		})
		cx.OnNotificationPress(func(id string) {
			if inst, addr, ok := strings.Cut(id, "::"); ok {
				a.mu.Lock()
				fn := a.onNotify
				a.mu.Unlock()
				if fn != nil {
					fn(TermKey{InstanceID: inst, Addr: addr})
				}
			}
		})
		if !cx.Env().Simulated() {
			a.scheduleAndroidUpdateCheck(cx)
			a.RefreshNotificationPermission()
			if prefs.NotifyAlerts {
				time.AfterFunc(600*time.Millisecond, func() {
					a.RequestNotificationPermissionIfNeeded(false)
				})
			}
		}
		// The views are in front: the live connections raise alerts, and background checks take
		// over when the app leaves (setAlertsLive).
		a.setInFront(true)
		a.syncBackgroundChecks()
	}

	hosts := a.loadHosts()
	a.hosts = hosts
	a.pausedHosts.Set(pausedOf(hosts))
	if len(hosts) > 0 {
		// 0ms cold-start Frame-0 restore: show last known sessions (marked connecting) immediately while SSH dials.
		if cached, ok := a.snapshots.LoadHome(); ok && len(cached) > 0 {
			agg := AggregateTerminals(cached)
			a.cachedSnaps = cached
			a.cachedAgg = agg
			a.homeCache = cached
			a.instances.Set(cached)
			a.aggTerms.Set(agg)
			a.conn.Set(stateDialing)
			a.showingHomeCache.Set(true)
		} else {
			// Seed dialing placeholders immediately so the UI shows connecting skeleton instead of an empty flash.
			dialing := make([]InstanceSnapshot, 0, len(hosts))
			for _, h := range hosts {
				if !h.IsEnabled() {
					continue
				}
				name := h.Label
				if name == "" {
					name = h.Target
				}
				dialing = append(dialing, InstanceSnapshot{
					InstanceID:   h.EffectiveID(),
					InstanceName: name,
					Target:       h.Target,
					User:         h.User,
					State:        stateDialing,
					Online:       false,
				})
			}
			a.cachedSnaps = dialing
			a.instances.Set(dialing)
			a.conn.Set(stateDialing)
		}
		a.pool.SetHosts(hosts)
	}
	return a
}

// OnNotificationOpen registers a callback invoked when a system notification is tapped.
func (a *App) OnNotificationOpen(fn func(TermKey)) {
	a.mu.Lock()
	a.onNotify = fn
	a.mu.Unlock()
}

// OnPoolSync registers a UI-thread listener invoked whenever CorePool snapshots/events update.
func (a *App) OnPoolSync(fn func()) {
	a.mu.Lock()
	a.onPoolSync = fn
	a.mu.Unlock()
}

// SetTranscriptBackend overrides the default pooled Client transcript backend (used in tests).
func (a *App) SetTranscriptBackend(b TranscriptBackend) {
	a.mu.Lock()
	a.transcriptBackend = b
	a.mu.Unlock()
}

// TranscriptBackend returns the active TranscriptBackend for Chat View.
func (a *App) TranscriptBackend() TranscriptBackend {
	a.mu.Lock()
	b := a.transcriptBackend
	a.mu.Unlock()
	if b != nil {
		return b
	}
	return NewAppTranscriptBackend(a)
}

func (a *App) post(fn func()) {
	if a.cx != nil {
		a.cx.Post(fn)
		return
	}
	fn()
}

// dialHostForTest, when set, replaces the SSH dial of every machine, so a test can run the whole app
// against a fake core over the real protocol.
var dialHostForTest func(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error)

// withColdStartCache returns live with each machine that is still connecting showing its sessions from
// cached, the list remembered from the last run. still reports whether any machine shows remembered sessions.
func withColdStartCache(live, cached []InstanceSnapshot) (shown []InstanceSnapshot, still bool) {
	remembered := make(map[string]InstanceSnapshot, len(cached))
	for _, c := range cached {
		remembered[c.InstanceID] = c
	}
	shown = make([]InstanceSnapshot, 0, len(live))
	for _, s := range live {
		if c, ok := remembered[s.InstanceID]; ok && s.State == stateDialing && len(s.Terminals) == 0 && len(c.Terminals) > 0 {
			s.Terminals = c.Terminals
			s.CoreID = nonEmpty(s.CoreID, c.CoreID)
			if len(s.Machines) == 0 {
				s.Machines = c.Machines
			}
			still = true
		}
		shown = append(shown, s)
	}
	return shown, still
}

func (a *App) syncPoolToSignals() {
	a.post(func() {
		snaps := a.pool.Snapshots()
		a.raiseHostKeyAsks(snaps)
		a.syncKeepAlive()
		agg := AggregateTerminals(snaps)
		a.mu.Lock()
		learned, changed := learnCoreIDs(a.hosts, snaps)
		if changed {
			a.hosts = learned
		}
		a.mu.Unlock()
		if changed {
			// Only metadata: the pool keeps its workers (hostChanged ignores CoreID).
			a.persistHosts(learned)
		}

		var flatTerms []hc.Terminal
		var flatMachines []hc.MachineView
		connState := stateOff
		problem := ""
		coreName := ""
		for _, s := range snaps {
			flatMachines = append(flatMachines, s.Machines...)
			if s.Online {
				connState = stateOnline
				if coreName == "" {
					coreName = s.InstanceName
				}
			} else if connState != stateOnline {
				if s.State == stateDialing {
					connState = stateDialing
				} else if s.State == stateFailed {
					connState = stateFailed
					if problem == "" {
						problem = s.Problem
					}
				}
			}
		}
		for _, item := range agg {
			flatTerms = append(flatTerms, item.Terminal)
		}

		a.mu.Lock()
		prevOnline := 0
		for _, old := range a.cachedSnaps {
			if old.Online {
				prevOnline++
			}
		}
		prevTermCount := len(a.cachedAgg)
		nowOnline := 0
		anyDialing := false
		for _, s := range snaps {
			if s.Online {
				nowOnline++
			} else if s.State == stateDialing {
				anyDialing = true
			}
		}
		// On a cold start each machine keeps showing the sessions remembered from the last run until it
		// connects (then its live list) or fails (then nothing), so one machine connecting never empties the list.
		if a.showingHomeCache.Get() {
			if shown, still := withColdStartCache(snaps, a.homeCache); still {
				snaps = shown
				agg = AggregateTerminals(shown)
			} else {
				a.showingHomeCache.Set(false)
				a.homeCache = nil
			}
		}
		a.cachedSnaps = snaps
		a.cachedAgg = agg
		shouldPersistHome := nowOnline > 0 && time.Since(a.lastHomeSave) >= 4*time.Second
		if shouldPersistHome {
			a.lastHomeSave = time.Now()
		}
		a.mu.Unlock()

		// Smooth spring layout transition whenever transitioning from skeleton/offline into live populated sessions.
		if (prevOnline == 0 && nowOnline > 0) || (prevTermCount == 0 && len(agg) > 0) {
			animateSpringLayout(a.cx)
		}

		a.instances.Set(snaps)
		a.aggTerms.Set(agg)
		a.reconcileRouteMigrations(agg)
		a.trackCompletionTransitions(agg)
		a.terms.Set(flatTerms)
		a.machines.Set(flatMachines)
		a.conn.Set(connState)
		a.problem.Set(problem)
		a.coreName.Set(coreName)
		if nowOnline > 0 && !anyDialing && a.resuming.Get() {
			animateSpringLayout(a.cx)
			a.resuming.Set(false)
		}
		if shouldPersistHome && a.snapshots != nil {
			a.snapshots.SaveHome(snaps)
		}

		// Compute deduplicated notifications strictly on the UI thread.
		for _, alert := range a.alerts.diff(snaps, agg) {
			a.dispatchAlertNotification(alert)
		}

		a.mu.Lock()
		syncFn := a.onPoolSync
		a.mu.Unlock()
		if syncFn != nil {
			syncFn()
		}
	})
}

func (a *App) RefreshNotificationPermission() {
	if a.cx == nil || a.cx.Env().Simulated() {
		return
	}
	a.post(func() {
		a.cx.NotificationPermission(func(p core.NotificationPermission) {
			a.post(func() { a.notifPerm.Set(p) })
		})
	})
}

// RequestNotificationPermissionIfNeeded may run off the UI thread (NewApp calls it from a timer), so
// the environment is read inside the posted func, where it cannot race a change of environment.
func (a *App) RequestNotificationPermissionIfNeeded(force bool) {
	if a.cx == nil {
		return
	}
	a.post(func() {
		if a.cx.Env().Simulated() {
			return
		}
		a.cx.NotificationPermission(func(p core.NotificationPermission) {
			a.post(func() {
				a.notifPerm.Set(p)
				switch p {
				case core.NotificationsGranted, core.NotificationsUnavailable:
					return
				case core.NotificationsNotAsked:
					a.mu.Lock()
					if !force && (a.notifPrompted || !a.notifyAlerts.GetUntracked()) {
						a.mu.Unlock()
						return
					}
					a.notifPrompted = true
					a.mu.Unlock()
					a.cx.RequestNotificationPermission(func(next core.NotificationPermission) {
						a.post(func() {
							a.notifPerm.Set(next)
							if next == core.NotificationsGranted && force {
								a.notifyToastWithKind(tr().AppNotifyGranted(), toastSuccess)
							}
						})
					})
				case core.NotificationsDenied:
					if force {
						a.cx.OpenPermissionSettings(core.PermissionNotifications, nil)
						a.notifyToastWithKind(tr().AppNotifyOpenSettings(), toastInfo)
					}
				}
			})
		})
	})
}

func (a *App) dispatchAlertNotification(at AggregatedTerminal) {
	if a.cx == nil || !a.notifyAlerts.Get() {
		return
	}
	// Do not push a completion notification for the session the user is actively viewing right now.
	a.mu.Lock()
	activeKey := a.activeSessionKey
	a.mu.Unlock()
	if !at.Terminal.NeedsYou() && activeKey == at.Key {
		return
	}
	reason := attentionWhy(at.Terminal)
	if !at.Terminal.NeedsYou() {
		reason = tr().AppStateDone()
	}
	title := fmt.Sprintf("%s · %s", at.Terminal.Label(), reason)
	body := firstLine(at.Terminal.Status, at.Terminal)
	if strings.TrimSpace(body) == "" {
		body = tr().AppNotifyTapToView()
	}
	_ = a.cx.ShowNotification(core.Notification{
		ID:    at.Key.String(),
		Title: title,
		Body:  fmt.Sprintf("[%s] %s", at.InstanceName, body),
	}, nil)
}

// ---------------------------------------------------------------------------
// Local SSH ed25519 key & SecretStore credentials

func (a *App) ensureLocalKey() {
	stored := ""
	if a.cx != nil {
		stored, _ = a.cx.Storage().GetItem(localPubKeyKey)
	}
	priv, ok, err := a.secrets.Get(localPrivKeyID)
	if err != nil {
		// The store could not be read just now. The key is most likely still in it, and every
		// machine trusts that key: making a new one here would lock this phone out of all of them.
		log.Printf("device key: the secret store could not be read, keeping the key: %v", err)
		a.localPubKey.Set(stored)
		a.localKeyTrouble.Set(localKeyUnreadable)
		return
	}
	if ok {
		if pub, perr := hc.PublicKeyLine(priv); perr == nil {
			if pub != stored && a.cx != nil {
				a.cx.Storage().SetItem(localPubKeyKey, pub)
			}
			a.localPubKey.Set(pub)
			return
		}
	}
	priv, pub, err := hc.GenerateED25519Key()
	if err != nil {
		a.localKeyTrouble.Set(localKeyUnsaved)
		return
	}
	if err := a.secrets.Set(localPrivKeyID, priv); err != nil {
		// A public key whose private half was never saved authorizes nothing.
		log.Printf("device key: could not save a new key: %v", err)
		a.localKeyTrouble.Set(localKeyUnsaved)
		return
	}
	if a.cx != nil {
		a.cx.Storage().SetItem(localPubKeyKey, pub)
	}
	a.localPubKey.Set(pub)
	if stored != "" {
		// There was a key before and its private half is gone: machines still trust the old one.
		a.localKeyTrouble.Set(localKeyReplaced)
	}
}

// What went wrong with this device's key at startup, for the key page and the instances screen.
const (
	localKeyUnreadable = "unreadable" // the secret store failed; the key was left alone
	localKeyUnsaved    = "unsaved"    // a new key could not be made or saved
	localKeyReplaced   = "replaced"   // the old key's private half was gone; a new key was made
)

// localKeyNotice is the sentence for a key trouble, "" for none.
func localKeyNotice(trouble string) string {
	switch trouble {
	case localKeyUnreadable:
		return tr().SettingsKeyUnreadable()
	case localKeyUnsaved:
		return tr().SettingsKeyUnsaved()
	case localKeyReplaced:
		return tr().SettingsKeyReplaced()
	}
	return ""
}

// RegenerateLocalKey generates a fresh ed25519 keypair in SecretStore.
func (a *App) RegenerateLocalKey() error {
	priv, pub, err := hc.GenerateED25519Key()
	if err != nil {
		return err
	}
	if err := a.secrets.Set(localPrivKeyID, priv); err != nil {
		return err
	}
	if a.cx != nil {
		a.cx.Storage().SetItem(localPubKeyKey, pub)
	}
	a.post(func() {
		a.localPubKey.Set(pub)
		a.localKeyTrouble.Set("")
	})
	return nil
}

func secretPassAccount(id string) string { return "herdr-nsgo.host." + id + ".pass" }
func secretKeyAccount(id string) string  { return "herdr-nsgo.host." + id + ".key" }

func (a *App) resolveCredentials(h hc.Host) hc.Host {
	return resolveHostCredentials(a.secrets, h)
}

// resolveHostCredentials fills h's key and password from secrets, where h holds none itself.
func resolveHostCredentials(secrets SecretBackend, h hc.Host) hc.Host {
	out := h
	id := h.EffectiveID()
	if out.Key == "" {
		if k, ok, err := secrets.Get(secretKeyAccount(id)); err == nil && ok && k != "" {
			out.Key = k
		}
	}
	if out.Key == "" && out.UseLocalKey {
		if k, ok, err := secrets.Get(localPrivKeyID); err == nil && ok && k != "" {
			out.Key = k
		}
	}
	if out.Password == "" {
		if p, ok, err := secrets.Get(secretPassAccount(id)); err == nil && ok && p != "" {
			out.Password = p
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Hosts (multi-instance)

func (a *App) loadHosts() []hc.Host {
	if a.cx == nil {
		return nil
	}
	raw, ok := a.cx.Storage().GetItem(hostsKey)
	if !ok || raw == "" {
		// Migrate v0.1.0 hosts once: move plaintext secrets into SecretStore.
		raw, ok = a.cx.Storage().GetItem(legacyHostsKey)
		if !ok || raw == "" {
			return nil
		}
		var legacy []hc.Host
		if json.Unmarshal([]byte(raw), &legacy) != nil {
			return nil
		}
		migratedOK := true
		for i := range legacy {
			if legacy[i].ID == "" {
				legacy[i].ID = legacy[i].EffectiveID()
			}
			if legacy[i].Password != "" {
				if err := a.secrets.Set(secretPassAccount(legacy[i].ID), legacy[i].Password); err != nil {
					migratedOK = false
				} else {
					legacy[i].Password = ""
				}
			}
			if legacy[i].Key != "" {
				if err := a.secrets.Set(secretKeyAccount(legacy[i].ID), legacy[i].Key); err != nil {
					migratedOK = false
				} else {
					legacy[i].Key = ""
				}
			}
		}
		a.persistHosts(legacy)
		if migratedOK {
			a.cx.Storage().RemoveItem(legacyHostsKey)
		}
		return legacy
	}
	var out []hc.Host
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func (a *App) persistHosts(hosts []hc.Host) {
	if a.cx == nil {
		return
	}
	sanitized := make([]hc.Host, len(hosts))
	for i, h := range hosts {
		h.Password = ""
		h.Key = ""
		sanitized[i] = h
	}
	if raw, err := json.Marshal(sanitized); err == nil {
		a.cx.Storage().SetItem(hostsKey, string(raw))
	}
}

// Hosts returns the current saved instance configurations (without secrets).
func (a *App) Hosts() []hc.Host {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]hc.Host(nil), a.hosts...)
}

// SaveHost stores or updates an instance configuration, saving secrets in SecretStore.
func (a *App) SaveHost(h hc.Host) {
	if h.ID == "" {
		h.ID = h.EffectiveID()
	}
	if h.Label == "" {
		h.Label = h.Target
	}
	var saveErr error
	if h.Password != "" {
		saveErr = a.secrets.Set(secretPassAccount(h.ID), h.Password)
	}
	if h.Key != "" {
		if err := a.secrets.Set(secretKeyAccount(h.ID), h.Key); err != nil {
			saveErr = err
		}
	}
	if saveErr != nil {
		log.Printf("host %s: could not save its credentials: %v", h.ID, saveErr)
		a.notifyToastWithKind(tr().AppSecretSaveFailed(), toastError)
	}
	meta := h
	meta.Password = ""
	meta.Key = ""
	meta.CredRev = time.Now().UnixNano()

	a.mu.Lock()
	kept := make([]hc.Host, 0, len(a.hosts)+1)
	replaced := false
	for _, old := range a.hosts {
		if old.EffectiveID() == meta.ID {
			kept = append(kept, meta)
			replaced = true
		} else {
			kept = append(kept, old)
		}
	}
	if !replaced {
		kept = append(kept, meta)
	}
	a.hosts = kept
	a.mu.Unlock()

	a.persistHosts(kept)
	a.pool.SetHosts(kept)
}

// instanceName is an instance's name as the user knows it.
func (a *App) instanceName(id string) string {
	for _, s := range a.instances.Get() {
		if s.InstanceID == id && s.InstanceName != "" {
			return s.InstanceName
		}
	}
	return a.hostLabel(id)
}

// The header may truncate a long relay name, but must keep the entire latency.
type routeLabel struct {
	where, status string
}

func (a *App) routeLabel(r RouteView, withAddr bool) routeLabel {
	where := tr().AppRouteDirect()
	if r.Relayed {
		where = tr().AppRouteVia(a.instanceName(r.Instance))
	} else if withAddr && r.Address != "" {
		where = r.Address
	}
	if !r.Alive {
		return routeLabel{where, " · " + tr().AppRouteUnreachable()}
	}
	return routeLabel{where, fmt.Sprintf(" · %dms", r.MedianMS)}
}

func (a *App) routeLine(r RouteView, withAddr bool) string {
	label := a.routeLabel(r, withAddr)
	line := label.where + label.status
	if withAddr && r.Current && r.Alive {
		line += " · " + tr().AppRouteInUse()
	}
	return line
}

func (a *App) sessionRoute(at AggregatedTerminal) routeLabel {
	core := at.PeerCoreID
	if core == "" {
		core = at.CoreID
	}
	for _, r := range a.routeViews.Get()[core] {
		if r.Current {
			return a.routeLabel(r, false)
		}
	}
	if at.Relayed && at.RelayVia != "" {
		return routeLabel{where: tr().AppRouteVia(at.RelayVia)}
	}
	return routeLabel{where: tr().AppRouteDirect()}
}

// pausedOf is the hosts turned off for now.
func pausedOf(hosts []hc.Host) []hc.Host {
	var out []hc.Host
	for _, h := range hosts {
		if !h.IsEnabled() {
			out = append(out, h)
		}
	}
	return out
}

// SetHostEnabled turns a machine on or off for now: off, the phone neither connects to it nor
// relays through it; its record and credentials stay.
func (a *App) SetHostEnabled(id string, on bool) {
	a.mu.Lock()
	kept := make([]hc.Host, 0, len(a.hosts))
	for _, h := range a.hosts {
		if h.EffectiveID() == id {
			v := on
			h.Enabled = &v
		}
		kept = append(kept, h)
	}
	a.hosts = kept
	a.mu.Unlock()

	a.persistHosts(kept)
	a.pausedHosts.Set(pausedOf(kept))
	a.pool.SetHosts(kept)
	a.syncPoolToSignals()
}

// RemoveHost removes an instance and deletes its stored credentials.
func (a *App) RemoveHost(id string) {
	_ = a.secrets.Delete(secretPassAccount(id))
	_ = a.secrets.Delete(secretKeyAccount(id))
	// Nothing of a removed host stays behind: its pinned key, so adding it again starts from a
	// fresh first connection, and what was cached of its sessions.
	a.tofu.Revoke(id)
	a.snapshots.ForgetInstance(id)
	a.cache.ForgetInstance(id)

	a.mu.Lock()
	kept := make([]hc.Host, 0, len(a.hosts))
	for _, old := range a.hosts {
		if old.EffectiveID() != id {
			kept = append(kept, old)
		}
	}
	a.hosts = kept
	a.mu.Unlock()

	a.persistHosts(kept)
	a.pool.SetHosts(kept)
	a.syncPoolToSignals()
}

// ClearLocalCaches forgets what the app cached of conversations and terminals, on disk and in
// memory. Open sessions fill their own again as they load.
func (a *App) ClearLocalCaches() {
	a.snapshots.Clear()
	a.cache.Clear()
}

// ForgetHost drops all saved hosts (legacy helper).
func (a *App) ForgetHost() {
	for _, h := range a.Hosts() {
		a.RemoveHost(h.EffectiveID())
	}
}

// Host returns the first saved host (legacy helper).
func (a *App) Host() hc.Host {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.hosts) == 0 {
		return hc.Host{}
	}
	return a.hosts[0]
}

// TestConnection dials h once, verifies hello + TOFU (without mutating persistent TOFU store), and returns core info + latency.
func (a *App) TestConnection(ctx context.Context, h hc.Host) (hc.HelloResult, int64, error) {
	hello, ms, _, err := a.TestConnectionKey(ctx, h)
	return hello, ms, err
}

// HostKeySeen is the host key a test dial was answered with.
type HostKeySeen struct {
	Fingerprint string
	// KeyType is the key's type as SSH names it ("ssh-ed25519").
	KeyType string
	// Known says this device had already recorded that key for the host, or the form pinned it.
	Known bool
}

// hostKeyFile is where a host usually keeps the public half of a key of that type, for the
// command the form suggests to compare fingerprints.
func hostKeyFile(keyType string) string {
	name := "*"
	switch {
	case keyType == ssh.KeyAlgoED25519:
		name = "ed25519"
	case strings.HasPrefix(keyType, "ecdsa-"):
		name = "ecdsa"
	case keyType == ssh.KeyAlgoRSA:
		name = "rsa"
	}
	return "/etc/ssh/ssh_host_" + name + "_key.pub"
}

// TestConnectionKey is TestConnection plus the host key the dial saw, so the form can show its
// fingerprint and pin the saved host to it: the first real connection then has to present the key
// the user was shown, not whichever one answers at that moment.
func (a *App) TestConnectionKey(ctx context.Context, h hc.Host) (hc.HelloResult, int64, HostKeySeen, error) {
	if a.testConn != nil {
		hello, ms, err := a.testConn(h)
		return hello, ms, HostKeySeen{}, err
	}
	start := time.Now()
	resolved := a.resolveCredentials(h)
	tofu := a.tofu.CloneTemporary()
	_, known := tofu.Get(resolved.EffectiveID())
	known = known || strings.TrimSpace(resolved.PinnedFP) != ""
	seen := func() HostKeySeen {
		rec, ok := tofu.Get(resolved.EffectiveID())
		if !ok {
			return HostKeySeen{}
		}
		return HostKeySeen{Fingerprint: rec.Fingerprint, KeyType: rec.KeyType, Known: known}
	}
	rw, err := hc.DialWithTOFU(ctx, resolved, tofu)
	if err != nil {
		return hc.HelloResult{}, 0, seen(), err
	}
	c := hc.NewClient(rw)
	defer c.Close()
	hello, err := c.HelloFramed(ctx)
	if err != nil {
		return hc.HelloResult{}, 0, seen(), err
	}
	return hello, time.Since(start).Milliseconds(), seen(), nil
}

// ConfirmHostKey records the person's word that fingerprint is instanceID's host key and connects.
// It pins only the key the instance is waiting on right now: a key that has changed since the
// person read it is asked about again.
func (a *App) ConfirmHostKey(instanceID, fingerprint string) bool {
	for _, s := range a.pool.Snapshots() {
		if s.InstanceID != instanceID {
			continue
		}
		if s.AskKey.Fingerprint == "" || s.AskKey.Fingerprint != fingerprint {
			return false
		}
		a.tofu.Pin(hc.TOFURecord{
			HostID:      instanceID,
			Address:     s.AskKey.Address,
			Fingerprint: s.AskKey.Fingerprint,
			KeyType:     s.AskKey.KeyType,
			FirstSeenMS: time.Now().UnixMilli(),
		})
		a.pool.ReconnectInstance(instanceID)
		return true
	}
	return false
}

// askHostKey shows the question a first connection waits on: is this fingerprint your machine's?
// Yes pins it and connects; anything else leaves the machine waiting, with the question still on
// its card.
func (a *App) askHostKey(s InstanceSnapshot) {
	if a.cx == nil || s.AskKey.Fingerprint == "" {
		return
	}
	id, fp := s.InstanceID, s.AskKey.Fingerprint
	a.cx.ShowAlert(core.AlertConfig{
		Title:   tr().HomeHostKeyAskTitle(s.InstanceName),
		Message: tr().HomeHostKeyAskMessage(fp, hostKeyFile(s.AskKey.KeyType)),
		Actions: []core.AlertAction{
			{Label: tr().HomeHostKeyTrust(), Role: core.AlertDefault},
			{Label: tr().CommonCancel(), Role: core.AlertCancel},
		},
		Cancelable: true,
	}, func(i int) {
		if i == 0 {
			a.ConfirmHostKey(id, fp)
		}
	})
}

// raiseHostKeyAsks asks about each host key the pool is waiting on, once per key in this run.
// Runs on the UI thread.
func (a *App) raiseHostKeyAsks(snaps []InstanceSnapshot) {
	for _, s := range snaps {
		if s.AskKey.Fingerprint == "" {
			continue
		}
		key := s.InstanceID + "\x00" + s.AskKey.Fingerprint
		if a.hostKeyAsked[key] {
			continue
		}
		if a.hostKeyAsked == nil {
			a.hostKeyAsked = make(map[string]bool)
		}
		a.hostKeyAsked[key] = true
		a.askHostKey(s)
	}
}

// Reconnect wakes all pool instances (or a specific one via ReconnectInstance).
func (a *App) Reconnect() { a.pool.WakeAll() }

// HasOfflineEnabledInstance reports whether any enabled host is currently disconnected or dialing.
func (a *App) HasOfflineEnabledInstance() bool {
	snaps := a.instances.GetUntracked()
	if len(snaps) == 0 {
		return len(a.Hosts()) > 0
	}
	for _, s := range snaps {
		if !s.Online {
			return true
		}
	}
	return false
}

// OnForegroundResume decides whether returning to active focus needs a visible reconnect sync.
// Brief focus drops (e.g. pulling down Android's notification shade) while all SSH instances are
// still online must NOT flash the "正在同步" banner.
func (a *App) OnForegroundResume(wasBackground bool, away time.Duration) bool {
	if len(a.Hosts()) == 0 {
		return false
	}
	needsSync := a.HasOfflineEnabledInstance() ||
		(wasBackground && away >= 8*time.Second) ||
		away >= 20*time.Second
	if !needsSync {
		return false
	}
	a.BeginResumeSync()
	return true
}

// BeginResumeSync marks a foreground-resume / manual-refresh sync cycle with immediate visual feedback
// and a bounded safety timeout so the syncing indicator never gets stuck if an instance is unreachable.
func (a *App) BeginResumeSync() {
	if len(a.Hosts()) == 0 {
		return
	}
	a.mu.Lock()
	a.resumeGen++
	gen := a.resumeGen
	a.mu.Unlock()
	a.post(func() {
		animateSpringLayout(a.cx)
		a.resuming.Set(true)
	})
	a.pool.WakeAll()
	time.AfterFunc(4500*time.Millisecond, func() {
		a.mu.Lock()
		same := a.resumeGen == gen
		a.mu.Unlock()
		if same {
			a.post(func() {
				if a.resuming.Get() {
					animateSpringLayout(a.cx)
					a.resuming.Set(false)
				}
			})
		}
	})
}

// SyncStatus returns (active, label) describing any in-progress cold-start dial or background-resume sync.
func (a *App) SyncStatus() (bool, string) {
	snaps := a.instances.Get()
	var dialing []string
	online := 0
	for _, s := range snaps {
		if s.Online {
			online++
		} else if s.State == stateDialing {
			dialing = append(dialing, s.InstanceName)
		}
	}
	if len(dialing) > 0 {
		if len(dialing) == 1 {
			return true, tr().AppSyncConnectingOne(dialing[0])
		}
		return true, tr().AppSyncConnectingMany(len(dialing))
	}
	if a.resuming.Get() {
		if online > 0 {
			return true, tr().AppSyncLatest()
		}
		return true, tr().AppSyncResuming()
	}
	return false, ""
}

// ReconnectInstance reconnects a specific instance ID.
func (a *App) ReconnectInstance(id string) { a.pool.ReconnectInstance(id) }

// ---------------------------------------------------------------------------
// Filtering & Attention

// FilteredTerminals returns aggregated terminals matching activeInstanceFilter and searchQuery.
func (a *App) FilteredTerminals() []AggregatedTerminal {
	inst := a.activeInstanceFilter.Get()
	q := strings.ToLower(strings.TrimSpace(a.searchQuery.Get()))
	all := a.aggTerms.Get()
	out := make([]AggregatedTerminal, 0, len(all))
	for _, item := range all {
		if inst != "" && item.Key.InstanceID != inst {
			continue
		}
		if q != "" {
			hay := strings.ToLower(item.Terminal.Label() + " " + item.Terminal.CurrentDir() + " " + item.InstanceName + " " + item.Key.Addr)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// AggregatedAttention returns all waiting (blocked/error) terminals matching inboxFilter.
func (a *App) AggregatedAttention() []AggregatedTerminal {
	q := strings.ToLower(strings.TrimSpace(a.inboxFilter.Get()))
	var out []AggregatedTerminal
	for _, item := range a.aggTerms.Get() {
		if !item.Terminal.NeedsYou() {
			continue
		}
		if q != "" {
			hay := strings.ToLower(item.Terminal.Label() + " " + item.Terminal.CurrentDir() + " " + item.InstanceName + " " + item.Key.Addr)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// Attention keeps v0.1.0 compatibility for screens.go until Task 6.
func (a *App) Attention() []hc.Terminal {
	q := strings.ToLower(strings.TrimSpace(a.filter.Get()))
	var out []hc.Terminal
	for _, t := range a.terms.Get() {
		if !t.NeedsYou() {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(t.Label()+" "+t.Cwd+" "+t.Address), q) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// AggregatedCompleted returns unread Agent completion reports matching inboxFilter
// (both explicit "done" status / finished agent sessions and live working -> idle/done transitions).
func (a *App) AggregatedCompleted() []AggregatedTerminal {
	q := strings.ToLower(strings.TrimSpace(a.inboxFilter.Get()))
	liveDone := a.completedReports.Get()
	acks := a.ackDone.Get()
	var out []AggregatedTerminal
	for _, item := range a.aggTerms.Get() {
		if !a.isUnreadCompletion(item, liveDone, acks) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(item.Terminal.Label() + " " + item.Terminal.CurrentDir() + " " + item.InstanceName + " " + item.Key.Addr)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// InboxBadgeCount returns unfiltered counts of urgent (NeedsYou) items and unread completion reports.
func (a *App) InboxBadgeCount() (urgent int, done int) {
	liveDone := a.completedReports.Get()
	acks := a.ackDone.Get()
	for _, item := range a.aggTerms.Get() {
		if item.Terminal.NeedsYou() {
			urgent++
		} else if a.isUnreadCompletion(item, liveDone, acks) {
			done++
		}
	}
	return urgent, done
}

func (a *App) isUnreadCompletion(item AggregatedTerminal, liveDone map[TermKey]bool, acks map[string]string) bool {
	if item.Terminal.NeedsYou() || reportsToParent(item.Terminal) {
		return false
	}
	if !isExplicitCompletionTerminal(item.Terminal) && !liveDone[item.Key] {
		return false
	}
	if acks != nil && acks[item.Key.String()] == completionSignature(item.Terminal) {
		return false
	}
	return true
}

func (a *App) trackCompletionTransitions(agg []AggregatedTerminal) {
	a.mu.Lock()
	activeKey := a.activeSessionKey
	if a.prevTermStates == nil {
		a.prevTermStates = make(map[TermKey]string)
	}
	if a.prevTermSigs == nil {
		a.prevTermSigs = make(map[TermKey]string)
	}
	if a.lastActiveMS == nil {
		a.lastActiveMS = make(map[TermKey]uint64)
	}
	nowMS := uint64(time.Now().UnixMilli())
	var newlyDone []TermKey
	var resumedWorking []TermKey
	seen := make(map[TermKey]bool, len(agg))
	for _, item := range agg {
		seen[item.Key] = true
		cur := item.Terminal.StateWord()
		prev := a.prevTermStates[item.Key]
		if base := item.Terminal.ActiveMS(); base > a.lastActiveMS[item.Key] {
			a.lastActiveMS[item.Key] = base
		}
		sig := fmt.Sprintf("%s|%d|%s|%s", cur, item.Terminal.Turn, item.Terminal.Title, firstLine(item.Terminal.Status, item.Terminal))
		if oldSig, had := a.prevTermSigs[item.Key]; had && oldSig != sig {
			if nowMS > a.lastActiveMS[item.Key] {
				a.lastActiveMS[item.Key] = nowMS
			}
		}
		a.prevTermSigs[item.Key] = sig
		if cur == "working" {
			resumedWorking = append(resumedWorking, item.Key)
		} else if prev == "working" && (cur == "idle" || cur == "done") && item.Key != activeKey {
			newlyDone = append(newlyDone, item.Key)
		}
		a.prevTermStates[item.Key] = cur
	}
	for k := range a.prevTermStates {
		if !seen[k] {
			delete(a.prevTermStates, k)
			delete(a.prevTermSigs, k)
		}
	}
	a.mu.Unlock()

	if len(newlyDone) == 0 && len(resumedWorking) == 0 {
		return
	}
	curLive := a.completedReports.GetUntracked()
	changed := false
	next := make(map[TermKey]bool, len(curLive)+len(newlyDone))
	for k, v := range curLive {
		if seen[k] && v {
			next[k] = true
		} else {
			changed = true
		}
	}
	for _, k := range resumedWorking {
		if next[k] {
			delete(next, k)
			changed = true
		}
	}
	for _, k := range newlyDone {
		if !next[k] {
			next[k] = true
			changed = true
		}
	}
	if changed {
		a.completedReports.Set(next)
	}
}

// SetActiveSession records the currently viewed session and marks its completion report read.
func (a *App) SetActiveSession(key TermKey) {
	a.mu.Lock()
	a.activeSessionKey = key
	a.mu.Unlock()
	if key != (TermKey{}) {
		a.AcknowledgeCompleted(key)
	}
}

// AcknowledgeCompleted marks a completed session report as read so it clears from Inbox.
func (a *App) AcknowledgeCompleted(key TermKey) {
	if key == (TermKey{}) {
		return
	}
	live := a.completedReports.GetUntracked()
	if live[key] {
		nextLive := make(map[TermKey]bool, len(live))
		for k, v := range live {
			if k != key && v {
				nextLive[k] = true
			}
		}
		a.completedReports.Set(nextLive)
	}
	if at, ok := a.FindTerminal(key); ok && !at.Terminal.NeedsYou() {
		sig := completionSignature(at.Terminal)
		acks := a.ackDone.GetUntracked()
		if acks[key.String()] != sig {
			nextAcks := make(map[string]string, len(acks)+1)
			for k, v := range acks {
				nextAcks[k] = v
			}
			nextAcks[key.String()] = sig
			a.ackDone.Set(nextAcks)
			saveDoneAcks(a.cx, nextAcks)
		}
	}
}

// AcknowledgeAllCompleted marks all currently unread completion reports as read.
func (a *App) AcknowledgeAllCompleted() {
	done := a.AggregatedCompleted()
	if len(done) == 0 {
		return
	}
	a.completedReports.Set(map[TermKey]bool{})
	acks := a.ackDone.GetUntracked()
	nextAcks := make(map[string]string, len(acks)+len(done))
	for k, v := range acks {
		nextAcks[k] = v
	}
	for _, it := range done {
		nextAcks[it.Key.String()] = completionSignature(it.Terminal)
	}
	a.ackDone.Set(nextAcks)
	saveDoneAcks(a.cx, nextAcks)
}

func loadDoneAcks(cx *core.Scope) map[string]string {
	out := make(map[string]string)
	if cx == nil {
		return out
	}
	if raw, ok := cx.Storage().GetItem(doneAckStorageKey); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func saveDoneAcks(cx *core.Scope, acks map[string]string) {
	if cx == nil {
		return
	}
	if len(acks) > 100 {
		trimmed := make(map[string]string, 100)
		for k, v := range acks {
			trimmed[k] = v
			if len(trimmed) >= 100 {
				break
			}
		}
		acks = trimmed
	}
	if raw, err := json.Marshal(acks); err == nil {
		cx.Storage().SetItem(doneAckStorageKey, string(raw))
	}
}

// SeedSnapshots sets both reactive signals and thread-safe cached snapshots (used in headless UI tests).
func (a *App) SeedSnapshots(snaps []InstanceSnapshot) {
	agg := AggregateTerminals(snaps)
	a.mu.Lock()
	a.cachedSnaps = snaps
	a.cachedAgg = agg
	a.mu.Unlock()
	a.showingHomeCache.Set(false)
	a.resuming.Set(false)
	a.instances.Set(snaps)
	a.aggTerms.Set(agg)
	a.reconcileRouteMigrations(agg)
	a.trackCompletionTransitions(agg)
}

// canonicalForKeyLocked resolves the stable "<owningCoreID>::<localAddr>" identity for key,
// consulting both historical canonicalByKey mappings and live instance snapshots.
func (a *App) canonicalForKeyLocked(key TermKey, snaps []InstanceSnapshot) string {
	if cid := a.canonicalByKey[key]; cid != "" {
		return cid
	}
	on, local := hc.SplitMachineAddr(key.Addr)
	if core := machineCore(snaps, key.InstanceID, on); core != "" && local != "" {
		return core + "::" + local
	}
	return ""
}

// machineCore is the CoreID of the machine that instanceID reaches as on: its own core when on is
// empty, else the machine of that name it relays. Empty while that is not known yet.
func machineCore(snaps []InstanceSnapshot, instanceID, on string) string {
	for _, s := range snaps {
		if s.InstanceID != instanceID {
			continue
		}
		if on == "" {
			return s.CoreID
		}
		for _, m := range s.Machines {
			if m.Name == on && m.ID != "" {
				return m.ID
			}
		}
	}
	return ""
}

// reconcileRouteMigrations detects terminals whose active route flipped between direct
// (macmini::t1) and relayed (kr::mac-mini/t1) for the same canonical owning core, and
// migrates per-session state (manual sort order, unsent drafts, completion acks, prompt cache,
// frame cache, and transcript resolver paths) so the switch is completely seamless.
func (a *App) reconcileRouteMigrations(agg []AggregatedTerminal) {
	var migrated map[TermKey]TermKey
	a.mu.Lock()
	if a.canonicalByKey == nil {
		a.canonicalByKey = make(map[TermKey]string, len(agg))
	}
	if a.activeByCanonical == nil {
		a.activeByCanonical = make(map[string]TermKey, len(agg))
	}
	for _, it := range agg {
		cid := it.CanonicalID()
		if cid == "" {
			continue
		}
		a.canonicalByKey[it.Key] = cid
		prevKey := a.activeByCanonical[cid]
		if prevKey != (TermKey{}) && prevKey != it.Key {
			if migrated == nil {
				migrated = make(map[TermKey]TermKey)
			}
			migrated[prevKey] = it.Key
			if a.prevTermStates != nil {
				if st, had := a.prevTermStates[prevKey]; had {
					if _, exists := a.prevTermStates[it.Key]; !exists {
						a.prevTermStates[it.Key] = st
					}
				}
			}
			if a.prevTermSigs != nil {
				if sig, had := a.prevTermSigs[prevKey]; had {
					if _, exists := a.prevTermSigs[it.Key]; !exists {
						a.prevTermSigs[it.Key] = sig
					}
				}
			}
			if a.lastActiveMS != nil {
				if ts := a.lastActiveMS[prevKey]; ts > a.lastActiveMS[it.Key] {
					a.lastActiveMS[it.Key] = ts
				}
			}
			if a.promptCache != nil {
				if ent, had := a.promptCache[prevKey]; had {
					if _, exists := a.promptCache[it.Key]; !exists {
						a.promptCache[it.Key] = ent
					}
					delete(a.promptCache, prevKey)
				}
			}
			if a.promptGen != nil {
				if g, had := a.promptGen[prevKey]; had {
					if a.promptGen[it.Key] < g {
						a.promptGen[it.Key] = g
					}
				}
			}
		}
		a.activeByCanonical[cid] = it.Key
	}
	a.mu.Unlock()

	if len(migrated) == 0 {
		return
	}

	// 1. Preserve manual drag-reorder list order across direct <-> relay route flips.
	if a.manualSessionOrder != nil {
		curOrder := a.manualSessionOrder.GetUntracked()
		if len(curOrder) > 0 {
			byOldStr := make(map[string]string, len(migrated))
			for oldKey, newKey := range migrated {
				byOldStr[oldKey.String()] = newKey.String()
			}
			orderChanged := false
			nextOrder := make([]string, 0, len(curOrder))
			seen := make(map[string]bool, len(curOrder))
			for _, entry := range curOrder {
				mapped := entry
				if repl, ok := byOldStr[entry]; ok {
					mapped = repl
					orderChanged = true
				}
				if mapped != "" && !seen[mapped] {
					seen[mapped] = true
					nextOrder = append(nextOrder, mapped)
				}
			}
			if orderChanged {
				a.manualSessionOrder.Set(nextOrder)
				a.savePrefs()
			}
		}
	}

	// 2. Preserve unsent composer drafts, read completion acks, frame cache, and transcript paths.
	if a.composes != nil {
		curComp := a.composes.GetUntracked()
		var nextComp map[string]string
		for oldKey, newKey := range migrated {
			os, ns := oldKey.String(), newKey.String()
			if draft := curComp[os]; draft != "" && curComp[ns] == "" {
				if nextComp == nil {
					nextComp = make(map[string]string, len(curComp)+1)
					for k, v := range curComp {
						nextComp[k] = v
					}
				}
				nextComp[ns] = draft
				delete(nextComp, os)
			}
		}
		if nextComp != nil {
			a.composes.Set(nextComp)
		}
	}

	if a.ackDone != nil {
		curAck := a.ackDone.GetUntracked()
		var nextAck map[string]string
		for oldKey, newKey := range migrated {
			os, ns := oldKey.String(), newKey.String()
			if sig := curAck[os]; sig != "" && curAck[ns] == "" {
				if nextAck == nil {
					nextAck = make(map[string]string, len(curAck)+1)
					for k, v := range curAck {
						nextAck[k] = v
					}
				}
				nextAck[ns] = sig
			}
		}
		if nextAck != nil {
			a.ackDone.Set(nextAck)
			saveDoneAcks(a.cx, nextAck)
		}
	}

	if a.completedReports != nil {
		curDone := a.completedReports.GetUntracked()
		var nextDone map[TermKey]bool
		for oldKey, newKey := range migrated {
			if curDone[oldKey] {
				if nextDone == nil {
					nextDone = make(map[TermKey]bool, len(curDone))
					for k, v := range curDone {
						nextDone[k] = v
					}
				}
				delete(nextDone, oldKey)
				nextDone[newKey] = true
			}
		}
		if nextDone != nil {
			a.completedReports.Set(nextDone)
		}
	}

	for oldKey, newKey := range migrated {
		if a.cache != nil {
			if raw, ok := a.cache.Get(oldKey); ok && len(raw) > 0 {
				if _, exists := a.cache.Get(newKey); !exists {
					a.cache.Put(newKey, raw)
				}
			}
		}
		if a.transcriptResolver != nil {
			a.transcriptResolver.RebindKey(oldKey, newKey)
		}
	}
}

// SameCanonicalSession reports whether two TermKeys represent the same underlying core terminal
// across a direct <-> relay route migration.
func (a *App) SameCanonicalSession(k1, k2 TermKey) bool {
	if k1 == k2 {
		return true
	}
	if a == nil || k1 == (TermKey{}) || k2 == (TermKey{}) {
		return false
	}
	snaps, _ := a.snapshotsSafe()
	a.mu.Lock()
	c1 := a.canonicalForKeyLocked(k1, snaps)
	c2 := a.canonicalForKeyLocked(k2, snaps)
	a.mu.Unlock()
	return c1 != "" && c1 == c2
}

// ResolveRouteKey checks whether key has seamlessly migrated to another route (direct <-> relay)
// for the exact same underlying core terminal. Returns (newKey, newTerm, true) on migration,
// or (key, currentTerm, false) if key is still directly present or has no alternate route.
func (a *App) ResolveRouteKey(key TermKey) (TermKey, AggregatedTerminal, bool) {
	if a == nil || key == (TermKey{}) {
		return key, AggregatedTerminal{}, false
	}
	snaps, agg := a.snapshotsSafe()
	for _, it := range agg {
		if it.Key == key {
			return key, it, false
		}
	}
	a.mu.Lock()
	cid := a.canonicalForKeyLocked(key, snaps)
	a.mu.Unlock()
	if cid == "" {
		return key, AggregatedTerminal{}, false
	}
	for _, it := range agg {
		if it.CanonicalID() == cid {
			return it.Key, it, it.Key != key
		}
	}
	return key, AggregatedTerminal{}, false
}

// ResolveTransport returns the active *Client and exact wire terminal address to use for key,
// automatically following direct <-> relay route migrations so client and address never mismatch.
func (a *App) ResolveTransport(key TermKey) (*hc.Client, string, TermKey) {
	if a == nil {
		return nil, key.Addr, key
	}
	snaps, agg := a.snapshotsSafe()
	// 1. Prefer the exact key if it is currently present in agg and its client is online.
	if key.InstanceID != "" {
		inAgg := false
		for _, it := range agg {
			if it.Key == key {
				inAgg = true
				break
			}
		}
		if inAgg {
			if c := a.pool.ClientFor(key.InstanceID); c != nil {
				return c, key.Addr, key
			}
		}
	}
	// 2. Follow canonical direct <-> relay route migration (guarantees matching client + addr).
	if nextKey, _, migrated := a.ResolveRouteKey(key); migrated {
		if c := a.pool.ClientFor(nextKey.InstanceID); c != nil {
			return c, nextKey.Addr, nextKey
		}
	}
	// 3. Fall back to the requested instance client directly if online.
	if key.InstanceID != "" {
		if c := a.pool.ClientFor(key.InstanceID); c != nil {
			return c, key.Addr, key
		}
		// Legacy suffix fallback if canonical ID was not yet populated (e.g. cold relay before machines loaded).
		_, local := hc.SplitMachineAddr(key.Addr)
		if local != "" {
			for _, it := range agg {
				if it.Relayed && strings.HasSuffix(it.Key.Addr, "/"+local) {
					if c := a.pool.ClientFor(it.Key.InstanceID); c != nil {
						return c, it.Key.Addr, it.Key
					}
				}
			}
		}
	}
	// 4. Legacy empty-instance fallback.
	if key.InstanceID == "" {
		for _, s := range snaps {
			if s.Online {
				if c := a.pool.ClientFor(s.InstanceID); c != nil {
					return c, key.Addr, TermKey{InstanceID: s.InstanceID, Addr: key.Addr}
				}
			}
		}
	}
	return nil, key.Addr, key
}

// FindTerminalSafe locates an AggregatedTerminal without touching NSGo reactive signals (safe on any goroutine).
func (a *App) FindTerminalSafe(key TermKey) (AggregatedTerminal, bool) {
	a.mu.Lock()
	agg := a.cachedAgg
	a.mu.Unlock()
	for _, item := range agg {
		if item.Key == key {
			return item, true
		}
	}
	for _, item := range a.pool.Terminals() {
		if item.Key == key {
			return item, true
		}
	}
	return AggregatedTerminal{Key: key, Terminal: hc.Terminal{Address: key.Addr}}, false
}

// FindTerminal locates an AggregatedTerminal by TermKey (reactive on UI thread).
func (a *App) FindTerminal(key TermKey) (AggregatedTerminal, bool) {
	for _, item := range a.aggTerms.Get() {
		if item.Key == key {
			return item, true
		}
	}
	return AggregatedTerminal{Key: key, Terminal: hc.Terminal{Address: key.Addr}}, false
}

// Terminal returns the first matching terminal by address (legacy helper).
func (a *App) Terminal(addr string) (hc.Terminal, bool) {
	for _, t := range a.terms.Get() {
		if t.Address == addr {
			return t, true
		}
	}
	return hc.Terminal{Address: addr}, false
}

// ---------------------------------------------------------------------------
// Actions (multi-instance aware)

func (a *App) snapshotsSafe() ([]InstanceSnapshot, []AggregatedTerminal) {
	a.mu.Lock()
	snaps := a.cachedSnaps
	agg := a.cachedAgg
	a.mu.Unlock()
	if len(snaps) == 0 && a.pool != nil {
		snaps = a.pool.Snapshots()
		agg = AggregateTerminals(snaps)
	}
	return snaps, agg
}

func (a *App) clientForKey(key TermKey) *hc.Client {
	c, _, _ := a.ResolveTransport(key)
	return c
}

// SendTo sends text + Enter to the terminal identified by key.
func (a *App) SendTo(key TermKey, text string) {
	a.SendToWithCallback(key, text, func(err error) {
		if err == nil {
			a.post(func() {
				if strings.TrimSpace(a.Compose(key.String())) == strings.TrimSpace(text) {
					a.setCompose(key.String(), "")
				}
			})
		}
	})
}

// SendToWithCallback sends text + Enter via terminal.send and invokes onDone (if non-nil) with any error.
func (a *App) SendToWithCallback(key TermKey, text string, onDone func(error)) {
	a.sendChatWithMode(key, text, "", chatNormal, onDone)
}

// errChatSendInFlight refuses a send while the previous one to the same session is still on its way
// (hc can hold a send for up to a minute), so two messages never race into the agent's input.
var errChatSendInFlight error = chatSendInFlightError{}

// chatSendInFlightError says its words when shown, in the language on screen; errors.Is still
// matches errChatSendInFlight because the value compares equal.
type chatSendInFlightError struct{}

func (chatSendInFlightError) Error() string { return tr().AppChatSendInFlight() }

// beginChatSending marks a send to key as in flight; it reports false when one already is.
func (a *App) beginChatSending(key TermKey) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.chatSending == nil {
		a.chatSending = make(map[TermKey]bool)
	}
	if a.chatSending[key] {
		return false
	}
	a.chatSending[key] = true
	return true
}

func (a *App) endChatSending(key TermKey) {
	a.mu.Lock()
	delete(a.chatSending, key)
	a.mu.Unlock()
}

// chatSendInFlight reports whether a send to key is still on its way.
func (a *App) chatSendInFlight(key TermKey) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.chatSending[key]
}

func (a *App) sendChatWithMode(key TermKey, text, kind string, mode chatSubmitMode, onDone func(error)) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if !a.beginChatSending(key) {
		a.notifyToastWithKind(errChatSendInFlight.Error(), toastWarn)
		if onDone != nil {
			onDone(errChatSendInFlight)
		}
		return
	}
	// Resolve client + wire address together so direct <-> relay transitions never misroute.
	c, effAddr, _ := a.ResolveTransport(key)
	if c == nil && !a.instanceKnown(key.InstanceID) {
		a.endChatSending(key)
		err := errors.New(tr().AppInstanceNotConnectedCheck())
		a.notifyToastWithKind(err.Error(), toastError)
		if onDone != nil {
			onDone(err)
		}
		return
	}
	if c == nil {
		// The link dropped a moment ago (a network switch, the core restarting) and the pool is
		// already bringing it back: hold the message briefly and send it once the link is up,
		// rather than make the person press Send again.
		a.notifyToastWithKind(tr().AppReconnectingAutoSend(), toastInfo)
	}
	go func() {
		defer a.endChatSending(key)
		if c == nil {
			c, effAddr = a.awaitTransport(key, sendReconnectWait)
			if c == nil {
				err := errors.New(tr().AppNotSentNotConnected())
				a.notifyToastWithKind(err.Error(), toastError)
				if onDone != nil {
					onDone(err)
				}
				return
			}
			a.dismissToast()
		}
		// hc can hold a send while the terminal has an unfinished draft (60s by default).
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		err := submitChat(ctx, c, effAddr, text, kind, mode)
		if err != nil {
			a.notifyToastWithKind(chatSendError(err), toastError)
		}
		if onDone != nil {
			onDone(err)
		}
	}()
}

// sendReconnectWait is how long a send waits for a dropped link to come back before it gives up.
var sendReconnectWait = 12 * time.Second

// instanceKnown reports whether the instance is one the pool keeps trying to reach, so a missing
// client is a link on its way back rather than a host that is not set up.
func (a *App) instanceKnown(id string) bool {
	if a == nil || a.pool == nil || id == "" {
		return false
	}
	for _, sn := range a.pool.Snapshots() {
		if sn.InstanceID == id {
			return true
		}
	}
	return false
}

// awaitTransport waits up to d for key's instance to be reachable again, off the UI thread.
func (a *App) awaitTransport(key TermKey, d time.Duration) (*hc.Client, string) {
	deadline := time.Now().Add(d)
	for {
		if c, addr, _ := a.ResolveTransport(key); c != nil {
			return c, addr
		}
		if time.Now().After(deadline) {
			return nil, ""
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// PressTo sends logical keys to key.
func (a *App) PressTo(key TermKey, keys ...string) {
	c, effAddr, _ := a.ResolveTransport(key)
	if c == nil {
		a.notifyToastWithKind(tr().AppInstanceNotConnected(), toastError)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := c.Keys(ctx, effAddr, keys...); err != nil {
			a.notifyToastWithKind(explain(err), toastError)
		}
	}()
}

// promptCacheEntry is the latest screen read of a blocked terminal. A question card is derived from
// it and the transcript's pending question whenever either changes, so no read carries the question.
type promptCacheEntry struct {
	screen    string
	term      hc.Terminal       // t as it stood when the read began
	prompt    InteractivePrompt // the permission dialog on screen, when valid
	valid     bool
	checked   bool
	checkedAt time.Time
	sig       string
	retries   int       // reads taken since the status last changed, while the dialog was not drawn yet
	rereading bool      // another read is scheduled because the dialog was not drawn yet
	since     time.Time // when the first read of this status landed
}

// askGrace is how long a question's card shows as loading, not as the fallback, while the
// dialog is still being drawn or the transcript has not shown the question yet. Claude Code
// reports a question before it draws it and before the app's next look at its transcript.
const askGrace = 5 * time.Second

// promptRetryDelays space the re-reads of a blocked terminal whose dialog is not on screen yet:
// Claude Code reports a question or a permission before it draws the dialog, so the first read
// often shows only "Waiting for permission…". The status stays the same once the dialog is
// drawn, so nothing else would read the screen again.
var promptRetryDelays = []time.Duration{
	250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second,
	3 * time.Second, 5 * time.Second, 8 * time.Second, 12 * time.Second,
}

// promptScreenDrawn reports whether screen shows the dialog that a terminal blocked on status
// kind waits on: for a question, an option row under the ❯ cursor; otherwise a permission card
// ParseInteractivePrompt could read (valid).
func promptScreenDrawn(screen, kind string, valid bool) bool {
	if valid {
		return true
	}
	if kind != "question" {
		return false
	}
	for _, l := range strings.Split(screen, "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "❯") && reAskRow.MatchString(t) {
			return true
		}
	}
	return false
}

// promptRead is the screen read in flight for a terminal. A newer read supersedes it.
type promptRead struct {
	gen uint64
	sig string
}

func (a *App) bumpPromptRev() {
	if a == nil || a.promptRev == nil {
		return
	}
	a.post(func() {
		a.promptRev.Set(a.promptRev.GetUntracked() + 1)
	})
}

// SetTestPrompt seeds a parsed permission InteractivePrompt directly into cache (for UI unit tests).
func (a *App) SetTestPrompt(key TermKey, p InteractivePrompt) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.promptCache == nil {
		a.promptCache = make(map[TermKey]promptCacheEntry)
	}
	a.promptCache[key] = promptCacheEntry{prompt: p, valid: true, checked: true, checkedAt: time.Now(), sig: "test"}
	a.mu.Unlock()
	a.bumpPromptRev()
}

// CachedPrompt returns the card for key from its latest screen read, plus whether a read is in
// flight. While the terminal is blocked on a question, the card answers pq, the transcript's
// pending question, as its dialog stands on screen, or there is none. Otherwise it is the
// permission dialog on screen.
func (a *App) CachedPrompt(key TermKey, term hc.Terminal, pq *PendingQuestion) (prompt InteractivePrompt, ok bool, loading bool) {
	if a == nil || key == (TermKey{}) {
		return InteractivePrompt{}, false, false
	}
	if a.promptRev != nil {
		_ = a.promptRev.Get()
	}
	a.mu.Lock()
	ent, exists := a.promptCache[key]
	_, loading = a.promptInFly[key]
	a.mu.Unlock()
	// Claude Code's own report of a tool permission makes the card without the screen; a screen
	// read of the same dialog only adds its other choices.
	if sp, isPerm := ParseStatusPermission(term); isPerm {
		var screen *InteractivePrompt
		if exists && ent.valid {
			screen = &ent.prompt
		}
		return statusPermissionPrompt(sp, screen), true, false
	}
	switch {
	case !exists:
		return InteractivePrompt{}, false, loading
	case !askBlocked(ent.term):
		return ent.prompt, ent.valid, loading
	case pq == nil:
		return InteractivePrompt{}, false, loading
	}
	d, ok := readAskDialog(ent.screen, DetectHarnessKind(ent.term), *pq)
	if !ok {
		return InteractivePrompt{}, false, loading
	}
	return askPrompt(d, ent.screen), true, loading
}

// AskSettling reports whether a question's card should still show as loading rather than fall
// back to the terminal: a read is under way or scheduled because the dialog was not drawn yet,
// or the first read of this question landed less than askGrace ago and the transcript may not
// show the question yet.
func (a *App) AskSettling(key TermKey) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	ent, ok := a.promptCache[key]
	if _, inFly := a.promptInFly[key]; inFly {
		return true
	}
	if !ok || !askBlocked(ent.term) {
		return false
	}
	return ent.rereading || time.Since(ent.since) < askGrace
}

// PromptInspectChecked reports whether at least one live terminal.read check completed for key.
func (a *App) PromptInspectChecked(key TermKey) bool {
	if a == nil || key == (TermKey{}) {
		return false
	}
	if a.promptRev != nil {
		_ = a.promptRev.Get()
	}
	a.mu.Lock()
	ent := a.promptCache[key]
	a.mu.Unlock()
	return ent.checked
}

// ClearPromptCache removes any cached prompt state and invalidates in-flight reads for key.
func (a *App) ClearPromptCache(key TermKey) {
	if a == nil || key == (TermKey{}) {
		return
	}
	a.mu.Lock()
	if a.promptGen == nil {
		a.promptGen = make(map[TermKey]uint64)
	}
	a.promptGen[key]++
	_, had := a.promptCache[key]
	_, reading := a.promptInFly[key]
	delete(a.promptCache, key)
	delete(a.promptInFly, key)
	a.mu.Unlock()
	if had || reading {
		a.bumpPromptRev()
	}
}

// InspectPrompt asynchronously reads the visible TUI screen of a blocked terminal, deduplicated by
// status signature and a 1.8s throttle window. A forced call, or one whose status differs from the
// read in flight, starts a read that supersedes it.
func (a *App) InspectPrompt(key TermKey, term hc.Terminal, force bool) {
	a.inspectPrompt(key, term, force, 0)
}

// inspectPrompt is InspectPrompt for the retry-th re-read of a dialog not drawn yet.
func (a *App) inspectPrompt(key TermKey, term hc.Terminal, force bool, retry int) {
	if a == nil || key == (TermKey{}) {
		return
	}
	c, effAddr, _ := a.ResolveTransport(key)
	if c == nil {
		return
	}
	sig := term.StateWord()
	if term.Status != nil {
		sig += "|" + term.Status.Kind + "|" + term.Status.Msg
	}
	if term.StatusMS != nil {
		sig += fmt.Sprintf("|%d", *term.StatusMS)
	}

	a.mu.Lock()
	if a.promptInFly == nil {
		a.promptInFly = make(map[TermKey]promptRead)
	}
	if a.promptCache == nil {
		a.promptCache = make(map[TermKey]promptCacheEntry)
	}
	if a.promptGen == nil {
		a.promptGen = make(map[TermKey]uint64)
	}
	if !force {
		rd, reading := a.promptInFly[key]
		ent, cached := a.promptCache[key]
		if (reading && rd.sig == sig) || (!reading && cached && ent.sig == sig && time.Since(ent.checkedAt) < 1800*time.Millisecond) {
			a.mu.Unlock()
			return
		}
	}
	a.promptGen[key]++
	gen := a.promptGen[key]
	a.promptInFly[key] = promptRead{gen: gen, sig: sig}
	a.mu.Unlock()
	a.bumpPromptRev()

	harness := DetectHarnessKind(term)
	statusKind := ""
	if term.Status != nil {
		statusKind = term.Status.Kind
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rr, err := c.Read(ctx, effAddr, 0)
		a.mu.Lock()
		if a.promptGen[key] != gen {
			a.mu.Unlock()
			return
		}
		delete(a.promptInFly, key)
		if err == nil {
			ent := promptCacheEntry{screen: rr.Text, term: term, checked: true, checkedAt: time.Now(), sig: sig, retries: retry, since: time.Now()}
			if prev, ok := a.promptCache[key]; ok && prev.sig == sig && !prev.since.IsZero() {
				ent.since = prev.since
			}
			if strings.TrimSpace(rr.Text) != "" {
				ent.prompt, ent.valid = ParseInteractivePrompt(rr.Text, harness, statusKind)
			}
			ent.rereading = term.StateWord() == "blocked" && retry < len(promptRetryDelays) && !promptScreenDrawn(rr.Text, statusKind, ent.valid)
			a.promptCache[key] = ent
			if askBlocked(term) && ent.since.Equal(ent.checkedAt) {
				// The card stops showing as loading once the grace is over: show what it has then.
				time.AfterFunc(askGrace, a.bumpPromptRev)
			}
			if ent.rereading {
				time.AfterFunc(promptRetryDelays[retry], func() {
					a.mu.Lock()
					stale := a.promptGen[key] != gen
					a.mu.Unlock()
					if at, ok := a.FindTerminalSafe(key); ok && !stale && at.Terminal.StateWord() == "blocked" {
						a.inspectPrompt(key, at.Terminal, true, retry+1)
					}
				})
			}
		} else if _, exists := a.promptCache[key]; !exists {
			// A failed read keeps the last screen: a card it no longer fits fails when derived or driven.
			a.promptCache[key] = promptCacheEntry{checked: true, checkedAt: time.Now(), sig: sig}
		}
		a.mu.Unlock()
		a.bumpPromptRev()
	}()
}

// SubmitPromptChoice verifies the live terminal screen and sends exact TUI inputs for a multi-option
// permission choice, single/multi-select question answer, inline Other text, or tab switch.
func (a *App) SubmitPromptChoice(key TermKey, req PromptSubmitRequest, onDone func(error)) {
	c, effAddr, effKey := a.ResolveTransport(key)
	if c == nil {
		err := errors.New(tr().AppInstanceDisconnected())
		a.notifyToastWithKind(err.Error(), toastError)
		if onDone != nil {
			onDone(err)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		err := DriveInteractivePrompt(ctx, c, effAddr, req)
		// Re-read the screen either way: the dialog moved on after a tap, or before one that was
		// refused. The second read lands after the frames a harness draws while it redraws.
		for _, after := range []time.Duration{220 * time.Millisecond, 900 * time.Millisecond} {
			time.AfterFunc(after, func() {
				if at, ok := a.FindTerminalSafe(effKey); ok && at.Terminal.StateWord() == "blocked" {
					a.InspectPrompt(effKey, at.Terminal, true)
				}
			})
		}
		if err != nil {
			a.notifyToastWithKind(explain(err), toastError)
			if onDone != nil {
				a.post(func() { onDone(err) })
			}
			return
		}
		if req.Expected.MultiSelect {
			a.notifyToastWithKind(tr().AppChoiceRecorded(), toastSuccess)
		} else if req.OptionIndex >= 0 && req.OptionIndex < len(req.Expected.Options) {
			lbl := singleLineClip(req.Expected.Options[req.OptionIndex].Label, 28)
			a.notifyToastWithKind(tr().AppChoiceSelected(lbl), toastSuccess)
		}
		if onDone != nil {
			a.post(func() { onDone(nil) })
		}
	}()
}

// InlineApprove must act on the permission the user saw, not the next dialog.
func (a *App) InlineApprove(key TermKey, allow bool) {
	if nextKey, _, migrated := a.ResolveRouteKey(key); migrated {
		key = nextKey
	}
	cur, ok := a.FindTerminal(key)
	if !ok {
		a.notifyToastWithKind(tr().AppTerminalGone(), toastError)
		return
	}
	if !CanInlineApprove(cur.Terminal) {
		a.notifyToastWithKind(tr().AppCheckInTerminal(), toastInfo)
		return
	}
	shown, ok, _ := a.CachedPrompt(key, cur.Terminal, nil)
	if !ok {
		a.InspectPrompt(key, cur.Terminal, true)
		a.notifyToastWithKind(tr().AppPromptNotRecognized(), toastWarn)
		return
	}
	req, err := inlineApprovalRequest(shown, allow)
	if err != nil {
		a.notifyToastWithKind(err.Error(), toastError)
		return
	}
	a.SubmitPromptChoice(key, req, func(err error) {
		if err == nil {
			a.ClearPromptCache(key)
		}
	})
}

// InterruptTo stops the current turn on key.
func (a *App) InterruptTo(key TermKey) {
	c, effAddr, _ := a.ResolveTransport(key)
	if c == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := c.Interrupt(ctx, effAddr); err != nil {
			a.notifyToastWithKind(explain(err), toastError)
		}
	}()
}

// KillTerminal terminates a live terminal.
func (a *App) KillTerminal(key TermKey) {
	c, effAddr, _ := a.ResolveTransport(key)
	if c == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if _, err := c.Kill(ctx, effAddr); err != nil {
			a.notifyToastWithKind(explain(err), toastError)
			return
		}
		a.notifyToastWithKind(tr().AppTerminalKilled(), toastSuccess)
	}()
}

// RemoveTerminal cleans up a finished terminal.
func (a *App) RemoveTerminal(key TermKey) {
	c, effAddr, _ := a.ResolveTransport(key)
	if c == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := c.Rm(ctx, effAddr); err != nil {
			a.notifyToastWithKind(explain(err), toastError)
			return
		}
		a.notifyToastWithKind(tr().AppTerminalRemoved(), toastSuccess)
	}()
}

// CreateTerminal runs a template or shell on instanceID (optionally on a remote machine via p.On).
func (a *App) CreateTerminal(ctx context.Context, instanceID string, p hc.RunParams) (TermKey, error) {
	c := a.pool.ClientFor(instanceID)
	if c == nil {
		return TermKey{}, errors.New(tr().AppTargetOffline())
	}
	res, err := c.Run(ctx, desktopRunParams(p, a.desktopTerms(instanceID)))
	if err != nil {
		return TermKey{}, err
	}
	return TermKey{InstanceID: instanceID, Addr: res.Address}, nil
}

// UploadFileTo uploads data beside key via chunked terminal.put and appends its remote path to the composer.
func (a *App) UploadFileTo(key TermKey, name string, data []byte) {
	c, effAddr, effKey := a.ResolveTransport(key)
	if c == nil {
		a.notifyToastWithKind(tr().AppUploadNotConnected(), toastError)
		return
	}
	a.notifyToastWithKind(tr().AppUploading(name), toastInfo)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := c.PutFile(ctx, effAddr, name, data)
		if err != nil {
			a.notifyToastWithKind(explain(err), toastError)
			return
		}
		a.post(func() {
			prev := a.Compose(effKey.String())
			if prev != "" && !strings.HasSuffix(prev, " ") {
				prev += " "
			}
			a.setCompose(effKey.String(), prev+res.Path)
			a.notifyToastWithKind(tr().AppUploaded(res.Path), toastSuccess)
		})
	}()
}

// Legacy single-address helpers retained for screens.go compatibility until Task 6.
func (a *App) Watch(addr string)                 {}
func (a *App) Unwatch(addr string)               {}
func (a *App) Send(addr, text string)            { a.SendTo(TermKey{Addr: addr}, text) }
func (a *App) Press(addr string, keys ...string) { a.PressTo(TermKey{Addr: addr}, keys...) }
func (a *App) Interrupt(addr string)             { a.InterruptTo(TermKey{Addr: addr}) }
func (a *App) Text(addr string) string           { return a.texts.Get()[addr] }
func (a *App) Compose(key string) string         { return a.composes.Get()[key] }
func (a *App) SetCompose(key, text string)       { a.setCompose(key, text) }

func (a *App) setCompose(key, text string) {
	next := make(map[string]string, len(a.composes.Get())+1)
	for k, v := range a.composes.Get() {
		next[k] = v
	}
	next[key] = text
	a.composes.Set(next)
}

// notifyToastWithKind shows msg as a toast of the kind its caller states. The kind is never read
// off the words: they change with the language, and a guess that fits one misses in the other.
func (a *App) notifyToastWithKind(msg string, kind toastKind) {
	clean := strings.TrimSpace(msg)
	if clean == "" {
		a.dismissToast()
		return
	}
	a.mu.Lock()
	a.toastSeq++
	seq := a.toastSeq
	if a.toastTimer != nil {
		a.toastTimer.Stop()
		a.toastTimer = nil
	}
	dur := a.toastDurationOverride
	if dur <= 0 {
		dur = toastDurationFor(kind, clean)
	}
	a.toastTimer = time.AfterFunc(dur, func() {
		a.mu.Lock()
		if a.toastSeq != seq {
			a.mu.Unlock()
			return
		}
		a.toastTimer = nil
		a.mu.Unlock()
		a.post(func() {
			if cur := a.toast.GetUntracked(); cur.Seq != seq {
				return
			}
			a.toast.Set(toastNotice{})
			a.toastMsg.Set("")
		})
	})
	a.mu.Unlock()

	a.post(func() {
		a.toast.Set(toastNotice{Msg: clean, Kind: kind, Seq: seq})
		a.toastMsg.Set(clean)
		if a.cx != nil && !a.cx.Env().Simulated() {
			switch kind {
			case toastSuccess:
				a.cx.PlayHaptic(core.HapticSuccess)
			case toastWarn:
				a.cx.PlayHaptic(core.HapticWarning)
			case toastError:
				a.cx.PlayHaptic(core.HapticError)
			}
		}
	})
}

func (a *App) dismissToast() {
	a.stopToastTimer()
	a.post(func() {
		a.toast.Set(toastNotice{})
		a.toastMsg.Set("")
	})
}

func (a *App) dismissToastSync() {
	a.stopToastTimer()
	a.toast.Set(toastNotice{})
	a.toastMsg.Set("")
}

func (a *App) stopToastTimer() {
	a.mu.Lock()
	a.toastSeq++
	if a.toastTimer != nil {
		a.toastTimer.Stop()
		a.toastTimer = nil
	}
	a.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Preferences & Snippets persistence

func loadPrefs(cx *core.Scope) AppPrefs {
	p := defaultPrefs()
	if cx == nil {
		return p
	}
	if raw, ok := cx.Storage().GetItem(prefsKey); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	p.FrameCacheOn = true // keeping recent sessions' screens is no longer a choice: a stored off reads as on
	if p.VTFontSize < 10 || p.VTFontSize > 16 {
		p.VTFontSize = 12
	}
	if p.BodyFontSize < 13 || p.BodyFontSize > 19 {
		p.BodyFontSize = 15
	}
	if p.ThemeMode == "" {
		p.ThemeMode = ThemeLight
	}
	if p.ThemePreset == "" {
		p.ThemePreset = PresetStudio
	}
	if p.VTThemeMode == "" {
		p.VTThemeMode = VTFollowTheme
	}
	if p.VTColorScheme == "" {
		p.VTColorScheme = VTSchemeGraphite
	}
	if p.BodyFont == "" {
		p.BodyFont = BodyFontSans
	}
	if p.MonoFont == "" {
		p.MonoFont = MonoFontJetBrains
	}
	if p.DefaultSendMode != chatQueue && p.DefaultSendMode != chatSteer {
		p.DefaultSendMode = chatQueue
	}
	if p.SessionSort != SortActiveNewest && p.SessionSort != SortActiveOldest && p.SessionSort != SortManual {
		p.SessionSort = SortActiveNewest
	}
	return p
}

func (a *App) savePrefs() {
	if a.cx == nil {
		return
	}
	p := AppPrefs{
		ThemeMode:          a.themeMode.Get(),
		ThemePreset:        a.themePreset.Get(),
		VTThemeMode:        a.vtThemeMode.Get(),
		VTColorScheme:      a.vtColorScheme.Get(),
		VTFontSize:         a.vtFontSize.Get(),
		BodyFont:           a.bodyFont.Get(),
		MonoFont:           a.monoFont.Get(),
		BodyFontSize:       a.bodyFontSize.Get(),
		ObserveDefault:     a.observeDefault.Get(),
		FrameCacheOn:       a.frameCacheOn.Get(),
		NotifyAlerts:       a.notifyAlerts.Get(),
		KeepAlive:          a.keepAliveOn.Get(),
		AutoUpdate:         a.autoUpdate.Get(),
		LastUpdateCheck:    a.lastUpdateCheck,
		DefaultSendMode:    a.defaultSendMode.Get(),
		SessionSort:        a.sessionSort.Get(),
		ManualSessionOrder: append([]string(nil), a.manualSessionOrder.Get()...),
		Language:           a.language.Get(),
	}
	if raw, err := json.Marshal(p); err == nil {
		a.cx.Storage().SetItem(prefsKey, string(raw))
	}
}

func (a *App) SetThemeMode(m ThemeMode) {
	a.themeMode.Set(m)
	ApplyAppearance(a.cx, m)
	a.savePrefs()
}

// SetLanguage picks the app's language: "" follows the system, else "zh-Hans" or "en".
// The root view rebuilds in it (main.go), so every word changes at once.
func (a *App) SetLanguage(l string) {
	l = normalizeLanguage(l)
	a.language.Set(l)
	if a.cx != nil {
		a.cx.SetLocale(l)
		// The phrases a fresh install offers follow the language until the person saves their own.
		if raw, ok := a.cx.Storage().GetItem(snippetsKey); !ok || raw == "" {
			a.snippets.Set(defaultSnippetsIn(locales.In(i18n.Language(a.cx))))
		}
	}
	a.savePrefs()
}

func (a *App) SetThemePreset(p ThemePreset) {
	if p == "" {
		p = PresetStudio
	}
	a.themePreset.Set(p)
	if a.cx != nil {
		a.cx.SetTheme(AppThemeFor(p))
	}
	a.savePrefs()
}

func (a *App) SetVTThemeMode(m VTThemeMode) {
	a.vtThemeMode.Set(m)
	a.savePrefs()
}

func (a *App) SetVTColorScheme(s VTColorScheme) {
	if s == "" {
		s = VTSchemeGraphite
	}
	a.vtColorScheme.Set(s)
	a.savePrefs()
}

// Font size bounds, in points, for the terminal and code text and for the chat body.
const (
	vtFontMin   float32 = 10
	vtFontMax   float32 = 16
	bodyFontMin float32 = 13
	bodyFontMax float32 = 19
)

func (a *App) SetVTFontSize(sz float32) {
	if sz < vtFontMin {
		sz = vtFontMin
	}
	if sz > vtFontMax {
		sz = vtFontMax
	}
	a.vtFontSize.Set(sz)
	a.savePrefs()
}

func (a *App) SetBodyFont(f BodyFontPreset) {
	if f == "" {
		f = BodyFontSans
	}
	a.bodyFont.Set(f)
	a.savePrefs()
}

func (a *App) SetMonoFont(f MonoFontPreset) {
	if f == "" {
		f = MonoFontJetBrains
	}
	a.monoFont.Set(f)
	a.savePrefs()
}

func (a *App) SetBodyFontSize(sz float32) {
	if sz < bodyFontMin {
		sz = bodyFontMin
	}
	if sz > bodyFontMax {
		sz = bodyFontMax
	}
	a.bodyFontSize.Set(sz)
	a.savePrefs()
}

// BodyFontFamily returns the reactive reading typeface stack for Chat & prose.
func (a *App) BodyFontFamily() string {
	return ResolveBodyFontFamily(a.bodyFont.Get(), a.monoFont.Get())
}

// MonoFontFamily returns the reactive monospace typeface stack for code blocks & VT terminals.
func (a *App) MonoFontFamily() string {
	return ResolveMonoFontFamily(a.monoFont.Get())
}

// BodyFontSize returns the user's configured reading body font size in points.
func (a *App) BodyFontSize() core.Points {
	return core.Points(a.bodyFontSize.Get())
}

func (a *App) SetObserveDefault(v bool) {
	a.observeDefault.Set(v)
	a.savePrefs()
}

// AutoUpdate reports whether the app checks for updates by itself: the app's own preference on
// Android, NSGo's updater elsewhere.
func (a *App) AutoUpdate(cx *core.Scope) bool {
	if cx != nil && cx.Env().OS() == core.OSAndroid {
		return a.autoUpdate.Get()
	}
	return cx != nil && updater.Status(cx).AutomaticChecks
}

func (a *App) SetAutoUpdate(cx *core.Scope, v bool) {
	if cx != nil && cx.Env().OS() == core.OSAndroid {
		a.autoUpdate.Set(v)
		a.savePrefs()
		return
	}
	if cx != nil {
		updater.SetAutomaticChecks(cx, v)
	}
}

func (a *App) SetNotifyAlerts(v bool) {
	a.notifyAlerts.Set(v)
	a.savePrefs()
	a.syncBackgroundChecks()
}

// DefaultSendMode returns the user's preferred behavior when sending messages to a busy agent (chatQueue or chatSteer).
func (a *App) DefaultSendMode() chatSubmitMode {
	if a == nil || a.defaultSendMode == nil {
		return chatQueue
	}
	m := a.defaultSendMode.Get()
	if m != chatQueue && m != chatSteer {
		return chatQueue
	}
	return m
}

// SessionSort returns the active Home session sort mode.
func (a *App) SessionSort() SessionSortMode {
	if a.sessionSort == nil {
		return SortActiveNewest
	}
	m := a.sessionSort.Get()
	if m != SortActiveNewest && m != SortActiveOldest && m != SortManual {
		return SortActiveNewest
	}
	return m
}

// SetSessionSort updates and persists the Home session sort mode.
func (a *App) SetSessionSort(m SessionSortMode) {
	if m != SortActiveNewest && m != SortActiveOldest && m != SortManual {
		m = SortActiveNewest
	}
	a.sessionSort.Set(m)
	a.savePrefs()
}

// ManualSessionOrder returns the persisted manual session ordering.
func (a *App) ManualSessionOrder() []string {
	if a.manualSessionOrder == nil {
		return nil
	}
	return a.manualSessionOrder.Get()
}

// ReorderSession moves fromKey relative to toKey (seeding from visibleKeys), switches to SortManual, and persists.
func (a *App) ReorderSession(fromKey, toKey string, visibleKeys []string, placeAfter bool) {
	if fromKey == "" || toKey == "" || fromKey == toKey {
		return
	}
	cur := a.manualSessionOrder.GetUntracked()
	base := make([]string, 0, len(visibleKeys)+len(cur))
	seen := make(map[string]bool, len(visibleKeys)+len(cur))
	for _, k := range visibleKeys {
		if k != "" && !seen[k] {
			seen[k] = true
			base = append(base, k)
		}
	}
	for _, k := range cur {
		if k != "" && !seen[k] {
			seen[k] = true
			base = append(base, k)
		}
	}
	next := ReorderKeySlice(base, fromKey, toKey, placeAfter)
	a.manualSessionOrder.Set(next)
	if a.sessionSort.GetUntracked() != SortManual {
		a.sessionSort.Set(SortManual)
	}
	a.savePrefs()
}

// TouchSessionActivity records recent user interaction with a session so SortActiveNewest reflects it immediately.
func (a *App) TouchSessionActivity(key TermKey) {
	if key == (TermKey{}) {
		return
	}
	nowMS := uint64(time.Now().UnixMilli())
	a.mu.Lock()
	if a.lastActiveMS == nil {
		a.lastActiveMS = make(map[TermKey]uint64)
	}
	if nowMS > a.lastActiveMS[key] {
		a.lastActiveMS[key] = nowMS
	}
	a.mu.Unlock()
}

// LiveActiveMap returns a snapshot copy of observed activity timestamps for sorting.
func (a *App) LiveActiveMap() map[TermKey]uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.lastActiveMS) == 0 {
		return nil
	}
	cp := make(map[TermKey]uint64, len(a.lastActiveMS))
	for k, v := range a.lastActiveMS {
		cp[k] = v
	}
	return cp
}

// SetDefaultSendMode updates and persists the default message send behavior (等待 / 插队).
func (a *App) SetDefaultSendMode(m chatSubmitMode) {
	if m != chatQueue && m != chatSteer {
		m = chatQueue
	}
	a.defaultSendMode.Set(m)
	a.savePrefs()
}

// EffectiveSendMode resolves the submit mode for a harness kind using the user's Settings default.
func (a *App) EffectiveSendMode(kind string) chatSubmitMode {
	if defaultSubmitMode(kind) == chatNormal {
		return chatNormal
	}
	return a.DefaultSendMode()
}

// SteerQueuedChat does not report success until the terminal operation returns.
func (a *App) SteerQueuedChat(key TermKey, text string, onDone func(error)) {
	if !a.beginChatSending(key) {
		onDone(errChatSendInFlight)
		return
	}
	c, effAddr, _ := a.ResolveTransport(key)
	if c == nil {
		a.endChatSending(key)
		onDone(errors.New(tr().AppDisconnectedCheck()))
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := steerQueuedChat(ctx, c, effAddr, text)
		a.endChatSending(key)
		onDone(err)
	}()
}

func loadSnippets(cx *core.Scope) []Snippet {
	if cx != nil {
		if raw, ok := cx.Storage().GetItem(snippetsKey); ok && raw != "" {
			var out []Snippet
			if json.Unmarshal([]byte(raw), &out) == nil && len(out) > 0 {
				return out
			}
		}
	}
	if cx != nil {
		return defaultSnippetsIn(locales.In(i18n.Language(cx)))
	}
	return defaultSnippets()
}

// SaveSnippet adds or updates a snippet and persists it.
func (a *App) SaveSnippet(sn Snippet) {
	if strings.TrimSpace(sn.Text) == "" {
		return
	}
	if sn.ID == "" {
		sn.ID = fmt.Sprintf("sn-%d", time.Now().UnixNano())
	}
	if sn.Label == "" {
		sn.Label = sn.Text
	}
	cur := a.snippets.Get()
	next := make([]Snippet, 0, len(cur)+1)
	replaced := false
	for _, old := range cur {
		if old.ID == sn.ID {
			next = append(next, sn)
			replaced = true
		} else {
			next = append(next, old)
		}
	}
	if !replaced {
		next = append(next, sn)
	}
	a.snippets.Set(next)
	if a.cx != nil {
		if raw, err := json.Marshal(next); err == nil {
			a.cx.Storage().SetItem(snippetsKey, string(raw))
		}
	}
}

// DeleteSnippet removes a snippet by ID.
func (a *App) DeleteSnippet(id string) {
	cur := a.snippets.Get()
	next := make([]Snippet, 0, len(cur))
	for _, old := range cur {
		if old.ID != id {
			next = append(next, old)
		}
	}
	a.snippets.Set(next)
	if a.cx != nil {
		if raw, err := json.Marshal(next); err == nil {
			a.cx.Storage().SetItem(snippetsKey, string(raw))
		}
	}
}

// ---------------------------------------------------------------------------
// problems

// explain turns a failure into the line the UI shows: what happened, then
// what to do about it. Never just "error".
func explain(err error) string {
	var re *hc.RPCError
	if errors.As(err, &re) {
		return rpcRemediation(re)
	}
	var mismatch *hc.HostKeyMismatchError
	if errors.As(err, &mismatch) {
		return mismatch.Error()
	}
	var ask *hc.HostKeyUnknownError
	if errors.As(err, &ask) {
		return ask.Error()
	}
	var exit *hc.RemoteExitError
	if errors.As(err, &exit) {
		if exit.Missing {
			return tr().AppErrRemoteNoHc()
		}
		if exit.Said == "" {
			return tr().AppErrHcConnect()
		}
		return tr().AppErrHcExited(exit.Said)
	}
	// What the error is, where its type says so; the words below catch the same failures when
	// they arrive as text from the host or the SSH library.
	var dns *net.DNSError
	var timeout net.Error
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return tr().AppErrDNS()
	case errors.Is(err, syscall.ECONNREFUSED):
		return tr().AppErrRefused()
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return tr().AppErrTimeout()
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no such host"):
		return tr().AppErrDNS()
	case strings.Contains(msg, "connection refused"):
		return tr().AppErrRefused()
	case strings.Contains(msg, "unable to authenticate"):
		return tr().AppErrAuth()
	case strings.Contains(msg, "missing port"):
		return tr().AppErrAddrFormat()
	case strings.Contains(msg, "hc is not on"):
		return tr().AppErrNoHc()
	case strings.Contains(msg, "hc connect"):
		return tr().AppErrHcConnect()
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline"):
		return tr().AppErrTimeout()
	}
	return tr().AppErrFallback(msg)
}

// rpcRemediation is the "how to fix it" line a person reads under the failure.
// Every kind names the repair, never the symptom alone.
func rpcRemediation(e *hc.RPCError) string {
	switch e.Data.Kind {
	case "not_found":
		return tr().AppRpcNotFound()
	case "machine_unknown":
		return tr().AppRpcMachineUnknown()
	case "finished":
		return tr().AppRpcFinished()
	case "blocked":
		return tr().AppRpcBlocked()
	case "status_mismatch":
		return tr().AppRpcStatusMismatch()
	case "unavailable":
		return tr().AppRpcUnavailable()
	case "config":
		return tr().AppRpcConfig()
	case "needs_target":
		return tr().AppRpcNeedsTarget()
	case "needs_framed":
		return tr().AppRpcNeedsFramed()
	case "name_taken":
		return tr().AppRpcNameTaken()
	case "spawn_failed":
		return tr().AppRpcSpawnFailed()
	case "invalid_params":
		return tr().AppRpcInvalidParams()
	case "cancelled":
		return tr().AppRpcCancelled()
	}
	if e.Message != "" {
		return tr().AppRpcGeneric(e.Method, strconv.Itoa(e.Code), e.Error())
	}
	return tr().AppRpcRetry()
}
