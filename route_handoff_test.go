package main

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSeamlessDirectRelayAlertAndCanonicalID(t *testing.T) {
	// Relay-only snapshot: kr relays mac-mini/t7 (custom peer CoreID="core-mac").
	relayOnly := []InstanceSnapshot{
		{
			InstanceID:   "kr",
			InstanceName: "kr",
			CoreID:       "core-kr",
			Online:       true,
			Machines:     []hc.MachineView{{Name: "mac-mini", ID: "core-mac", Host: "100.64.0.2"}},
			Terminals: []hc.Terminal{
				{Address: "mac-mini/t7", Name: "dev-agent", State: "blocked", Status: &hc.Status{State: "blocked", Kind: "permission", App: "claude", Msg: "Run tests?"}},
			},
		},
	}
	// Direct snapshot added with a completely different custom instance name ("家里的Mac" / ID "home-mac").
	bothOnline := []InstanceSnapshot{
		relayOnly[0],
		{
			InstanceID:   "home-mac",
			InstanceName: "家里的Mac",
			CoreID:       "core-mac",
			Online:       true,
			Terminals: []hc.Terminal{
				{Address: "t7", Name: "dev-agent", State: "blocked", Status: &hc.Status{State: "blocked", Kind: "permission", App: "claude", Msg: "Run tests?"}},
			},
		},
	}

	aggRelay := AggregateTerminals(relayOnly)
	aggDirect := AggregateTerminals(bothOnline)
	if len(aggRelay) != 1 || len(aggDirect) != 1 {
		t.Fatalf("expected 1 terminal in each snapshot, got relay=%d direct=%d", len(aggRelay), len(aggDirect))
	}
	if aggRelay[0].PeerCoreID != "core-mac" {
		t.Fatalf("expected relayed PeerCoreID=core-mac, got %q", aggRelay[0].PeerCoreID)
	}
	if aggRelay[0].CanonicalID() != aggDirect[0].CanonicalID() {
		t.Fatalf("canonical IDs must match across relay (%q) and direct (%q)", aggRelay[0].CanonicalID(), aggDirect[0].CanonicalID())
	}

	// Alert tracker must emit ZERO duplicate notifications when flipping Relay -> Direct -> Relay.
	tr := newAlertTracker()
	_ = tr.diff(relayOnly, aggRelay) // seed silently
	if alerts := tr.diff(bothOnline, aggDirect); len(alerts) != 0 {
		t.Fatalf("expected 0 duplicate alerts on Relay -> Direct switch, got %+v", alerts)
	}
	// Direct drops offline -> Relay takes back over -> still 0 duplicate alerts.
	directOffline := []InstanceSnapshot{
		relayOnly[0],
		{
			InstanceID:   "home-mac",
			InstanceName: "家里的Mac",
			CoreID:       "core-mac",
			Online:       false,
			Terminals:    bothOnline[1].Terminals,
		},
	}
	if alerts := tr.diff(directOffline, AggregateTerminals(directOffline)); len(alerts) != 0 {
		t.Fatalf("expected 0 duplicate alerts on Direct -> Relay failover, got %+v", alerts)
	}
}

