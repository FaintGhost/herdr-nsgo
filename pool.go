package main

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// TermKey globally identifies a terminal across multiple concurrent herdr-core instances.
type TermKey struct {
	InstanceID string
	Addr       string
}

func (k TermKey) String() string {
	if k.InstanceID == "" {
		return k.Addr
	}
	return k.InstanceID + "::" + k.Addr
}

// AggregatedTerminal pairs a terminal with its owning instance and relay metadata.
type AggregatedTerminal struct {
	Key          TermKey
	InstanceName string
	CoreID       string
	PeerCoreID   string // owning core's CoreID (same as CoreID when direct, MachineView.ID when relayed)
	Relayed      bool
	RelayVia     string
	Terminal     hc.Terminal
}

// CanonicalID returns the route-independent identity "<owningCoreID>::<localAddr>" so the same
// terminal accessed directly (macmini::t1) or via relay (kr::mac-mini/t1) shares one stable ID.
func (a AggregatedTerminal) CanonicalID() string {
	owning := a.PeerCoreID
	if owning == "" && !a.Relayed {
		owning = a.CoreID
	}
	_, localAddr := hc.SplitMachineAddr(a.Key.Addr)
	if owning != "" && localAddr != "" {
		return owning + "::" + localAddr
	}
	return a.Key.String()
}

// InstanceSnapshot is a read-only view of one core instance's live state.
type InstanceSnapshot struct {
	InstanceID   string
	InstanceName string
	Target       string
	User         string
	CoreID       string
	CoreVersion  string
	State        string // disconnected, connecting, connected, error
	Online       bool
	OnlineSince  time.Time // when this connection came up; zero when unknown
	Problem      string
	// AskKey is the host key a first connection is waiting on: the machine answered with it, this
	// device holds no fingerprint for the host, and the connection goes on once the person has
	// confirmed it. Zero otherwise.
	AskKey    HostKeyAsk
	Address   string // the address the live connection uses, one of the host's
	LatencyMS int64
	Machines  []hc.MachineView
	Templates []hc.Template
	Terminals []hc.Terminal
	// Carries is the route choice for the machines this instance can serve, by CoreID: its own core
	// directly, and each machine it relays. True where it is the chosen carrier, false where another
	// route was chosen; a machine with no entry anywhere follows the old rule (direct first).
	Carries map[string]bool
}

// HostKeyAsk is the host key of a machine whose first connection waits for the person's word.
type HostKeyAsk struct {
	Fingerprint string
	KeyType     string
	Address     string
}

// directSettle is how long a direct connection must stay up before it takes a terminal over from
// the relay carrying it, so a flapping link does not bounce open sessions between routes.
const directSettle = 3 * time.Second

// directPreferred reports whether s is online and has stayed up long enough to win over a relay.
func directPreferred(s InstanceSnapshot) bool {
	return s.Online && (s.OnlineSince.IsZero() || time.Since(s.OnlineSince) >= directSettle)
}

// InstanceState is an alias exposed to UI layers.
type InstanceState = InstanceSnapshot

// AggregateTerminals merges terminals across all instances and deduplicates federated
// machine proxies against directly connected cores by CoreInfo.ID / MachineView.ID.
// Direct online connections always win; if a direct core is offline, its relayed view
// through another online core transparently takes over with Relayed=true.
func AggregateTerminals(snaps []InstanceSnapshot) []AggregatedTerminal {
	onlineDirectCoreIDs := make(map[string]bool)
	chosen := make(map[string]bool) // machines whose route was chosen by measurement
	for _, s := range snaps {
		if directPreferred(s) && s.CoreID != "" {
			onlineDirectCoreIDs[s.CoreID] = true
		}
		for id, carries := range s.Carries {
			if carries {
				chosen[id] = true
			}
		}
	}

	// Track which peer CoreIDs actually have active relayed terminals on any online core.
	relayedActiveCoreIDs := make(map[string]bool)
	for _, s := range snaps {
		if !s.Online {
			continue
		}
		machineIDByName := make(map[string]string, len(s.Machines))
		for _, m := range s.Machines {
			if m.Name != "" && m.ID != "" {
				machineIDByName[m.Name] = m.ID
			}
		}
		for _, t := range s.Terminals {
			if prefix, _, hasSlash := strings.Cut(t.Address, "/"); hasSlash {
				if peerCoreID, ok := machineIDByName[prefix]; ok && peerCoreID != "" {
					relayedActiveCoreIDs[peerCoreID] = true
				}
			}
		}
	}

	var out []AggregatedTerminal
	seen := make(map[string]bool)
	seenRelayPeer := make(map[string]bool)

	for _, s := range snaps {
		machineIDByName := make(map[string]string, len(s.Machines))
		for _, m := range s.Machines {
			if m.Name != "" && m.ID != "" {
				machineIDByName[m.Name] = m.ID
			}
		}

		for _, t := range s.Terminals {
			relayed := false
			relayVia := ""
			peerCoreID := ""
			if prefix, subAddr, hasSlash := strings.Cut(t.Address, "/"); hasSlash {
				relayed = true
				relayVia = s.InstanceName
				if pid, ok := machineIDByName[prefix]; ok && pid != "" {
					peerCoreID = pid
					if chosen[peerCoreID] {
						// Measured: only the chosen carrier serves this machine.
						if !s.Carries[peerCoreID] {
							continue
						}
					} else if onlineDirectCoreIDs[peerCoreID] {
						// If this federated peer core is already directly connected & online, suppress duplicate!
						continue
					}
					// If another online core already relayed this same (peerCoreID, subAddr), deduplicate!
					relayDedupeKey := peerCoreID + "::" + subAddr
					if seenRelayPeer[relayDedupeKey] {
						continue
					}
					seenRelayPeer[relayDedupeKey] = true
				}
			}
			key := TermKey{InstanceID: s.InstanceID, Addr: t.Address}
			if seen[key.String()] {
				continue
			}
			if !relayed && s.CoreID != "" && chosen[s.CoreID] {
				// Measured: a direct copy the chosen route does not use stays out, while that route carries it.
				if !s.Carries[s.CoreID] && relayedActiveCoreIDs[s.CoreID] {
					continue
				}
			} else if !directPreferred(s) && s.CoreID != "" && relayedActiveCoreIDs[s.CoreID] {
				// Suppress an offline or still-settling direct core's terminal ONLY if an online relay actually carries terminals for it.
				continue
			}

			owningCoreID := s.CoreID
			if relayed {
				owningCoreID = peerCoreID
			}
			seen[key.String()] = true
			out = append(out, AggregatedTerminal{
				Key:          key,
				InstanceName: s.InstanceName,
				CoreID:       s.CoreID,
				PeerCoreID:   owningCoreID,
				Relayed:      relayed,
				RelayVia:     relayVia,
				Terminal:     t,
			})
		}
	}

	out = dedupeSameSession(out, snaps)

	// Deterministic priority sort: NeedsYou first, then working, then idle/live, then finished; tie-break by CreatedMS desc.
	sort.SliceStable(out, func(i, j int) bool {
		ri := termSortRank(out[i].Terminal)
		rj := termSortRank(out[j].Terminal)
		if ri != rj {
			return ri < rj
		}
		if out[i].Terminal.CreatedMS != out[j].Terminal.CreatedMS {
			return out[i].Terminal.CreatedMS > out[j].Terminal.CreatedMS
		}
		return out[i].Key.String() < out[j].Key.String()
	})
	return out
}

