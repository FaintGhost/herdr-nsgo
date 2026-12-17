package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
)

const (
	snapIndexStorageKey = "herdr-nsgo.snap.index.v1"
	chatSnapKeyPrefix   = "herdr-nsgo.chatsnap.v1."
	vtSnapKeyPrefix     = "herdr-nsgo.vtsnap.v1."
	homeSnapStorageKey  = "herdr-nsgo.home.snap.v1"
	catalogKeyPrefix    = "herdr-nsgo.catalog.v1."
	homeDirsStorageKey  = "herdr-nsgo.homedirs.v1"

	maxSnapKeys          = 24
	maxSnapChatItems     = 40
	maxSnapItemTextBytes = 12 * 1024
	maxSnapVTBytes       = 32 * 1024
)

// AgentModelOption represents one selectable model discovered for an agent harness.
type AgentModelOption struct {
	ID            string   `json:"id"`
	Label         string   `json:"label"`
	Detail        string   `json:"detail,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DirectValue   string   `json:"direct_value,omitempty"` // argument passed to /model <arg>
	ContextWindow int      `json:"context_window,omitempty"`
}

// AgentCatalog caches discovered models and effort/thinking options for one (instance, harness) pair.
type AgentCatalog struct {
	Models        []AgentModelOption `json:"models,omitempty"`
	Efforts       []string           `json:"efforts,omitempty"`
	DefaultModel  string             `json:"default_model,omitempty"`
	DefaultEffort string             `json:"default_effort,omitempty"`
	UpdatedMS     int64              `json:"updated_ms,omitempty"`
}

// ChatSnapshot stores a compact, bounded local snapshot of a session's structured conversation
// so opening any previously visited session renders on Frame 0 (0ms) before SSH/RPC catches up.
type ChatSnapshot struct {
	Source       TranscriptSource `json:"source"`
	Format       TranscriptFormat `json:"format,omitempty"`
	ResolvedPath string           `json:"resolved_path,omitempty"`
	OnMachine    string           `json:"on_machine,omitempty"`
	LastLine     int              `json:"last_line,omitempty"`
	// FirstLine, TotalLines and RawLines restore the reader's window so a reopen reads only the
	// lines written since (RawLines are the newest transcript lines, FirstLine..LastLine).
	FirstLine    int            `json:"first_line,omitempty"`
	TotalLines   int            `json:"total_lines,omitempty"`
	RawLines     []string       `json:"raw_lines,omitempty"`
	Items        []ChatTurnItem `json:"items"`
	ContextUsage ContextUsage   `json:"context_usage,omitempty"`
	UpdatedMS    int64          `json:"updated_ms"`
}

// SnapshotStore persists bounded LRU per-session Chat and VT snapshots in NSGo local storage
// (with an in-memory mirror for fast synchronous Frame-0 reads and nil-scope unit tests).
type SnapshotStore struct {
	cx          *core.Scope
	mu          sync.Mutex
	order       []string // MRU at end
	chatMem     map[string]ChatSnapshot
	vtMem       map[string][]byte
	homeMem     []InstanceSnapshot
	catalogMem  map[string]AgentCatalog
	homeDirsMem map[string]string
}

// NewSnapshotStore initializes a SnapshotStore and loads the persisted LRU key index if cx != nil.
func NewSnapshotStore(cx *core.Scope) *SnapshotStore {
	s := &SnapshotStore{
		cx:          cx,
		chatMem:     make(map[string]ChatSnapshot),
		vtMem:       make(map[string][]byte),
		catalogMem:  make(map[string]AgentCatalog),
		homeDirsMem: make(map[string]string),
	}
	if cx != nil {
		if raw, ok := cx.Storage().GetItem(snapIndexStorageKey); ok && raw != "" {
			var keys []string
			if json.Unmarshal([]byte(raw), &keys) == nil {
				s.order = keys
			}
		}
		if raw, ok := cx.Storage().GetItem(homeDirsStorageKey); ok && raw != "" {
			var dirs map[string]string
			if json.Unmarshal([]byte(raw), &dirs) == nil {
				for k, v := range dirs {
					if k != "" && v != "" {
						s.homeDirsMem[k] = v
					}
				}
			}
		}
	}
	return s
}

func (s *SnapshotStore) touchLocked(k string) (evicted []string) {
	kept := s.order[:0]
	for _, existing := range s.order {
		if existing != k {
			kept = append(kept, existing)
		}
	}
	kept = append(kept, k)
	if len(kept) > maxSnapKeys {
		cut := len(kept) - maxSnapKeys
		evicted = append(evicted, kept[:cut]...)
		kept = append([]string(nil), kept[cut:]...)
	}
	s.order = kept
	return evicted
}

func (s *SnapshotStore) persistIndexAndEvict(rawIdx string, evicted []string) {
	if s.cx == nil {
		return
	}
	st := s.cx.Storage()
	for _, ek := range evicted {
		st.RemoveItem(chatSnapKeyPrefix + ek)
		st.RemoveItem(vtSnapKeyPrefix + ek)
	}
	if rawIdx != "" {
		st.SetItem(snapIndexStorageKey, rawIdx)
	}
}

func compactSnapshotItems(items []ChatTurnItem) []ChatTurnItem {
	if len(items) == 0 {
		return nil
	}
	if len(items) > maxSnapChatItems {
		items = items[len(items)-maxSnapChatItems:]
	}
	out := make([]ChatTurnItem, 0, len(items))
	for _, it := range items {
		if it.Optimistic {
			continue
		}
		cp := it
		cp.Text = utf8SafePrefix(cp.Text, maxSnapItemTextBytes)
		cp.Blocks = nil // Rebuilt on demand or rendered directly via TextView Markdown
		if len(cp.Tools) > 0 {
			tools := make([]ChatToolCall, len(cp.Tools))
			for i, tc := range cp.Tools {
				tc.InputSummary = utf8SafePrefix(tc.InputSummary, 2048)
				tc.Output = utf8SafePrefix(tc.Output, 4096)
				tc.DiffOld = utf8SafePrefix(tc.DiffOld, 4096)
				tc.DiffNew = utf8SafePrefix(tc.DiffNew, 4096)
				tc.DiffPatch = utf8SafePrefix(tc.DiffPatch, 6144)
				tools[i] = tc
			}
			cp.Tools = tools
		}
		out = append(out, cp)
	}
	return out
}

// SaveChat stores the latest structured turns for key in memory and persistent storage.
func (s *SnapshotStore) SaveChat(key TermKey, snap ChatSnapshot) {
	if s == nil || key == (TermKey{}) {
		return
	}
	compacted := compactSnapshotItems(snap.Items)
	if len(compacted) == 0 {
		return
	}
	snap.Items = compacted
	if snap.UpdatedMS <= 0 {
		snap.UpdatedMS = time.Now().UnixMilli()
	}
	ks := key.String()

	s.mu.Lock()
	s.chatMem[ks] = snap
	evicted := s.touchLocked(ks)
	for _, ek := range evicted {
		delete(s.chatMem, ek)
		delete(s.vtMem, ek)
	}
	idxBytes, _ := json.Marshal(s.order)
	s.mu.Unlock()

	if s.cx != nil {
		raw, err := json.Marshal(snap)
		if err == nil {
			writeFn := func() {
				s.persistIndexAndEvict(string(idxBytes), evicted)
				s.cx.Storage().SetItem(chatSnapKeyPrefix+ks, string(raw))
			}
			s.cx.Post(writeFn)
		}
	}
}

// LoadChat synchronously retrieves a session's cached ChatSnapshot for 0ms Frame-0 rendering.
func (s *SnapshotStore) LoadChat(key TermKey) (ChatSnapshot, bool) {
	if s == nil || key == (TermKey{}) {
		return ChatSnapshot{}, false
	}
	ks := key.String()

	s.mu.Lock()
	if hit, ok := s.chatMem[ks]; ok && len(hit.Items) > 0 && hit.Source != SourceVTFallback {
		s.mu.Unlock()
		return hit, true
	}
	s.mu.Unlock()

	if s.cx == nil {
		return ChatSnapshot{}, false
	}
	raw, ok := s.cx.Storage().GetItem(chatSnapKeyPrefix + ks)
	if !ok || raw == "" {
		return ChatSnapshot{}, false
	}
	var snap ChatSnapshot
	// Terminal-fallback snapshots held screen text split into bubbles; never show them again.
	if json.Unmarshal([]byte(raw), &snap) != nil || len(snap.Items) == 0 || snap.Source == SourceVTFallback {
		return ChatSnapshot{}, false
	}
	s.mu.Lock()
	s.chatMem[ks] = snap
	s.mu.Unlock()
	return snap, true
}

// SaveVT persists the tail raw VT screen bytes for key so cold-start Terminal View also opens in 0ms.
func (s *SnapshotStore) SaveVT(key TermKey, raw []byte) {
	if s == nil || key == (TermKey{}) || len(raw) == 0 {
		return
	}
	if len(raw) > maxSnapVTBytes {
		raw = raw[len(raw)-maxSnapVTBytes:]
	}
	cp := append([]byte(nil), raw...)
	ks := key.String()

	s.mu.Lock()
	s.vtMem[ks] = cp
	evicted := s.touchLocked(ks)
	for _, ek := range evicted {
		delete(s.chatMem, ek)
		delete(s.vtMem, ek)
	}
	idxBytes, _ := json.Marshal(s.order)
	s.mu.Unlock()

	if s.cx != nil {
		encoded := base64.StdEncoding.EncodeToString(cp)
		s.cx.Post(func() {
			s.persistIndexAndEvict(string(idxBytes), evicted)
			s.cx.Storage().SetItem(vtSnapKeyPrefix+ks, encoded)
		})
	}
}

// LoadVT synchronously loads persisted VT tail bytes when in-memory FrameCache misses on cold start.
func (s *SnapshotStore) LoadVT(key TermKey) ([]byte, bool) {
	if s == nil || key == (TermKey{}) {
		return nil, false
	}
	ks := key.String()

	s.mu.Lock()
	if hit, ok := s.vtMem[ks]; ok && len(hit) > 0 {
		out := append([]byte(nil), hit...)
		s.mu.Unlock()
		return out, true
	}
	s.mu.Unlock()

	if s.cx == nil {
		return nil, false
	}
	enc, ok := s.cx.Storage().GetItem(vtSnapKeyPrefix + ks)
	if !ok || enc == "" {
		return nil, false
	}
	dec, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || len(dec) == 0 {
		return nil, false
	}
	s.mu.Lock()
	s.vtMem[ks] = dec
	s.mu.Unlock()
	return append([]byte(nil), dec...), true
}

// SaveHome persists the last known instance/session list so cold-start renders immediately on Frame 0.
func (s *SnapshotStore) SaveHome(snaps []InstanceSnapshot) {
	if s == nil || len(snaps) == 0 {
		return
	}
	compact := make([]InstanceSnapshot, 0, len(snaps))
	for _, sn := range snaps {
		cp := sn
		cp.Online = false
		cp.State = stateDialing
		cp.Problem = ""
		cp.Carries = nil // a route choice holds only while its connections are up
		if len(cp.Terminals) > 40 {
			cp.Terminals = append([]hc.Terminal(nil), cp.Terminals[:40]...)
		} else {
			cp.Terminals = append([]hc.Terminal(nil), cp.Terminals...)
		}
		compact = append(compact, cp)
	}
	s.mu.Lock()
	s.homeMem = compact
	s.mu.Unlock()
	if s.cx != nil {
		if raw, err := json.Marshal(compact); err == nil {
			s.cx.Post(func() {
				s.cx.Storage().SetItem(homeSnapStorageKey, string(raw))
			})
		}
	}
}

// LoadHome retrieves the persisted home snapshot (all marked dialing until live RPC confirms state).
func (s *SnapshotStore) LoadHome() ([]InstanceSnapshot, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	if len(s.homeMem) > 0 {
		out := append([]InstanceSnapshot(nil), s.homeMem...)
		s.mu.Unlock()
		return out, true
	}
	s.mu.Unlock()
	if s.cx == nil {
		return nil, false
	}
	raw, ok := s.cx.Storage().GetItem(homeSnapStorageKey)
	if !ok || raw == "" {
		return nil, false
	}
	var out []InstanceSnapshot
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) == 0 {
		return nil, false
	}
	for i := range out {
		out[i].Online = false
		out[i].State = stateDialing
		out[i].Problem = ""
	}
	s.mu.Lock()
	s.homeMem = append([]InstanceSnapshot(nil), out...)
	s.mu.Unlock()
	return out, true
}

// SaveCatalog caches discovered model/effort options per (instanceID, kind) in memory and local storage.
func (s *SnapshotStore) SaveCatalog(instanceID, kind string, cat AgentCatalog) {
	if s == nil || kind == "" {
		return
	}
	key := instanceID + "::" + kind
	if cat.UpdatedMS <= 0 {
		cat.UpdatedMS = time.Now().UnixMilli()
	}
	s.mu.Lock()
	s.catalogMem[key] = cat
	s.mu.Unlock()
	if s.cx != nil {
		if raw, err := json.Marshal(cat); err == nil {
			s.cx.Post(func() {
				s.cx.Storage().SetItem(catalogKeyPrefix+key, string(raw))
			})
		}
	}
}

// LoadCatalog synchronously loads cached model/effort options for (instanceID, kind) in 0ms.
func (s *SnapshotStore) LoadCatalog(instanceID, kind string) (AgentCatalog, bool) {
	if s == nil || kind == "" {
		return AgentCatalog{}, false
	}
	key := instanceID + "::" + kind
	s.mu.Lock()
	if hit, ok := s.catalogMem[key]; ok {
		s.mu.Unlock()
		return hit, true
	}
	s.mu.Unlock()
	if s.cx == nil {
		return AgentCatalog{}, false
	}
	raw, ok := s.cx.Storage().GetItem(catalogKeyPrefix + key)
	if !ok || raw == "" {
		return AgentCatalog{}, false
	}
	var cat AgentCatalog
	if json.Unmarshal([]byte(raw), &cat) != nil {
		return AgentCatalog{}, false
	}
	s.mu.Lock()
	s.catalogMem[key] = cat
	s.mu.Unlock()
	return cat, true
}

// SaveHomeDir persists a remote $HOME directory mapping so cold starts skip `printf $HOME` RPCs.
func (s *SnapshotStore) SaveHomeDir(cacheKey, home string) {
	if s == nil || cacheKey == "" || home == "" {
		return
	}
	s.mu.Lock()
	if s.homeDirsMem[cacheKey] == home {
		s.mu.Unlock()
		return
	}
	s.homeDirsMem[cacheKey] = home
	cp := make(map[string]string, len(s.homeDirsMem))
	for k, v := range s.homeDirsMem {
		cp[k] = v
	}
	s.mu.Unlock()
	if s.cx != nil {
		if raw, err := json.Marshal(cp); err == nil {
			s.cx.Post(func() {
				s.cx.Storage().SetItem(homeDirsStorageKey, string(raw))
			})
		}
	}
}

// AllHomeDirs returns a copy of all cached remote $HOME directories.
func (s *SnapshotStore) AllHomeDirs() map[string]string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.homeDirsMem) == 0 {
		return nil
	}
	cp := make(map[string]string, len(s.homeDirsMem))
	for k, v := range s.homeDirsMem {
		cp[k] = v
	}
	return cp
}

// Clear forgets every cached conversation, terminal screen and the cached session list, in memory
// and in storage. Model catalogs and home directories hold no conversation and stay.
func (s *SnapshotStore) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	keys := s.order
	s.order = nil
	s.chatMem = make(map[string]ChatSnapshot)
	s.vtMem = make(map[string][]byte)
	s.homeMem = nil
	s.mu.Unlock()
	s.forget(keys, true)
}

// ForgetInstance forgets the cached conversations and terminal screens of instanceID's sessions,
// and its entry in the cached session list.
func (s *SnapshotStore) ForgetInstance(instanceID string) {
	if s == nil || instanceID == "" {
		return
	}
	prefix := instanceID + "::"
	s.mu.Lock()
	var gone []string
	kept := make([]string, 0, len(s.order))
	for _, k := range s.order {
		if strings.HasPrefix(k, prefix) {
			gone = append(gone, k)
			delete(s.chatMem, k)
			delete(s.vtMem, k)
		} else {
			kept = append(kept, k)
		}
	}
	s.order = kept
	home := make([]InstanceSnapshot, 0, len(s.homeMem))
	for _, sn := range s.homeMem {
		if sn.InstanceID != instanceID {
			home = append(home, sn)
		}
	}
	s.homeMem = home
	idx, _ := json.Marshal(kept)
	homeRaw, _ := json.Marshal(home)
	s.mu.Unlock()
	if s.cx == nil {
		return
	}
	s.cx.Post(func() {
		st := s.cx.Storage()
		for _, k := range gone {
			st.RemoveItem(chatSnapKeyPrefix + k)
			st.RemoveItem(vtSnapKeyPrefix + k)
		}
		st.SetItem(snapIndexStorageKey, string(idx))
		st.SetItem(homeSnapStorageKey, string(homeRaw))
	})
}

// forget removes keys' snapshots from storage, with the index and, when home is set, the cached
// session list.
func (s *SnapshotStore) forget(keys []string, home bool) {
	if s.cx == nil {
		return
	}
	s.cx.Post(func() {
		st := s.cx.Storage()
		for _, k := range keys {
			st.RemoveItem(chatSnapKeyPrefix + k)
			st.RemoveItem(vtSnapKeyPrefix + k)
		}
		st.RemoveItem(snapIndexStorageKey)
		if home {
			st.RemoveItem(homeSnapStorageKey)
		}
	})
}