func TestSeamlessRouteMigrationPreservesStateAndHotSwitchesActiveSession(t *testing.T) {
	relayKey := TermKey{InstanceID: "kr", Addr: "mac-mini/t1"}
	directKey := TermKey{InstanceID: "home-mac", Addr: "t1"}
	krLocalKey := TermKey{InstanceID: "kr", Addr: "t9"}
	claudePath := "/Users/dev/.claude/projects/-repo/sess-handoff.jsonl"

	relaySnaps := []InstanceSnapshot{
		{
			InstanceID:   "kr",
			InstanceName: "kr",
			CoreID:       "core-kr",
			Online:       true,
			Machines:     []hc.MachineView{{Name: "mac-mini", ID: "core-mac", Host: "100.64.0.2"}},
			Terminals: []hc.Terminal{
				{
					Address:    "mac-mini/t1",
					Name:       "mac-claude",
					Cwd:        "/repo",
					State:      "idle",
					Status:     &hc.Status{State: "idle", App: "claude"},
					Foreground: &hc.Foreground{PID: 5100, Name: "claude", Cwd: "/repo", Argv: []string{"claude"}},
				},
				{
					Address: "t9",
					Name:    "kr-shell",
					State:   "idle",
				},
			},
		},
	}

	directOnlineSnaps := []InstanceSnapshot{
		relaySnaps[0],
		{
			InstanceID:   "home-mac",
			InstanceName: "家里的Mac",
			CoreID:       "core-mac",
			Online:       true,
			Terminals: []hc.Terminal{
				{
					Address:    "t1",
					Name:       "mac-claude",
					Cwd:        "/repo",
					State:      "idle",
					Status:     &hc.Status{State: "idle", App: "claude"},
					Foreground: &hc.Foreground{PID: 5100, Name: "claude", Cwd: "/repo", Argv: []string{"claude"}},
				},
			},
		},
	}

	directOfflineSnaps := []InstanceSnapshot{
		relaySnaps[0],
		{
			InstanceID:   "home-mac",
			InstanceName: "家里的Mac",
			CoreID:       "core-mac",
			Online:       false,
			Terminals:    directOnlineSnaps[1].Terminals,
		},
	}

	var appRef *App
	var uiRef *uiController

	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		a.SeedSnapshots(relaySnaps)

		fb := &fakeTranscriptBackend{
			terms: map[TermKey]AggregatedTerminal{
				relayKey:  {Key: relayKey, CoreID: "core-kr", PeerCoreID: "core-mac", Relayed: true, RelayVia: "kr", Terminal: relaySnaps[0].Terminals[0]},
				directKey: {Key: directKey, CoreID: "core-mac", PeerCoreID: "core-mac", Relayed: false, Terminal: directOnlineSnaps[1].Terminals[0]},
			},
			files: map[string][]string{
				"mac-mini::/Users/dev/.claude/sessions/5100.json": {`{"pid":5100,"sessionId":"sess-handoff","cwd":"/repo"}`},
				"mac-mini::" + claudePath: {
					`{"type":"user","uuid":"u1","message":{"role":"user","content":"测试无感切换"}}`,
					`{"type":"assistant","uuid":"a1","message":{"id":"m1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"中继阶段已加载消息。"}]}}`,
				},
				"::/Users/dev/.claude/sessions/5100.json": {`{"pid":5100,"sessionId":"sess-handoff","cwd":"/repo"}`},
				"::" + claudePath: {
					`{"type":"user","uuid":"u1","message":{"role":"user","content":"测试无感切换"}}`,
					`{"type":"assistant","uuid":"a1","message":{"id":"m1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"中继阶段已加载消息。"}]}}`,
					`{"type":"assistant","uuid":"a2","message":{"id":"m2","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"切到直连后增量同步成功。"}]}}`,
				},
			},
		}
		a.transcriptResolver.SetHome("kr", "mac-mini", "/Users/dev")
		a.SetTranscriptBackend(fb)

		node, ctrl := rootWithController(cx, a)
		appRef = a
		uiRef = ctrl
		return node
	}, nsgotest.Size(390, 844))

	// 1. User sets manual sort order, types an unsent draft, and opens relayed kr::mac-mini/t1.
	appRef.ReorderSession(relayKey.String(), krLocalKey.String(), []string{krLocalKey.String(), relayKey.String()}, false)
	appRef.SetCompose(relayKey.String(), "未发送的草稿")
	uiRef.openSession(appRef.cx, relayKey)
	origChat := uiRef.activeChat.Get()
	origTerm := uiRef.activeTerm.Get()
	_ = origChat.RefreshSync(t.Context())
	h.Settle()
	h.Find("text:中继阶段已加载消息。")
	h.Find("text:/中继 kr/") // the session says which route it is on

	// 2. Direct home-mac comes online -> SeedSnapshots + OnPoolSync triggers seamless hot-switch!
	appRef.SeedSnapshots(directOnlineSnaps)
	appRef.mu.Lock()
	syncFn := appRef.onPoolSync
	appRef.mu.Unlock()
	if syncFn != nil {
		syncFn()
	}
	h.Settle()

	if got := uiRef.activeSession.Get(); got != directKey {
		t.Fatalf("expected activeSession hot-switched to direct %v, got %v", directKey, got)
	}
	if uiRef.activeChat.Get() != origChat {
		t.Fatal("expected active ChatSessionController preserved in place (zero unmount/flicker)")
	}
	if origChat.Key() != directKey {
		t.Fatalf("expected ChatSessionController rebound to %v, got %v", directKey, origChat.Key())
	}
	if uiRef.activeTerm.Get() != origTerm || origTerm.Key() != directKey {
		t.Fatalf("expected SessionTerminal rebound in place to %v, got %v", directKey, origTerm.Key())
	}
	if draft := appRef.Compose(directKey.String()); draft != "未发送的草稿" {
		t.Fatalf("expected unsent draft migrated to direct key, got %q", draft)
	}
	order := appRef.ManualSessionOrder()
	if len(order) < 2 || order[0] != directKey.String() || order[1] != krLocalKey.String() {
		t.Fatalf("expected manual sort order migrated to [%s, %s], got %v", directKey.String(), krLocalKey.String(), order)
	}
	if toast := appRef.toast.Get().Msg; toast != "" {
		t.Fatalf("an upgrade to direct is silent; got toast %q", toast)
	}
	if len(h.Query("text:/中继 kr/")) != 0 {
		t.Fatal("direct session still labelled as relayed")
	}
	// Verify incremental tail now reads directly (On=="") and loads the new assistant message without losing old ones.
	_ = origChat.RefreshSync(t.Context())
	h.Settle()
	h.Find("text:切到直连后增量同步成功。")

	// 3. Direct home-mac drops offline -> automatically fails back to kr::mac-mini/t1!
	appRef.SeedSnapshots(directOfflineSnaps)
	if syncFn != nil {
		syncFn()
	}
	h.Settle()

	if got := uiRef.activeSession.Get(); got != relayKey {
		t.Fatalf("expected activeSession failed back to relay %v, got %v", relayKey, got)
	}
	if uiRef.activeChat.Get() != origChat || origChat.Key() != relayKey {
		t.Fatalf("expected ChatSessionController rebound back to relay %v, got %v", relayKey, origChat.Key())
	}
	if draft := appRef.Compose(relayKey.String()); draft != "未发送的草稿" {
		t.Fatalf("expected unsent draft migrated back to relay key, got %q", draft)
	}
	orderBack := appRef.ManualSessionOrder()
	if len(orderBack) < 2 || orderBack[0] != relayKey.String() || orderBack[1] != krLocalKey.String() {
		t.Fatalf("expected manual sort order migrated back to [%s, %s], got %v", relayKey.String(), krLocalKey.String(), orderBack)
	}
	if toast := appRef.toast.Get().Msg; !strings.Contains(toast, "自动切换至中继") {
		t.Fatalf("expected relay failover toast, got %q", toast)
	}

	// 4. A flapping direct link fails over again within a minute: the route still follows, without a second toast.
	appRef.toast.Set(toastNotice{})
	appRef.SeedSnapshots(directOnlineSnaps)
	syncFn()
	appRef.SeedSnapshots(directOfflineSnaps)
	syncFn()
	h.Settle()
	if got := uiRef.activeSession.Get(); got != relayKey {
		t.Fatalf("expected relay %v after flap, got %v", relayKey, got)
	}
	if toast := appRef.toast.Get().Msg; toast != "" {
		t.Fatalf("repeated failover within a minute must not toast again, got %q", toast)
	}
}