// dedupeSameSession keeps one row per session when two routes still both list it. That happens while
// connections settle, above all on a cold start, where every remembered machine is offline and the rules
// above (which need an online route) can't tell a machine's own copy from the one relayed through another.
// The row on an online connection wins, then the direct one.
func dedupeSameSession(out []AggregatedTerminal, snaps []InstanceSnapshot) []AggregatedTerminal {
	online := make(map[string]bool, len(snaps))
	for _, s := range snaps {
		online[s.InstanceID] = s.Online
	}
	better := func(a, b AggregatedTerminal) bool {
		if oa, ob := online[a.Key.InstanceID], online[b.Key.InstanceID]; oa != ob {
			return oa
		}
		return !a.Relayed && b.Relayed
	}
	at := make(map[string]int, len(out))
	kept := out[:0:0]
	for _, it := range out {
		id := it.CanonicalID()
		if id == it.Key.String() {
			kept = append(kept, it) // owning machine unknown: nothing to match on
			continue
		}
		if i, ok := at[id]; ok {
			if better(it, kept[i]) {
				kept[i] = it
			}
			continue
		}
		at[id] = len(kept)
		kept = append(kept, it)
	}
	return kept
}

// alertTracker computes deduplicated NeedsYou and completion-report notification diffs over AggregateTerminals snapshots.
// It remembers each session for alertMemory even while it is out of the list, so a machine that drops and
// comes back, a route switch or the app's own resume never pushes a completion that was already pushed.
// A completion only pushes when it happens while the app is listening: the session was known and its
// machine online at both the previous and the current diff. What arrives as a machine (re)connects is seeded silently.
type alertTracker struct {
	mu        sync.Mutex
	seeded    bool
	seen      map[string]string    // canonical terminal identity -> last status signature
	lastState map[string]string    // canonical terminal identity -> previous StateWord
	lastSeen  map[string]time.Time // canonical terminal identity -> when it was last in the list
	alias     map[string]string    // route key -> canonical identity it had last time
	online    map[string]bool      // instances online at the previous diff
	now       func() time.Time
}

// alertMemory is how long a session that left the list is still remembered.
const alertMemory = 12 * time.Hour

func newAlertTracker() *alertTracker {
	return &alertTracker{
		seen:      make(map[string]string),
		lastState: make(map[string]string),
		lastSeen:  make(map[string]time.Time),
		alias:     make(map[string]string),
		online:    make(map[string]bool),
		now:       time.Now,
	}
}

// reportsToParent reports whether t is a sub-session: herdr types its result into the session that
// spawned it, so its completion is that session's news, not an inbox item or a notification.
func reportsToParent(t hc.Terminal) bool {
	return t.Parent != nil && *t.Parent != ""
}

// isExplicitCompletionTerminal reports whether a terminal carries an explicit agent completion report.
func isExplicitCompletionTerminal(t hc.Terminal) bool {
	if t.NeedsYou() {
		return false
	}
	if t.Status != nil && t.Status.State == "done" {
		return true
	}
	return t.Finished() && ranAsAgent(t) && (t.Reason == nil || *t.Reason != "killed")
}

// ranAsAgent reports whether the terminal's own program was an agent, by its template or argv.
// A shell an agent once ran in keeps that agent's labels after it leaves; its ending is the
// shell's, not a report.
func ranAsAgent(t hc.Terminal) bool {
	return IsAgentTerminal(hc.Terminal{Argv: t.Argv, Template: t.Template})
}

// completionSignature uniquely identifies one completion event so reading/acknowledging it stays dismissed
// until the terminal runs a newer turn or reports a new completion message.
func completionSignature(t hc.Terminal) string {
	var statusMS, finMS uint64
	if t.StatusMS != nil {
		statusMS = *t.StatusMS
	}
	if t.FinishedMS != nil {
		finMS = *t.FinishedMS
	}
	msg := ""
	if t.Status != nil {
		msg = strings.TrimSpace(t.Status.Msg)
	}
	return fmt.Sprintf("done:%d:%d:%s:%s", statusMS, finMS, t.StateWord(), msg)
}

func (tr *alertTracker) diff(snaps []InstanceSnapshot, agg []AggregatedTerminal) []AggregatedTerminal {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	now := tr.now()
	online := make(map[string]bool, len(snaps))
	for _, s := range snaps {
		if s.Online {
			online[s.InstanceID] = true
		}
	}
	var alerts []AggregatedTerminal
	for _, it := range agg {
		id := it.CanonicalID()
		key := it.Key.String()
		// The identity changes once a machine's core ID is learned; carry what was known under the old one.
		if old, ok := tr.alias[key]; ok && old != id {
			if _, known := tr.lastSeen[id]; !known {
				if sig, ok := tr.seen[old]; ok {
					tr.seen[id] = sig
				}
				if st, ok := tr.lastState[old]; ok {
					tr.lastState[id] = st
				}
			}
		}
		tr.alias[key] = id
		tr.lastSeen[id] = now

		curState := it.Terminal.StateWord()
		prevState, known := tr.lastState[id]
		listening := tr.seeded && known && online[it.Key.InstanceID] && tr.online[it.Key.InstanceID]

		switch {
		case it.Terminal.NeedsYou():
			msg := ""
			kind := ""
			if it.Terminal.Status != nil {
				msg = it.Terminal.Status.Msg
				kind = it.Terminal.Status.Kind
			}
			sig := fmt.Sprintf("%s:%s:%s", curState, kind, msg)
			if tr.seen[id] != sig {
				tr.seen[id] = sig
				if tr.seeded {
					alerts = append(alerts, it)
				}
			}
		case !reportsToParent(it.Terminal) && (isExplicitCompletionTerminal(it.Terminal) || (prevState == "working" && (curState == "idle" || curState == "done"))):
			sig := completionSignature(it.Terminal)
			if tr.seen[id] != sig {
				tr.seen[id] = sig
				if listening {
					alerts = append(alerts, it)
				}
			}
		case curState == "working":
			delete(tr.seen, id)
		}
		tr.lastState[id] = curState
	}
	for id, at := range tr.lastSeen {
		if now.Sub(at) > alertMemory {
			delete(tr.lastSeen, id)
			delete(tr.seen, id)
			delete(tr.lastState, id)
		}
	}
	for key, id := range tr.alias {
		if _, ok := tr.lastSeen[id]; !ok {
			delete(tr.alias, key)
		}
	}
	tr.online = online
	tr.seeded = true
	return alerts
}

// SessionSortMode controls how active sessions are ordered on the Home screen.
type SessionSortMode string

const (
	SortActiveNewest SessionSortMode = "active_newest" // 最近活跃（新→旧）
	SortActiveOldest SessionSortMode = "active_oldest" // 最早活跃（旧→新）
	SortManual       SessionSortMode = "manual"        // 手动拖拽排序
)

func (m SessionSortMode) Label() string {
	switch m {
	case SortActiveOldest:
		return tr().AppSortOldest()
	case SortManual:
		return tr().AppSortManual()
	default:
		return tr().AppSortNewest()
	}
}

// GroupActiveMS returns the latest activity timestamp (ms) across a parent session and its sub-sessions.
func GroupActiveMS(g SessionGroup, live map[TermKey]uint64) uint64 {
	best := g.Primary.Terminal.ActiveMS()
	if live != nil {
		if ts := live[g.Primary.Key]; ts > best {
			best = ts
		}
	}
	for _, ch := range g.Children {
		if ts := ch.Terminal.ActiveMS(); ts > best {
			best = ts
		}
		if live != nil {
			if ts := live[ch.Key]; ts > best {
				best = ts
			}
		}
	}
	return best
}

// SortSessionGroups orders session groups by active time (newest/oldest) or persisted manual drag order.
func SortSessionGroups(groups []SessionGroup, mode SessionSortMode, manualOrder []string, live map[TermKey]uint64) []SessionGroup {
	if len(groups) <= 1 {
		return groups
	}
	out := make([]SessionGroup, len(groups))
	copy(out, groups)

	switch mode {
	case SortActiveOldest:
		sort.SliceStable(out, func(i, j int) bool {
			ai := GroupActiveMS(out[i], live)
			aj := GroupActiveMS(out[j], live)
			if ai != aj {
				return ai < aj
			}
			if out[i].Primary.Terminal.CreatedMS != out[j].Primary.Terminal.CreatedMS {
				return out[i].Primary.Terminal.CreatedMS < out[j].Primary.Terminal.CreatedMS
			}
			return out[i].Primary.Key.String() < out[j].Primary.Key.String()
		})
	case SortManual:
		rank := make(map[string]int, len(manualOrder))
		for idx, k := range manualOrder {
			if _, exists := rank[k]; !exists {
				rank[k] = idx
			}
		}
		// Orders are saved by CanonicalID, so a session keeps its place across routes; orders saved before
		// by route key still apply while the session is on that route.
		place := func(g SessionGroup) (int, bool) {
			if r, ok := rank[g.Primary.CanonicalID()]; ok {
				return r, true
			}
			r, ok := rank[g.Primary.Key.String()]
			return r, ok
		}
		sort.SliceStable(out, func(i, j int) bool {
			ki := out[i].Primary.CanonicalID()
			kj := out[j].Primary.CanonicalID()
			ri, oki := place(out[i])
			rj, okj := place(out[j])
			if oki && okj {
				return ri < rj
			}
			// Brand-new sessions not yet placed manually float cleanly to the top by newest activity.
			if oki != okj {
				return !oki
			}
			ai := GroupActiveMS(out[i], live)
			aj := GroupActiveMS(out[j], live)
			if ai != aj {
				return ai > aj
			}
			return ki < kj
		})
	default: // SortActiveNewest
		sort.SliceStable(out, func(i, j int) bool {
			ai := GroupActiveMS(out[i], live)
			aj := GroupActiveMS(out[j], live)
			if ai != aj {
				return ai > aj
			}
			if out[i].Primary.Terminal.CreatedMS != out[j].Primary.Terminal.CreatedMS {
				return out[i].Primary.Terminal.CreatedMS > out[j].Primary.Terminal.CreatedMS
			}
			return out[i].Primary.Key.String() < out[j].Primary.Key.String()
		})
	}
	return out
}