// TestDirectRouteSettlesBeforeTakingOver keeps a just-reconnected direct core behind its relay until it
// has stayed up for directSettle, so a flapping link does not bounce open sessions between routes.
func TestDirectRouteSettlesBeforeTakingOver(t *testing.T) {
	relay := InstanceSnapshot{
		InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", Online: true,
		Machines:  []hc.MachineView{{Name: "mac-mini", ID: "core-mac"}},
		Terminals: []hc.Terminal{{Address: "mac-mini/t1", State: "idle"}},
	}
	direct := InstanceSnapshot{
		InstanceID: "home-mac", InstanceName: "家里的Mac", CoreID: "core-mac", Online: true,
		Terminals: []hc.Terminal{{Address: "t1", State: "idle"}},
	}
	keys := func(agg []AggregatedTerminal) []string {
		var out []string
		for _, it := range agg {
			out = append(out, it.Key.String())
		}
		return out
	}

	direct.OnlineSince = time.Now()
	if got := keys(AggregateTerminals([]InstanceSnapshot{relay, direct})); len(got) != 1 || got[0] != "kr::mac-mini/t1" {
		t.Fatalf("a direct core that just came up must stay behind its relay, got %v", got)
	}
	direct.OnlineSince = time.Now().Add(-directSettle - time.Second)
	if got := keys(AggregateTerminals([]InstanceSnapshot{relay, direct})); len(got) != 1 || got[0] != "home-mac::t1" {
		t.Fatalf("a settled direct core takes over, got %v", got)
	}
	// With no relay carrying it, a fresh direct core is the only route and shows at once.
	direct.OnlineSince = time.Now()
	if got := keys(AggregateTerminals([]InstanceSnapshot{direct})); len(got) != 1 || got[0] != "home-mac::t1" {
		t.Fatalf("a direct-only core must show at once, got %v", got)
	}
}