// ReorderKeySlice moves fromKey to the position of toKey (before or after), seeding from baseOrder.
func ReorderKeySlice(baseOrder []string, fromKey, toKey string, placeAfter bool) []string {
	if fromKey == "" || toKey == "" || fromKey == toKey {
		return append([]string(nil), baseOrder...)
	}
	seen := make(map[string]bool, len(baseOrder)+2)
	clean := make([]string, 0, len(baseOrder)+2)
	for _, k := range baseOrder {
		if k != "" && !seen[k] {
			seen[k] = true
			clean = append(clean, k)
		}
	}
	if !seen[fromKey] {
		clean = append(clean, fromKey)
	}
	if !seen[toKey] {
		clean = append(clean, toKey)
	}
	without := make([]string, 0, len(clean)-1)
	for _, k := range clean {
		if k != fromKey {
			without = append(without, k)
		}
	}
	targetIdx := -1
	for i, k := range without {
		if k == toKey {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return append(without, fromKey)
	}
	insertAt := targetIdx
	if placeAfter {
		insertAt = targetIdx + 1
	}
	res := make([]string, 0, len(without)+1)
	res = append(res, without[:insertAt]...)
	res = append(res, fromKey)
	res = append(res, without[insertAt:]...)
	return res
}

// SessionGroup pairs a top-level parent terminal with any child sub-sessions spawned from it (via Terminal.Parent).
type SessionGroup struct {
	Primary           AggregatedTerminal
	Children          []AggregatedTerminal
	ActiveChildren    int
	AttentionChildren int
}

// GroupSessions nests live child sub-sessions (Terminal.Parent != nil) under their root parent session
// and moves all finished terminals (including exited child/grandchild sub-sessions) into the finished slice
// so active sub-session counts reflect live sub-sessions rather than accumulated historical exited commands.
func GroupSessions(items []AggregatedTerminal) (active []SessionGroup, finished []AggregatedTerminal) {
	byKey := make(map[TermKey]int, len(items))
	for i, it := range items {
		byKey[it.Key] = i
	}

	// Resolve root ancestor key for each item (guards against cycles).
	rootOf := func(it AggregatedTerminal) (TermKey, bool) {
		cur := it
		visited := 0
		for cur.Terminal.Parent != nil && *cur.Terminal.Parent != "" && visited < 8 {
			parentKey := TermKey{InstanceID: cur.Key.InstanceID, Addr: *cur.Terminal.Parent}
			idx, ok := byKey[parentKey]
			if !ok {
				break
			}
			cur = items[idx]
			visited++
		}
		if cur.Key == it.Key {
			return TermKey{}, false
		}
		return cur.Key, true
	}

	childrenByRoot := make(map[TermKey][]AggregatedTerminal)
	isChild := make(map[TermKey]bool)
	var finishedChildren []AggregatedTerminal
	for _, it := range items {
		if rootKey, ok := rootOf(it); ok {
			isChild[it.Key] = true
			if it.Terminal.Finished() {
				finishedChildren = append(finishedChildren, it)
				continue
			}
			childrenByRoot[rootKey] = append(childrenByRoot[rootKey], it)
		}
	}

	for _, it := range items {
		if isChild[it.Key] {
			continue
		}
		kids := childrenByRoot[it.Key]
		if it.Terminal.Finished() && len(kids) == 0 {
			finished = append(finished, it)
			continue
		}
		activeKids := 0
		attnKids := 0
		for _, ch := range kids {
			if ch.Terminal.StateWord() == "working" || ch.Terminal.NeedsYou() {
				activeKids++
			}
			if ch.Terminal.NeedsYou() {
				attnKids++
			}
		}
		active = append(active, SessionGroup{
			Primary:           it,
			Children:          kids,
			ActiveChildren:    activeKids,
			AttentionChildren: attnKids,
		})
	}
	finished = append(finished, finishedChildren...)
	return active, finished
}

func termSortRank(t hc.Terminal) int {
	switch t.StateWord() {
	case "blocked":
		return 0
	case "error":
		return 1
	case "working":
		return 2
	case "live", "idle":
		return 3
	case "done":
		return 4
	default:
		if t.Finished() {
			return 5
		}
		return 3
	}
}

// FrameCache is a thread-safe bounded LRU cache of initial/last VT paint bytes per terminal.
type FrameCache struct {
	mu    sync.Mutex
	cap   int
	order *list.List
	items map[TermKey]*list.Element
}

type frameEntry struct {
	key  TermKey
	data []byte
}

// NewFrameCache returns a FrameCache holding at most capacity sessions (default 24).
func NewFrameCache(capacity int) *FrameCache {
	if capacity <= 0 {
		capacity = 24
	}
	return &FrameCache{
		cap:   capacity,
		order: list.New(),
		items: make(map[TermKey]*list.Element),
	}
}

// Get returns a copy of cached VT bytes and promotes key to MRU.
func (fc *FrameCache) Get(key TermKey) ([]byte, bool) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	el, ok := fc.items[key]
	if !ok {
		return nil, false
	}
	fc.order.MoveToFront(el)
	src := el.Value.(*frameEntry).data
	out := make([]byte, len(src))
	copy(out, src)
	return out, true
}

// Clear forgets every cached screen.
func (fc *FrameCache) Clear() {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	fc.order.Init()
	fc.items = make(map[TermKey]*list.Element)
}

// ForgetInstance forgets the cached screens of instanceID's terminals.
func (fc *FrameCache) ForgetInstance(instanceID string) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	for key, el := range fc.items {
		if key.InstanceID == instanceID {
			fc.order.Remove(el)
			delete(fc.items, key)
		}
	}
}

// Put stores a copy of VT bytes for key, evicting the least recently used session when full.
func (fc *FrameCache) Put(key TermKey, data []byte) {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	if el, ok := fc.items[key]; ok {
		el.Value.(*frameEntry).data = cp
		fc.order.MoveToFront(el)
		return
	}
	el := fc.order.PushFront(&frameEntry{key: key, data: cp})
	fc.items[key] = el
	for fc.order.Len() > fc.cap {
		tail := fc.order.Back()
		if tail == nil {
			break
		}
		fc.order.Remove(tail)
		delete(fc.items, tail.Value.(*frameEntry).key)
	}
}

// Len reports how many sessions are cached.
func (fc *FrameCache) Len() int {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.order.Len()
}

// DialFunc opens a raw JSON-RPC stream to a core host. Cancelling ctx abandons the dial.
type DialFunc func(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error)

// CorePool maintains concurrent framed + events.subscribe connections to multiple herdr-core instances.
type CorePool struct {
	dial       DialFunc
	onChange   func()
	onNeedsYou func(AggregatedTerminal)

	// linkDeadAfter is how long a link may owe an answer with nothing coming back before its
	// client gives it up. dialPatience is how long a dial may run before a wake starts it over.
	// Tests shorten both.
	linkDeadAfter time.Duration
	dialPatience  time.Duration

	mu      sync.Mutex
	workers map[string]*coreWorker
	order   []string
	closed  bool

	// Routes: one selector per machine (CoreID), and the route it chose, as "direct:<instance>" or
	// "relay:<instance>". The probe loop runs while there are hosts; tests drive probeOnce themselves.
	routeMu      sync.Mutex
	selectors    map[string]*routeSelector
	chosenRoute  map[string]string
	probing      bool
	probeLoopOff bool
	stopProbe    chan struct{}
	pausedCores  map[string]bool // machines turned off for now: not relayed by anyone either
	onRoutes     func(map[string][]RouteView)
}

type coreWorker struct {
	pool         *CorePool
	host         hc.Host
	cancel       context.CancelFunc
	done         chan struct{} // closed when run returns
	wakeCh       chan struct{}
	resyncCh     chan struct{}
	resetBackoff atomic.Bool
	// pipeline is set once this machine's core has answered hello framed in this run: its later
	// connects send their first requests with hello (see HelloFramedPipelined).
	pipeline atomic.Bool

	mu          sync.Mutex
	cancelDial  context.CancelFunc // ends the dial in progress; nil between dials
	dialStart   time.Time
	client      *hc.Client
	activeAddr  string                // the address client is connected to
	alts        map[string]*hc.Client // the host's other addresses, connected for measuring
	altDialing  map[string]bool
	moveCh      chan string // an address to move the machine to
	coreID      string
	coreName    string
	coreVersion string
	state       string
	onlineAt    time.Time
	// quietFails counts the failed dials in a row, before this machine first came up in this run,
	// that only say the network is not there yet (see dialFailureIsQuiet).
	quietFails int
	problem    string
	askKey     HostKeyAsk // see InstanceSnapshot.AskKey
	latencyMS  int64
	machines   []hc.MachineView
	templates  []hc.Template
	terminals  map[string]hc.Terminal
	revision   uint64 // Changes to terminal membership or state since the last RPC began.
	termOrder  []string
	notified   map[string]string // addr -> last notified state+msg key
}

// NewCorePool creates a concurrent multi-instance connection pool.
func NewCorePool(dial DialFunc, onChange func()) *CorePool {
	return &CorePool{
		dial:          dial,
		onChange:      onChange,
		linkDeadAfter: 10 * time.Second,
		dialPatience:  8 * time.Second,
		workers:       make(map[string]*coreWorker),
		selectors:     make(map[string]*routeSelector),
		chosenRoute:   make(map[string]string),
		stopProbe:     make(chan struct{}),
	}
}

// OnNeedsYou registers a callback triggered when any terminal transitions into blocked/error.
func (p *CorePool) OnNeedsYou(fn func(AggregatedTerminal)) {
	p.mu.Lock()
	p.onNeedsYou = fn
	p.mu.Unlock()
}

// SetHosts reconciles the pool's running workers against hosts.
func (p *CorePool) SetHosts(hosts []hc.Host) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	desired := make(map[string]hc.Host, len(hosts))
	nextOrder := make([]string, 0, len(hosts))
	p.pausedCores = make(map[string]bool)
	for _, h := range hosts {
		if !h.IsEnabled() && h.CoreID != "" {
			p.pausedCores[h.CoreID] = true
		}
		id := h.EffectiveID()
		desired[id] = h
		nextOrder = append(nextOrder, id)
	}

	// Stop removed or changed workers.
	var toStop []*coreWorker
	for id, w := range p.workers {
		h, keep := desired[id]
		if !keep || !h.IsEnabled() || hostChanged(w.host, h) {
			toStop = append(toStop, w)
			delete(p.workers, id)
		}
	}

	// Start new enabled workers.
	var toStart []*coreWorker
	for _, id := range nextOrder {
		h := desired[id]
		if !h.IsEnabled() {
			continue
		}
		if _, exists := p.workers[id]; !exists {
			ctx, cancel := context.WithCancel(context.Background())
			w := &coreWorker{
				pool:       p,
				host:       h,
				cancel:     cancel,
				done:       make(chan struct{}),
				wakeCh:     make(chan struct{}, 1),
				resyncCh:   make(chan struct{}, 1),
				state:      stateDialing,
				alts:       make(map[string]*hc.Client),
				altDialing: make(map[string]bool),
				moveCh:     make(chan string, 1),
				terminals:  make(map[string]hc.Terminal),
				notified:   make(map[string]string),
			}
			p.workers[id] = w
			toStart = append(toStart, w)
			go w.run(ctx)
		}
	}
	p.order = nextOrder
	startProbe := !p.probing && !p.probeLoopOff && len(p.workers) > 0
	if startProbe {
		p.probing = true
	}
	p.mu.Unlock()
	if startProbe {
		go p.probeLoop()
	}

	for _, w := range toStop {
		w.stop()
	}
	if len(toStop) > 0 || len(toStart) > 0 {
		p.emitChange()
	}
}

func hostChanged(a, b hc.Host) bool {
	return a.Target != b.Target || a.AltTargets != b.AltTargets || a.User != b.User || a.Password != b.Password || a.Key != b.Key || a.PinnedFP != b.PinnedFP || a.Label != b.Label || a.UseLocalKey != b.UseLocalKey || a.CredRev != b.CredRev
}

// WakeAll resets backoff, wakes offline workers, starts over dials past their patience, and resyncs
// online ones. A link left half-open by sleep or a Wi-Fi↔5G handoff owes the resync an answer, and
// its client's watchdog closes it; a slow link that answers stays up.
func (p *CorePool) WakeAll() {
	p.mu.Lock()
	workers := make([]*coreWorker, 0, len(p.workers))
	for _, w := range p.workers {
		workers = append(workers, w)
	}
	p.mu.Unlock()
	for _, w := range workers {
		w.resetBackoff.Store(true)
		w.wake(p.dialPatience)
		w.mu.Lock()
		c := w.client
		w.mu.Unlock()
		if c != nil {
			w.triggerResync()
		}
	}
}

// ReconnectInstance forces a fresh dial for one instance.
func (p *CorePool) ReconnectInstance(instanceID string) {
	p.mu.Lock()
	w := p.workers[instanceID]
	p.mu.Unlock()
	if w == nil {
		return
	}
	w.mu.Lock()
	c := w.client
	w.mu.Unlock()
	if c != nil {
		_ = c.CloseFor("manual")
	}
	w.wake(0)
}