func TestSeamlessTransportAndTranscriptFallbackByPeerCoreID(t *testing.T) {
	var a *App
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a = NewApp(cx)
		return core.View{}
	}, nsgotest.Size(390, 844))
	a.pool = NewCorePool(nil, nil)

	krConn1, krConn2 := net.Pipe()
	defer krConn1.Close()
	defer krConn2.Close()
	krClient := hc.NewClient(krConn1)

	macConn1, macConn2 := net.Pipe()
	defer macConn1.Close()
	defer macConn2.Close()
	macClient := hc.NewClient(macConn1)

	closedDone := make(chan struct{})
	close(closedDone)
	krWorker := &coreWorker{host: hc.Host{ID: "kr", Label: "kr"}, client: krClient, cancel: func() {}, done: closedDone}
	macWorker := &coreWorker{host: hc.Host{ID: "home-mac", Label: "家里的Mac"}, client: macClient, cancel: func() {}, done: closedDone}
	a.pool.workers = map[string]*coreWorker{
		"kr":       krWorker,
		"home-mac": macWorker,
	}

	bothOnline := []InstanceSnapshot{
		{
			InstanceID:   "kr",
			InstanceName: "kr",
			CoreID:       "core-kr",
			Online:       true,
			Machines:     []hc.MachineView{{Name: "mac-mini", ID: "core-mac"}},
			Terminals:    []hc.Terminal{{Address: "mac-mini/t1", State: "idle"}},
		},
		{
			InstanceID:   "home-mac",
			InstanceName: "家里的Mac",
			CoreID:       "core-mac",
			Online:       true,
			Terminals:    []hc.Terminal{{Address: "t1", State: "idle"}},
		},
	}
	a.SeedSnapshots(bothOnline)

	// 1. Relay key requested while direct home-mac is online -> upgrades to macClient + "t1"!
	c, addr, effKey := a.ResolveTransport(TermKey{InstanceID: "kr", Addr: "mac-mini/t1"})
	if c != macClient || addr != "t1" || effKey != (TermKey{InstanceID: "home-mac", Addr: "t1"}) {
		t.Fatalf("expected Relay -> Direct transport upgrade (macClient, t1), got c==mac:%v addr=%q effKey=%v", c == macClient, addr, effKey)
	}
	// Transcript backend also skips kr hop when direct home-mac is online.
	backend := &appTranscriptBackend{app: a}
	tc, effOn := backend.resolveClientAndOn("kr", "mac-mini")
	if tc != macClient || effOn != "" {
		t.Fatalf("expected transcript Relay -> Direct fast-path (macClient, on=\"\"), got tc==mac:%v on=%q", tc == macClient, effOn)
	}

	// 2. Direct home-mac drops offline -> fails over to krClient + "mac-mini/t1" via PeerCoreID (despite custom name "home-mac" != "mac-mini")!
	macWorker.mu.Lock()
	macWorker.client = nil
	macWorker.mu.Unlock()
	directOffline := []InstanceSnapshot{
		bothOnline[0],
		{
			InstanceID:   "home-mac",
			InstanceName: "家里的Mac",
			CoreID:       "core-mac",
			Online:       false,
			Terminals:    bothOnline[1].Terminals,
		},
	}
	a.SeedSnapshots(directOffline)

	c2, addr2, effKey2 := a.ResolveTransport(TermKey{InstanceID: "home-mac", Addr: "t1"})
	if c2 != krClient || addr2 != "mac-mini/t1" || effKey2 != (TermKey{InstanceID: "kr", Addr: "mac-mini/t1"}) {
		t.Fatalf("expected Direct -> Relay transport failover (krClient, mac-mini/t1), got c==kr:%v addr=%q effKey=%v", c2 == krClient, addr2, effKey2)
	}
	tc2, effOn2 := backend.resolveClientAndOn("home-mac", "")
	if tc2 != krClient || effOn2 != "mac-mini" {
		t.Fatalf("expected transcript Direct -> Relay failover by PeerCoreID (krClient, on=\"mac-mini\"), got tc==kr:%v on=%q", tc2 == krClient, effOn2)
	}
}