// RefreshInstance reconciles a stale address without dropping open streams.
func (p *CorePool) RefreshInstance(id string) {
	p.mu.Lock()
	w := p.workers[id]
	p.mu.Unlock()
	if w != nil {
		w.triggerResync()
	}
}

// ClientFor returns the active *Client for instanceID, if online.
func (p *CorePool) ClientFor(instanceID string) *hc.Client {
	p.mu.Lock()
	w := p.workers[instanceID]
	p.mu.Unlock()
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.client
}

// Snapshots returns all configured instances' live snapshots in order.
func (p *CorePool) Snapshots() []InstanceSnapshot {
	p.mu.Lock()
	workers := make([]*coreWorker, 0, len(p.order))
	for _, id := range p.order {
		if w, ok := p.workers[id]; ok {
			workers = append(workers, w)
		}
	}
	p.mu.Unlock()

	p.mu.Lock()
	paused := p.pausedCores
	p.mu.Unlock()
	out := make([]InstanceSnapshot, 0, len(workers))
	for _, w := range workers {
		out = append(out, withoutPaused(w.snapshot(), paused))
	}
	p.markCarriers(out)
	return out
}

// Terminals returns the deduplicated, priority-sorted terminal list across all instances.
func (p *CorePool) Terminals() []AggregatedTerminal {
	return AggregateTerminals(p.Snapshots())
}

// Close shuts down every worker cleanly.
func (p *CorePool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	if p.probing {
		close(p.stopProbe)
	}
	workers := make([]*coreWorker, 0, len(p.workers))
	for _, w := range p.workers {
		workers = append(workers, w)
	}
	p.workers = make(map[string]*coreWorker)
	p.mu.Unlock()

	for _, w := range workers {
		w.stop()
	}
	// Let workers close their connections so cores see the client leave, without hanging on a stuck dial.
	deadline := time.After(500 * time.Millisecond)
	for _, w := range workers {
		if w.done == nil {
			continue
		}
		select {
		case <-w.done:
		case <-deadline:
			return
		}
	}
}

func (p *CorePool) emitChange() {
	if p.onChange != nil {
		p.onChange()
	}
}

func (w *coreWorker) stop() {
	w.cancel()
	w.mu.Lock()
	c := w.client
	w.client = nil
	w.mu.Unlock()
	if c != nil {
		_ = c.CloseFor("stop")
	}
}

func (w *coreWorker) snapshot() InstanceSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	name := w.host.Label
	if name == "" {
		name = w.coreName
	}
	if name == "" {
		name = w.host.EffectiveID()
	}
	terms := make([]hc.Terminal, 0, len(w.termOrder))
	for _, addr := range w.termOrder {
		if t, ok := w.terminals[addr]; ok {
			terms = append(terms, t)
		}
	}
	machines := append([]hc.MachineView(nil), w.machines...)
	templates := append([]hc.Template(nil), w.templates...)
	var onlineSince time.Time
	if w.state == stateOnline {
		onlineSince = w.onlineAt
	}
	state, problem := w.state, w.problem
	if state == stateFailed && w.onlineAt.IsZero() && w.quietFails <= startupQuietRetries {
		// Not reached yet on a network that is still coming up: still connecting, as far as anyone can tell.
		state, problem = stateDialing, ""
	}
	return InstanceSnapshot{
		InstanceID:   w.host.EffectiveID(),
		InstanceName: name,
		Address:      w.activeAddr,
		Target:       w.host.Target,
		User:         w.host.User,
		CoreID:       w.coreID,
		CoreVersion:  w.coreVersion,
		State:        state,
		Online:       w.state == stateOnline,
		OnlineSince:  onlineSince,
		Problem:      problem,
		AskKey:       w.askKey,
		LatencyMS:    w.latencyMS,
		Machines:     machines,
		Templates:    templates,
		Terminals:    terms,
	}
}

func (w *coreWorker) run(ctx context.Context) {
	defer close(w.done)
	backoffs := []time.Duration{1 * time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}
	attempt := 0

	for {
		if ctx.Err() != nil {
			return
		}
		w.setState(stateDialing, "")
		start := time.Now()
		dctx, cancelDial := context.WithCancel(ctx)
		w.mu.Lock()
		w.cancelDial, w.dialStart = cancelDial, start
		w.mu.Unlock()
		rw, addr, err := w.dialRace(dctx)
		w.mu.Lock()
		w.cancelDial = nil
		w.mu.Unlock()
		woken := dctx.Err() != nil && ctx.Err() == nil
		cancelDial()
		if err != nil && woken {
			continue // a wake gave up on this dial: dial again now
		}
		if err != nil {
			w.dialFailed(err)
			wait := backoffs[min(attempt, len(backoffs)-1)]
			var ask *hc.HostKeyUnknownError
			if errors.As(err, &ask) {
				// Nothing changes until the person confirms the key, which wakes the worker.
				wait = hostKeyAskWait
			}
			if !w.sleepOrWake(ctx, wait) {
				return
			}
			attempt++
			continue
		}
		w.mu.Lock()
		w.askKey = HostKeyAsk{}
		w.mu.Unlock()

		c := hc.NewClientDeadAfter(rw, w.pool.linkDeadAfter)
		var initMu sync.Mutex
		var pending []hc.Event
		ready := false
		c.OnEvent(func(ev hc.Event) {
			initMu.Lock()
			defer initMu.Unlock()
			if !ready {
				pending = append(pending, ev)
				return
			}
			if w.isActive(c) {
				w.applyEvent(ctx, c, ev)
			}
		})

		// machine.list goes out together with events.subscribe: they are independent, and on a
		// long link the first home list then costs one round trip after hello, not two. Machines
		// (short 3s budget) still arrive before the first emit so cross-core dedup has MachineView.ID.
		// To a core that answered framed before, both go out with hello itself.
		type subscribed struct {
			sub hc.SubscribeResult
			err error
		}
		machinesCh := make(chan []hc.MachineView, 1)
		subCh := make(chan subscribed, 1)
		startRest := func() {
			go func() {
				mctx, mcancel := context.WithTimeout(ctx, 3*time.Second)
				defer mcancel()
				ms, _ := c.Machines(mctx)
				machinesCh <- ms
			}()
			go func() {
				sctx, scancel := context.WithTimeout(ctx, 15*time.Second)
				defer scancel()
				sub, err := c.Subscribe(sctx)
				subCh <- subscribed{sub, err}
			}()
		}
		pipelined := w.pipeline.Load()
		hctx, hcancel := context.WithTimeout(ctx, 20*time.Second)
		var hello hc.HelloResult
		if pipelined {
			var wait func(context.Context) (hc.HelloResult, error)
			if wait, err = c.HelloFramedPipelined(); err == nil {
				startRest()
				hello, err = wait(hctx)
			}
			if err == nil && !hello.Framed {
				err = errors.New("hc answered hello without frames")
			}
		} else if hello, err = c.HelloFramed(hctx); err == nil {
			startRest()
		}
		hcancel()
		if err != nil {
			_ = c.Close()
			w.pipeline.Store(false)
			w.dialFailed(err)
			if !w.sleepOrWake(ctx, backoffs[min(attempt, len(backoffs)-1)]) {
				return
			}
			attempt++
			continue
		}

		latency := time.Since(start).Milliseconds()
		subbed := <-subCh
		sub, subErr := subbed.sub, subbed.err
		initMachines := <-machinesCh
		if subErr != nil {
			_ = c.Close()
			w.pipeline.Store(false)
			w.dialFailed(subErr)
			if !w.sleepOrWake(ctx, backoffs[min(attempt, len(backoffs)-1)]) {
				return
			}
			attempt++
			continue
		}
		w.pipeline.Store(hello.Framed)

		// Connected & subscribed!
		attempt = 0
		w.mu.Lock()
		w.client = c
		w.activeAddr = addr
		w.coreID = hello.Core.ID
		w.coreName = hello.Core.Name
		w.coreVersion = hello.Version
		w.latencyMS = latency
		w.state = stateOnline
		w.onlineAt = time.Now()
		w.problem = ""
		if initMachines != nil {
			w.machines = initMachines
		}
		w.replaceTerminalsLocked(sub.Terminals)
		w.mu.Unlock()
		initMu.Lock()
		for _, ev := range pending {
			w.applyEvent(ctx, c, ev)
		}
		pending = nil
		ready = true
		initMu.Unlock()
		w.pool.emitChange()
		// Aggregate again once settled, when this direct route may take terminals over from a relay.
		settled := time.AfterFunc(directSettle+50*time.Millisecond, func() {
			if ctx.Err() == nil {
				w.pool.emitChange()
			}
		})

		// Fetch templates (and retry machines if initial call timed out) asynchronously.
		go w.loadMetadata(ctx, c)

		// Dedicated per-connection async resync loop so Client.readLoop NEVER blocks on RPCs.
		connCtx, connCancel := context.WithCancel(ctx)
		go func(cctx context.Context, client *hc.Client) {
			for {
				select {
				case <-cctx.Done():
					return
				case <-client.Closed():
					return
				case <-w.resyncCh:
					w.resync(cctx, client)
				}
			}
		}(connCtx, c)

		go w.keepAlts(ctx)

		// Wait until connection drops or context canceled; a move to a faster address hands the
		// machine to that address's connection without going offline.
	wait:
		select {
		case addr := <-w.moveCh:
			if next, sub, ok := w.promote(ctx, addr); ok {
				connCancel()
				connCtx, connCancel = context.WithCancel(ctx)
				go func(cctx context.Context, client *hc.Client) {
					for {
						select {
						case <-cctx.Done():
							return
						case <-client.Closed():
							return
						case <-w.resyncCh:
							w.resync(cctx, client)
						}
					}
				}(connCtx, next)
				_ = sub
				c = next
				w.pool.emitChange()
			}
			goto wait
		case <-ctx.Done():
			settled.Stop()
			connCancel()
			_ = c.CloseFor("stop")
			w.mu.Lock()
			if w.client == c {
				w.client = nil // stopped while connecting: leave no closed client behind
			}
			w.mu.Unlock()
			return
		case <-c.Closed():
			settled.Stop()
			connCancel()
			w.mu.Lock()
			if w.client == c {
				w.client = nil
			}
			w.state = stateFailed
			w.problem = tr().AppCoreLinkLost()
			w.mu.Unlock()
			w.pool.emitChange()
			if !w.sleepOrWake(ctx, backoffs[0]) {
				return
			}
		}
	}
}

func (w *coreWorker) loadMetadata(ctx context.Context, c *hc.Client) {
	mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	machines, _ := c.Machines(mctx)
	templates, _ := c.Templates(mctx)
	w.mu.Lock()
	if machines != nil {
		w.machines = machines
	}
	if templates != nil {
		w.templates = templates
	}
	w.mu.Unlock()
	w.pool.emitChange()
}

// startupQuietRetries is how many failed dials in a row, on a network that is not up yet, a machine
// that has not connected in this run goes on showing as connecting. A phone opening the app often has
// no route for its first second or two, and its first retries come after 1s, 2s and 5s: saying
// 「连接异常」 and "no sessions" in between only flashes and then goes away.
const startupQuietRetries = 3

// dialFailureIsQuiet reports whether err only says the machine could not be reached yet: not an
// answer from it (an RPC error), a changed host key, a refused login or a bad address, which are
// shown at once.
func dialFailureIsQuiet(err error) bool {
	var re *hc.RPCError
	var mismatch *hc.HostKeyMismatchError
	var ask *hc.HostKeyUnknownError
	var exit *hc.RemoteExitError
	if errors.As(err, &re) || errors.As(err, &mismatch) || errors.As(err, &ask) || errors.As(err, &exit) {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return false
	}
	msg := err.Error()
	for _, loud := range []string{"unable to authenticate", "missing port", "hc is not on", "hc connect", "connection refused"} {
		if strings.Contains(msg, loud) {
			return false
		}
	}
	return true
}

// hostKeyAskWait is how long a worker whose host key waits for the person's word sleeps between
// dials when nothing wakes it: the dial can only end the same way until they answer.
const hostKeyAskWait = 10 * time.Minute

// dialFailed records a failed dial.
func (w *coreWorker) dialFailed(err error) {
	var ask *hc.HostKeyUnknownError
	w.mu.Lock()
	if errors.As(err, &ask) {
		w.askKey = HostKeyAsk{Fingerprint: ask.Fingerprint, KeyType: ask.KeyType, Address: ask.Address}
	} else {
		w.askKey = HostKeyAsk{}
	}
	if w.onlineAt.IsZero() && dialFailureIsQuiet(err) {
		w.quietFails++
	} else {
		w.quietFails = startupQuietRetries + 1
	}
	w.mu.Unlock()
	w.setState(stateFailed, explain(err))
}

func (w *coreWorker) setState(st, problem string) {
	w.mu.Lock()
	w.state = st
	w.problem = problem
	w.mu.Unlock()
	w.pool.emitChange()
}

// wake wakes a worker waiting out its backoff, and starts its dial over if the dial has run for
// patience or longer.
func (w *coreWorker) wake(patience time.Duration) {
	w.mu.Lock()
	if w.cancelDial != nil && time.Since(w.dialStart) >= patience {
		w.cancelDial()
	}
	w.mu.Unlock()
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

func (w *coreWorker) sleepOrWake(ctx context.Context, d time.Duration) bool {
	if w.resetBackoff.Swap(false) {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-w.wakeCh:
		w.resetBackoff.Store(false)
		return true
	case <-t.C:
		return true
	}
}

func (w *coreWorker) replaceTerminalsLocked(list []hc.Terminal) {
	w.terminals = make(map[string]hc.Terminal, len(list))
	w.termOrder = make([]string, 0, len(list))
	for _, t := range list {
		w.terminals[t.Address] = t
		w.termOrder = append(w.termOrder, t.Address)
	}
}

func (w *coreWorker) triggerResync() {
	select {
	case w.resyncCh <- struct{}{}:
	default:
	}
}

func (w *coreWorker) applyEvent(ctx context.Context, c *hc.Client, ev hc.Event) {
	w.mu.Lock()
	if w.client != c {
		w.mu.Unlock()
		return
	}
	w.revision++
	switch ev.Type {
	case "created":
		var t hc.Terminal
		if json.Unmarshal(ev.Data, &t) == nil && t.Address != "" {
			if _, ok := w.terminals[t.Address]; !ok {
				w.termOrder = append(w.termOrder, t.Address)
			}
			w.terminals[t.Address] = t
		} else {
			w.mu.Unlock()
			w.triggerResync()
			return
		}
	case "removed":
		delete(w.terminals, ev.Terminal)
		filtered := w.termOrder[:0]
		for _, a := range w.termOrder {
			if a != ev.Terminal {
				filtered = append(filtered, a)
			}
		}
		w.termOrder = filtered
		delete(w.notified, ev.Terminal)
	case "status":
		if t, ok := w.terminals[ev.Terminal]; ok {
			var payload struct {
				Status *hc.Status `json:"status"`
				State  string     `json:"state"`
			}
			if json.Unmarshal(ev.Data, &payload) != nil {
				w.mu.Unlock()
				w.triggerResync()
				return
			}
			st := payload.Status
			if st == nil && payload.State != "" {
				st = new(hc.Status)
				_ = json.Unmarshal(ev.Data, st)
			}
			if st == nil || st.State == "" {
				w.mu.Unlock()
				w.triggerResync()
				return
			}
			t.Status = st
			w.terminals[ev.Terminal] = t
		} else {
			w.mu.Unlock()
			w.triggerResync()
			return
		}
	case "title":
		if t, ok := w.terminals[ev.Terminal]; ok {
			if title, ok := titleEventText(ev.Data); ok {
				t.Title = title
				w.terminals[ev.Terminal] = t
			} else {
				w.mu.Unlock()
				w.triggerResync()
				return
			}
		}
	case "finished", "lost", "restarted", "missed":
		w.mu.Unlock()
		w.triggerResync()
		return
	default:
		if ev.Terminal != "" {
			revision := w.revision
			w.mu.Unlock()
			go w.refreshOne(ctx, c, ev.Terminal, revision)
			return
		}
	}
	w.mu.Unlock()

	w.pool.emitChange()
}

func (w *coreWorker) refreshOne(ctx context.Context, c *hc.Client, addr string, revision uint64) {
	rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	t, err := c.Get(rctx, addr)
	if err != nil {
		return
	}
	w.mu.Lock()
	if w.client != c {
		w.mu.Unlock()
		return
	}
	if w.revision != revision {
		w.mu.Unlock()
		w.triggerResync()
		return
	}
	if _, ok := w.terminals[addr]; !ok {
		w.termOrder = append(w.termOrder, addr)
	}
	w.terminals[addr] = t
	w.revision++
	w.mu.Unlock()
	w.pool.emitChange()
}

func (w *coreWorker) resync(ctx context.Context, c *hc.Client) {
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	w.mu.Lock()
	revision := w.revision
	w.mu.Unlock()
	list, err := c.List(rctx, true)
	if err != nil {
		return
	}
	machines, _ := c.Machines(rctx)
	w.mu.Lock()
	if w.client != c {
		w.mu.Unlock()
		return
	}
	if revision != w.revision {
		w.mu.Unlock()
		w.triggerResync()
		return
	}
	w.revision++
	w.replaceTerminalsLocked(list.Terminals)
	if machines != nil {
		w.machines = machines
	}
	w.mu.Unlock()
	w.pool.emitChange()
}

// titleEventText reads a title event's data. hc 0.1.23 sends {"title": "…"}; older cores sent
// the bare string. A null title clears it.
func titleEventText(data json.RawMessage) (string, bool) {
	var title string
	if json.Unmarshal(data, &title) == nil {
		return title, true
	}
	var payload struct {
		Title *string `json:"title"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return "", false
	}
	if payload.Title == nil {
		var probe map[string]json.RawMessage
		if json.Unmarshal(data, &probe) != nil {
			return "", false
		}
		if _, has := probe["title"]; !has {
			return "", false
		}
		return "", true
	}
	return *payload.Title, true
}
