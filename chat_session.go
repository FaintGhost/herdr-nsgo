package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
)

const (
	chatTailWindowLines      = 250
	chatFastInitialTailLines = 80
	chatInitialTailLines     = 24
	// chatSnapshotRawLines bounds the transcript lines a snapshot keeps for resuming the tail.
	chatSnapshotRawLines = 120
	// chatSnapshotRawBytes bounds those lines' size: a snapshot is parsed for the first frame.
	chatSnapshotRawBytes = 256 * 1024
	// chatMinInitialItems is how many turns a first screen should show before the read widens.
	chatMinInitialItems = 10
	// chatMaxInitialLines bounds how far a first read widens looking for those turns.
	chatMaxInitialLines = 1000
)

// initialTailWindowLines is how many lines a first open reads: about a screenful of turns, so
// a cross-border link carries tens of KB instead of a 250-line window. Older turns load on scroll.
func initialTailWindowLines(format TranscriptFormat, on string) int {
	if format == FormatPi && on != "" {
		return 32
	}
	return chatInitialTailLines
}

// TranscriptSource describes where ChatSessionController's current items came from.
type TranscriptSource string

const (
	SourceLoading    TranscriptSource = "loading"
	SourceJSONL      TranscriptSource = "jsonl"
	SourceVTFallback TranscriptSource = "vt-fallback"
)

// Label returns a concise UI badge label for the active data source.
func (s TranscriptSource) Label() string {
	switch s {
	case SourceJSONL:
		return "JSONL"
	case SourceVTFallback:
		return tr().AgentSourceTerminalSnapshot()
	default:
		return tr().AgentSourceSyncing()
	}
}

// ResolvedTranscript points to a discovered remote harness JSONL log file.
type ResolvedTranscript struct {
	Path       string
	Format     TranscriptFormat
	On         string
	KnownLines int // populated when existence probe already returned total line count
	// Sure is false for a Codex rollout the resolver only guessed from times; such a guess is
	// checked again now and then, and does not keep other panes from that rollout.
	Sure bool
	// Tail is the transcript's last lines as of KnownLines, when the resolver read them on the way
	// (see claudeFastOpen). It is never cached with the path.
	Tail *hc.FileReadResult
}

// MissKind says why a pane's transcript could not be identified.
type MissKind string

const (
	// MissAmbiguous: several transcripts could belong to the pane, so none is shown.
	MissAmbiguous MissKind = "ambiguous"
	// MissNotStarted: no transcript has changed since the pane opened.
	MissNotStarted MissKind = "not-started"
)

// ResolveMiss records the last definite reason a pane has no transcript.
type ResolveMiss struct {
	Kind       MissKind
	Candidates int
	// Choices are the candidates the user can pick from, when the resolver can list them.
	Choices []SessionChoice
}

// TranscriptBackend abstracts read-only RPC operations needed by TranscriptResolver and ChatSessionController.
type TranscriptBackend interface {
	FindTerminal(key TermKey) (AggregatedTerminal, bool)
	FileRead(ctx context.Context, instanceID string, p hc.FileReadParams) (hc.FileReadResult, error)
	MachineExec(ctx context.Context, instanceID string, p hc.ExecParams) (hc.ExecResult, error)
	ReadTerminal(ctx context.Context, key TermKey, lines int) (hc.ReadResult, error)
}

// appTranscriptBackend adapts *App to TranscriptBackend over its pooled framed Client connections.
type appTranscriptBackend struct {
	app *App
}

func NewAppTranscriptBackend(app *App) TranscriptBackend {
	return &appTranscriptBackend{app: app}
}

func (b *appTranscriptBackend) FindTerminal(key TermKey) (AggregatedTerminal, bool) {
	if b.app == nil {
		return AggregatedTerminal{}, false
	}
	return b.app.FindTerminalSafe(key)
}

// ClaimedSessions lists the session ids labeled on every terminal except the one at except (and its other
// routes), so a Pi session whose label was taken over can tell its own file from a sub-session's.
func (b *appTranscriptBackend) ClaimedSessions(except TermKey) map[string]bool {
	if b.app == nil {
		return nil
	}
	_, agg := b.app.snapshotsSafe()
	self := ""
	for _, at := range agg {
		if at.Key == except {
			self = at.CanonicalID()
		}
	}
	claimed := map[string]bool{}
	for _, at := range agg {
		if at.Key == except || (self != "" && at.CanonicalID() == self) {
			continue
		}
		if sid := extractSessionIDFromTerm(at.Terminal); sid != "" {
			claimed[sid] = true
		}
	}
	return claimed
}

func (b *appTranscriptBackend) resolveClientAndOn(instanceID, requestedOn string) (*hc.Client, string) {
	if b.app == nil {
		return nil, requestedOn
	}
	snaps, agg := b.app.snapshotsSafe()
	if instanceID != "" {
		// A machine is reached over a route the list shows its terminals on, as ResolveTransport sends
		// them, so a transcript never takes a route its terminal does not: instanceID's own when the
		// list holds it there, else any listed route to the machine.
		if machine := machineCore(snaps, instanceID, requestedOn); machine != "" {
			for _, ownFirst := range []bool{true, false} {
				for _, it := range agg {
					if it.PeerCoreID != machine || ownFirst && it.Key.InstanceID != instanceID {
						continue
					}
					if c := b.app.pool.ClientFor(it.Key.InstanceID); c != nil {
						on, _ := hc.SplitMachineAddr(it.Key.Addr)
						return c, on
					}
				}
			}
		}

		if c := b.app.pool.ClientFor(instanceID); c != nil {
			return c, requestedOn
		}
		// Direct -> Relay failover: locate an online relay whose machine ID matches the offline direct core's CoreID.
		offlineCoreID := machineCore(snaps, instanceID, "")
		for _, it := range agg {
			if !it.Relayed || it.Key.InstanceID == "" {
				continue
			}
			relayOn, _ := hc.SplitMachineAddr(it.Key.Addr)
			matchesTarget := (offlineCoreID != "" && (it.PeerCoreID == offlineCoreID || it.CoreID == offlineCoreID)) || relayOn == instanceID
			if !matchesTarget {
				continue
			}
			if c := b.app.pool.ClientFor(it.Key.InstanceID); c != nil {
				if requestedOn == "" {
					return c, relayOn
				}
				return c, requestedOn
			}
		}
		// Even if the relay currently has zero terminals for that core, check live online snapshots' Machines list.
		if offlineCoreID != "" {
			for _, s := range snaps {
				if !s.Online {
					continue
				}
				for _, m := range s.Machines {
					if m.ID == offlineCoreID && m.Name != "" {
						if c := b.app.pool.ClientFor(s.InstanceID); c != nil {
							if requestedOn == "" {
								return c, m.Name
							}
							return c, requestedOn
						}
					}
				}
			}
		}
	}
	c, _, _ := b.app.ResolveTransport(TermKey{InstanceID: instanceID})
	return c, requestedOn
}

func (b *appTranscriptBackend) FileRead(ctx context.Context, instanceID string, p hc.FileReadParams) (hc.FileReadResult, error) {
	c, effOn := b.resolveClientAndOn(instanceID, p.On)
	if c == nil {
		return hc.FileReadResult{}, errors.New("instance offline")
	}
	p.On = effOn
	fr, err := c.FileRead(ctx, p)
	if isFileTooBigErr(err) {
		return readLinesByShell(ctx, c.MachineExec, p)
	}
	return fr, err
}

func (b *appTranscriptBackend) MachineExec(ctx context.Context, instanceID string, p hc.ExecParams) (hc.ExecResult, error) {
	c, effOn := b.resolveClientAndOn(instanceID, p.On)
	if c == nil {
		return hc.ExecResult{}, errors.New("instance offline")
	}
	p.On = effOn
	return c.MachineExec(ctx, p)
}

func (b *appTranscriptBackend) ReadTerminal(ctx context.Context, key TermKey, lines int) (hc.ReadResult, error) {
	if b.app == nil {
		return hc.ReadResult{}, errors.New("app unavailable")
	}
	c, effAddr, _ := b.app.ResolveTransport(key)
	if c == nil {
		return hc.ReadResult{}, errors.New("instance offline")
	}
	return c.Read(ctx, effAddr, lines)
}

type cachedTranscriptEntry struct {
	resolved   ResolvedTranscript
	fgPID      uint32
	title      string
	resolvedAt time.Time
}

// TranscriptResolver locates remote Claude Code, OMP/Pi, Codex, and Antigravity JSONL logs
// and caches resolved paths per TermKey so periodic tailing never spawns shell processes.
type TranscriptResolver struct {
	mu     sync.Mutex
	byKey  map[TermKey]cachedTranscriptEntry
	missAt map[TermKey]time.Time
	// missState is the terminal's state when its last search came up empty: a new state (the
	// first turn ends, a question is asked) is worth a new search before the wait is over.
	missState map[TermKey]string
	// holding marks keys whose chat already shows lines from a snapshot: their next resolve
	// needs the path and the line count, not a first screen of lines.
	holding   map[TermKey]bool
	misses    map[TermKey]ResolveMiss
	homeDirs  map[string]string // instanceID+"::"+on -> remote $HOME
	snapshots *SnapshotStore
}

func NewTranscriptResolver() *TranscriptResolver {
	return &TranscriptResolver{
		byKey:     make(map[TermKey]cachedTranscriptEntry),
		missAt:    make(map[TermKey]time.Time),
		missState: make(map[TermKey]string),
		misses:    make(map[TermKey]ResolveMiss),
		homeDirs:  make(map[string]string),
	}
}

// SetSnapshotStore binds persistent storage so remote $HOME directories survive cold restarts.
func (r *TranscriptResolver) SetSnapshotStore(store *SnapshotStore) {
	if r == nil || store == nil {
		return
	}
	persisted := store.AllHomeDirs()
	r.mu.Lock()
	r.snapshots = store
	for k, v := range persisted {
		if r.homeDirs[k] == "" && v != "" {
			r.homeDirs[k] = v
		}
	}
	r.mu.Unlock()
}

// SetHome pre-seeds or updates the cached remote home directory for (instanceID, on).
func (r *TranscriptResolver) SetHome(instanceID, on, home string) {
	clean := strings.TrimRight(strings.TrimSpace(home), "/")
	if clean == "" {
		return
	}
	cacheKey := instanceID + "::" + on
	r.mu.Lock()
	r.homeDirs[cacheKey] = clean
	store := r.snapshots
	r.mu.Unlock()
	if store != nil {
		store.SaveHomeDir(cacheKey, clean)
	}
}

// Miss reports the definite reason the last resolution of key found nothing.
func (r *TranscriptResolver) Miss(key TermKey) (ResolveMiss, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.misses[key]
	return m, ok
}

// Invalidate clears any cached path for key (e.g. when a file is rotated or deleted).
func (r *TranscriptResolver) Invalidate(key TermKey) {
	r.mu.Lock()
	delete(r.byKey, key)
	delete(r.missAt, key)
	r.mu.Unlock()
}

// InvalidateHolding is Invalidate for a chat that already shows its lines from a snapshot, so the
// next resolve does not send a first screen it would throw away.
func (r *TranscriptResolver) InvalidateHolding(key TermKey) {
	r.mu.Lock()
	delete(r.byKey, key)
	delete(r.missAt, key)
	if r.holding == nil {
		r.holding = make(map[TermKey]bool)
	}
	r.holding[key] = true
	r.mu.Unlock()
}

// RebindKey migrates cached transcript path and remote $HOME metadata when the same terminal
// switches transparently between direct (macmini::t1) and relayed (kr::mac-mini/t1) routes.
func (r *TranscriptResolver) RebindKey(oldKey, newKey TermKey) {
	if r == nil || oldKey == newKey || oldKey == (TermKey{}) || newKey == (TermKey{}) {
		return
	}
	oldOn, _ := hc.SplitMachineAddr(oldKey.Addr)
	newOn, _ := hc.SplitMachineAddr(newKey.Addr)
	oldHomeKey := oldKey.InstanceID + "::" + oldOn
	newHomeKey := newKey.InstanceID + "::" + newOn

	var saveHome string
	var store *SnapshotStore
	r.mu.Lock()
	if hit, ok := r.byKey[oldKey]; ok {
		migrated := hit
		migrated.resolved.On = newOn
		r.byKey[newKey] = migrated
		delete(r.missAt, newKey)
	}
	if h := r.homeDirs[oldHomeKey]; h != "" && r.homeDirs[newHomeKey] == "" {
		r.homeDirs[newHomeKey] = h
		saveHome = h
		store = r.snapshots
	}
	r.mu.Unlock()
	if store != nil && saveHome != "" {
		store.SaveHomeDir(newHomeKey, saveHome)
	}
}

func (r *TranscriptResolver) resolveHome(ctx context.Context, backend TranscriptBackend, instanceID, on string) (string, error) {
	cacheKey := instanceID + "::" + on
	r.mu.Lock()
	if h := r.homeDirs[cacheKey]; h != "" {
		r.mu.Unlock()
		return h, nil
	}
	r.mu.Unlock()

	er, err := backend.MachineExec(ctx, instanceID, hc.ExecParams{
		Line:    `printf %s "$HOME"`,
		On:      on,
		Timeout: 4.0,
	})
	if err != nil {
		return "", transportErr(err)
	}
	h := strings.TrimRight(strings.TrimSpace(er.StdoutText()), "/")
	if h != "" {
		r.SetHome(instanceID, on, h)
	}
	return h, nil
}

var reNonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]+`)

func claudeProjectSlug(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	// Claude Code replaces every non-alphanumeric character with '-' (preserving leading '-').
	var b strings.Builder
	for _, ch := range cwd {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			b.WriteRune(ch)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func isLikelySessionID(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 6 || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	if strings.HasSuffix(s, ".jsonl") {
		return true
	}
	hasDigitOrSep := false
	for _, r := range s {
		if (r >= '0' && r <= '9') || r == '-' || r == '_' {
			hasDigitOrSep = true
			break
		}
	}
	return hasDigitOrSep
}

func extractSessionIDFromTerm(t hc.Terminal) string {
	if t.Labels != nil {
		// The label outlives the agent that set it ("pi:id:…" stays on a terminal now running Claude), so
		// it counts only when it names the agent running now.
		if alma := strings.TrimSpace(t.Labels["alma.session"]); alma != "" {
			parts := strings.Split(alma, ":")
			labelKind := DetectHarnessKind(hc.Terminal{Argv: parts[:1]})
			if last := strings.TrimSpace(parts[len(parts)-1]); isLikelySessionID(last) && (labelKind == "" || labelKind == DetectHarnessKind(t)) {
				return last
			}
		}
	}
	var argSlices [][]string
	if t.Foreground != nil && len(t.Foreground.Argv) > 0 {
		argSlices = append(argSlices, t.Foreground.Argv)
	}
	if len(t.Argv) > 0 {
		argSlices = append(argSlices, t.Argv)
	}
	for _, args := range argSlices {
		for i := 0; i < len(args); i++ {
			tok := strings.TrimSpace(args[i])
			if tok == "-r" || tok == "--resume" || tok == "--session" || (tok == "resume" && i == 1) {
				if i+1 < len(args) {
					cand := strings.Trim(strings.TrimSpace(args[i+1]), `"'`)
					if isLikelySessionID(cand) {
						return cand
					}
				}
			}
			// Only split shell command strings after `-c` (e.g. `sh -c "omp -r 01a16527..."`), never free-text prompts!
			if i > 0 && args[i-1] == "-c" {
				fields := strings.Fields(tok)
				for j := 0; j < len(fields)-1; j++ {
					if fields[j] == "-r" || fields[j] == "--resume" || fields[j] == "--session" {
						cand := strings.Trim(fields[j+1], `"'`)
						if isLikelySessionID(cand) {
							return cand
						}
					}
				}
			}
		}
	}
	return ""
}

func terminalPIDs(t hc.Terminal) []uint32 {
	var pids []uint32
	if t.Foreground != nil && t.Foreground.PID > 0 {
		pids = append(pids, t.Foreground.PID)
	}
	if t.PID != nil && *t.PID > 0 {
		if len(pids) == 0 || pids[0] != *t.PID {
			pids = append(pids, *t.PID)
		}
	}
	return pids
}

func terminalPID(t hc.Terminal) uint32 {
	pids := terminalPIDs(t)
	if len(pids) > 0 {
		return pids[0]
	}
	return 0
}

// Resolve attempts to locate the native JSONL transcript for key/term. A zero Path with a nil error is a
// definite miss; an error means the machine could not be asked, and nothing is cached for it.
func (r *TranscriptResolver) Resolve(ctx context.Context, key TermKey, term hc.Terminal, backend TranscriptBackend) (ResolvedTranscript, error) {
	kind := DetectHarnessKind(term)
	if kind == "" || kind == "other-agent" {
		return ResolvedTranscript{}, nil
	}
	curPID := terminalPID(term)
	curTitle := stableTitle(term.Title)

	r.mu.Lock()
	if hit, ok := r.byKey[key]; ok {
		samePID := curPID == 0 || hit.fgPID == 0 || hit.fgPID == curPID
		sameTitle := curTitle == "" || hit.title == "" || hit.title == curTitle
		// A Codex rollout picked only by its times is looked at again: the title may name the
		// thread by now, or the picker may be the honest answer.
		guessed := hit.resolved.Format == FormatCodex && !hit.resolved.Sure && time.Since(hit.resolvedAt) > codexRecheckAfter
		if samePID && sameTitle && !guessed {
			r.mu.Unlock()
			return hit.resolved, nil
		}
	}
	state := resolveMissState(term)
	if lastMiss, ok := r.missAt[key]; ok && time.Since(lastMiss) < 4*time.Second && r.missState[key] == state {
		r.mu.Unlock()
		return ResolvedTranscript{}, nil
	}
	holding := r.holding[key]
	delete(r.holding, key)
	r.mu.Unlock()

	on, _ := hc.SplitMachineAddr(key.Addr)
	var resolved ResolvedTranscript
	var miss ResolveMiss
	var err error

	switch kind {
	case "claude":
		resolved, miss, err = r.resolveClaude(ctx, key.InstanceID, on, terminalPIDs(term), term, backend, holding)
	case "omp", "pi":
		resolved, miss, err = r.resolvePiOmp(ctx, key, on, kind, term, backend)
	case "codex":
		resolved, miss, err = r.resolveCodex(ctx, key, on, term, backend)
	case "antigravity":
		resolved, miss, err = r.resolveAntigravity(ctx, key.InstanceID, on, term, backend)
	}
	if err != nil {
		return ResolvedTranscript{}, err
	}

	r.mu.Lock()
	if resolved.Path != "" {
		cached := resolved
		cached.Tail = nil
		r.byKey[key] = cachedTranscriptEntry{resolved: cached, fgPID: curPID, title: curTitle, resolvedAt: time.Now()}
		delete(r.missAt, key)
		delete(r.missState, key)
		delete(r.misses, key)
	} else {
		r.missAt[key] = time.Now()
		r.missState[key] = state
		if miss.Kind != "" {
			r.misses[key] = miss
		} else {
			delete(r.misses, key)
		}
	}
	r.mu.Unlock()
	return resolved, nil
}

// ResolveLatestForStale drops the cached path and resolves again when an active session
// stops growing its file (e.g. after Claude `/clear` or `/resume`). Claude rewrites
// ~/.claude/sessions/<pid>.json with the new session id, so a fresh Resolve follows it;
// it never jumps to whichever transcript in the folder changed last.
func (r *TranscriptResolver) ResolveLatestForStale(ctx context.Context, key TermKey, term hc.Terminal, backend TranscriptBackend) (ResolvedTranscript, error) {
	kind := DetectHarnessKind(term)
	if kind == "" || kind == "other-agent" || backend == nil {
		return ResolvedTranscript{}, nil
	}
	r.Invalidate(key)
	return r.Resolve(ctx, key, term, backend)
}

// probeFileLines reports whether path exists and its line count.
func (r *TranscriptResolver) probeFileLines(ctx context.Context, backend TranscriptBackend, instanceID, on, path string) (int, bool, error) {
	if path == "" {
		return 0, false, nil
	}
	fr, err := backend.FileRead(ctx, instanceID, hc.FileReadParams{
		Path:   path,
		Offset: 1,
		Limit:  1,
		On:     on,
	})
	if err == nil {
		return fr.Lines, true, nil
	}
	if isEmptyFileOffsetErr(err) {
		return 0, true, nil
	}
	return 0, false, transportErr(err)
}

func (r *TranscriptResolver) resolveClaude(ctx context.Context, instanceID, on string, pids []uint32, term hc.Terminal, backend TranscriptBackend, holding bool) (ResolvedTranscript, ResolveMiss, error) {
	r.mu.Lock()
	home := r.homeDirs[instanceID+"::"+on]
	r.mu.Unlock()

	tryPIDFile := func(pidMetaPath, homePrefix string) (ResolvedTranscript, error) {
		fr, err := backend.FileRead(ctx, instanceID, hc.FileReadParams{
			Path:   pidMetaPath,
			Offset: 1,
			Limit:  20,
			On:     on,
		})
		if err != nil {
			return ResolvedTranscript{}, transportErr(err)
		}
		var meta struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
		}
		if json.Unmarshal([]byte(fr.Text), &meta) != nil || meta.SessionID == "" {
			return ResolvedTranscript{}, nil
		}
		cwd := nonEmpty(meta.Cwd, term.CurrentDir())
		slug := claudeProjectSlug(cwd)
		prefix := homePrefix
		if prefix == "" && strings.HasPrefix(pidMetaPath, "/") {
			if idx := strings.Index(pidMetaPath, "/.claude/"); idx > 0 {
				prefix = pidMetaPath[:idx]
			}
		}
		var jsonlPath string
		if prefix != "" {
			jsonlPath = fmt.Sprintf("%s/.claude/projects/%s/%s.jsonl", prefix, slug, meta.SessionID)
		} else {
			jsonlPath = fmt.Sprintf(".claude/projects/%s/%s.jsonl", slug, meta.SessionID)
		}
		lines, ok, err := r.probeFileLines(ctx, backend, instanceID, on, jsonlPath)
		if err != nil || !ok {
			return ResolvedTranscript{}, err
		}
		return ResolvedTranscript{Path: jsonlPath, Format: FormatClaude, On: on, KnownLines: lines}, nil
	}

	// 0. One round trip for the usual case: the far side reads the pid file, counts the
	// transcript's lines and sends its last ones. When it ran and found no pid file, the pid
	// files need no second look.
	pidsLooked := false
	if fast, ran := r.claudeFastOpen(ctx, backend, instanceID, on, pids, term, !holding); ran {
		if fast.home != "" && home == "" {
			r.SetHome(instanceID, on, fast.home)
			home = fast.home
		}
		if fast.path != "" {
			return ResolvedTranscript{Path: fast.path, Format: FormatClaude, On: on, KnownLines: fast.total, Tail: fast.tail}, ResolveMiss{}, nil
		}
		pidsLooked = true
	}

	// 1. Direct PID session metadata lookup (~/.claude/sessions/<pid>.json), falling back to $HOME if relative misses!
	for _, pid := range pids {
		if pidsLooked {
			break
		}
		if home != "" {
			if res, err := tryPIDFile(fmt.Sprintf("%s/.claude/sessions/%d.json", home, pid), home); err != nil || res.Path != "" {
				return res, ResolveMiss{}, err
			}
		}
		if on != "" {
			if res, err := tryPIDFile(fmt.Sprintf(".claude/sessions/%d.json", pid), ""); err != nil || res.Path != "" {
				return res, ResolveMiss{}, err
			}
		}
	}
	if len(pids) > 0 && home == "" && !pidsLooked {
		h, err := r.resolveHome(ctx, backend, instanceID, on)
		if err != nil {
			return ResolvedTranscript{}, ResolveMiss{}, err
		}
		if h != "" {
			home = h
			for _, pid := range pids {
				if res, err := tryPIDFile(fmt.Sprintf("%s/.claude/sessions/%d.json", home, pid), home); err != nil || res.Path != "" {
					return res, ResolveMiss{}, err
				}
			}
		}
	}

	// 2. Explicit session ID (--resume / alma.session) + known cwd (both live foreground cwd and launch cwd).
	sid := extractSessionIDFromTerm(term)
	slug := claudeProjectSlug(term.CurrentDir())
	launchSlug := claudeProjectSlug(term.Cwd)
	if home == "" {
		h, err := r.resolveHome(ctx, backend, instanceID, on)
		if err != nil {
			return ResolvedTranscript{}, ResolveMiss{}, err
		}
		home = h
	}
	if sid != "" && home != "" {
		for _, s := range []string{slug, launchSlug} {
			if s == "" {
				continue
			}
			direct := fmt.Sprintf("%s/.claude/projects/%s/%s.jsonl", home, s, sid)
			lines, ok, err := r.probeFileLines(ctx, backend, instanceID, on, direct)
			if err != nil {
				return ResolvedTranscript{}, ResolveMiss{}, err
			}
			if ok {
				return ResolvedTranscript{Path: direct, Format: FormatClaude, On: on, KnownLines: lines}, ResolveMiss{}, nil
			}
		}
	}

	// 3. No pid file matched. An explicit session id in the folder tree is certain. Otherwise
	// accept a transcript only when it is the single one in the pane's folder that changed
	// since the pane opened; several mean another pane may own the newest, so none is shown.
	er, err := backend.MachineExec(ctx, instanceID, hc.ExecParams{
		On:      on,
		Timeout: 5.0,
		Env: map[string]string{
			"HC_SID":         sid,
			"HC_SLUG":        slug,
			"HC_LAUNCH_SLUG": launchSlug,
			"HC_PID":         pidEnv(term),
		},
		Line: claudeFolderScript,
	})
	if err != nil {
		return ResolvedTranscript{}, ResolveMiss{}, transportErr(err)
	}
	certain, cands := parseTranscriptListing(er.StdoutText())
	if certain != "" {
		return ResolvedTranscript{Path: certain, Format: FormatClaude, On: on}, ResolveMiss{}, nil
	}
	path, miss := pickFreshTranscript(cands, term.CreatedMS, parseProcStart(er.StdoutText()), nil)
	if path == "" {
		return ResolvedTranscript{}, miss, nil
	}
	return ResolvedTranscript{Path: path, Format: FormatClaude, On: on}, ResolveMiss{}, nil
}

// pidEnv is the agent process id for resolver scripts, or "" when unknown.
func pidEnv(term hc.Terminal) string {
	if p := terminalPID(term); p > 0 {
		return strconv.FormatUint(uint64(p), 10)
	}
	return ""
}

// claudeFolderScript prints "S<TAB>path" for a transcript named by HC_SID, or else
// "M<TAB>mtime<TAB>path" for the newest transcripts in the pane's project folders.
// stat -c is GNU, stat -f is BSD/macOS.
const claudeFolderScript = `if [ -n "$HC_SID" ]; then f=$(ls -1t "$HOME/.claude/projects"/*/*"$HC_SID"*.jsonl 2>/dev/null | head -n 1); if [ -n "$f" ]; then printf 'S\t%s\n' "$f"; exit 0; fi; fi
` + procStartSnippet + `
for d in "$HC_SLUG" "$HC_LAUNCH_SLUG"; do [ -n "$d" ] || continue; ls -1t "$HOME/.claude/projects/$d"/*.jsonl 2>/dev/null | head -n 20 | while IFS= read -r f; do m=$(stat -c %Y "$f" 2>/dev/null || stat -f %m "$f" 2>/dev/null); printf 'M\t%s\t%s\n' "$m" "$f"; done; done`

// procStartSnippet prints "T<TAB>now<TAB>etime" for the agent process HC_PID, so a pane that ran
// the agent before counts only the transcripts written since the current run started.
const procStartSnippet = `if [ -n "$HC_PID" ]; then e=$(ps -o etime= -p "$HC_PID" 2>/dev/null | tr -d ' '); [ -n "$e" ] && printf 'T\t%s\t%s\n' "$(date +%s)" "$e"; fi`

// parseElapsed reads ps's etime, "[[dd-]hh:]mm:ss", as seconds.
func parseElapsed(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	var days int64
	if i := strings.Index(s, "-"); i >= 0 {
		d, err := strconv.ParseInt(s[:i], 10, 64)
		if err != nil {
			return 0, false
		}
		days, s = d, s[i+1:]
	}
	var total int64
	for _, part := range strings.Split(s, ":") {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		total = total*60 + n
	}
	return days*86400 + total, true
}

// parseProcStart reads procStartSnippet's line: when the agent process started, host clock.
func parseProcStart(out string) time.Time {
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(parts) != 3 || parts[0] != "T" {
			continue
		}
		now, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		el, ok := parseElapsed(parts[2])
		if err == nil && ok && now > el {
			return time.Unix(now-el, 0)
		}
	}
	return time.Time{}
}

// parseTranscriptListing reads a resolver script's output: "S<TAB>path" names a transcript
// that is certainly the pane's; "M<TAB>mtime<TAB>path" lists a candidate.
func parseTranscriptListing(out string) (certain string, cands []sessionFile) {
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimRight(line, "\r"), "\t")
		switch {
		case len(parts) == 2 && parts[0] == "S" && parts[1] != "":
			if certain == "" {
				certain = parts[1]
			}
		case len(parts) == 3 && parts[0] == "M" && parts[2] != "" && !seen[parts[2]]:
			seen[parts[2]] = true
			secs, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
			if err != nil {
				continue
			}
			cands = append(cands, sessionFile{path: parts[2], written: time.Unix(secs, 0)})
		}
	}
	return certain, cands
}

// pickFreshTranscript accepts a candidate only when it is the single one written since the
// pane was created (createdMS, host clock; mtimes are host clock too, so phone clock skew is
// irrelevant). skip drops candidates other panes own. Several fresh candidates mean another
// pane may own the newest, so none is chosen.
func pickFreshTranscript(cands []sessionFile, createdMS uint64, procStart time.Time, skip func(sessionFile) bool) (string, ResolveMiss) {
	if len(cands) == 0 {
		return "", ResolveMiss{Kind: MissNotStarted}
	}
	if createdMS == 0 && procStart.IsZero() {
		return "", ResolveMiss{Kind: MissAmbiguous, Candidates: len(cands)}
	}
	// The later of the pane opening and the agent process starting: a pane that ran the agent
	// before must not count the earlier run's transcript.
	ref := time.UnixMilli(int64(createdMS))
	if procStart.After(ref) {
		ref = procStart
	}
	const slack = 2 * time.Second // mtime has whole-second precision
	since := ref.Add(-slack)
	var fresh []string
	for _, c := range cands {
		if skip != nil && skip(c) {
			continue
		}
		if !c.written.Before(since) {
			fresh = append(fresh, c.path)
		}
	}
	switch len(fresh) {
	case 1:
		return fresh[0], ResolveMiss{}
	case 0:
		return "", ResolveMiss{Kind: MissNotStarted}
	default:
		return "", ResolveMiss{Kind: MissAmbiguous, Candidates: len(fresh)}
	}
}

func (r *TranscriptResolver) resolvePiOmp(ctx context.Context, key TermKey, on, kind string, term hc.Terminal, backend TranscriptBackend) (ResolvedTranscript, ResolveMiss, error) {
	instanceID := key.InstanceID
	format := FormatPiOmp
	if kind == "pi" {
		format = FormatPi
	}
	sid := extractSessionIDFromTerm(term)
	if strings.HasSuffix(sid, ".jsonl") {
		cand := sid
		if strings.HasPrefix(cand, "~/") {
			h, err := r.resolveHome(ctx, backend, instanceID, on)
			if err != nil {
				return ResolvedTranscript{}, ResolveMiss{}, err
			}
			if h != "" {
				cand = h + cand[1:]
			}
		} else if !path.IsAbs(cand) && term.CurrentDir() != "" {
			cand = path.Join(term.CurrentDir(), cand)
		}
		lines, ok, err := r.probeFileLines(ctx, backend, instanceID, on, cand)
		if err != nil || !ok {
			return ResolvedTranscript{}, ResolveMiss{}, err
		}
		return ResolvedTranscript{Path: cand, Format: format, On: on, KnownLines: lines}, ResolveMiss{}, nil
	}
	cwd := term.CurrentDir()
	slug := "-" + strings.Trim(reNonAlnum.ReplaceAllString(cwd, "-"), "-")
	agentDir := ".omp"
	if kind == "pi" {
		agentDir = ".pi"
		slug = "--" + strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimLeft(cwd, "/\\")) + "--"
	}
	if cwd == "" && sid == "" {
		return ResolvedTranscript{}, ResolveMiss{}, nil
	}
	er, err := backend.MachineExec(ctx, instanceID, hc.ExecParams{
		On:      on,
		Timeout: 5.0,
		Env:     map[string]string{"HC_SID": sid, "HC_SLUG": slug, "HC_AGENT": agentDir, "HC_PID": pidEnv(term)},
		Line:    piSessionFilesScript,
	})
	if err != nil {
		return ResolvedTranscript{}, ResolveMiss{}, transportErr(err)
	}
	labeled, folder := parsePiSessionFiles(er.StdoutText())
	var claimed map[string]bool
	if c, ok := backend.(sessionClaimer); ok {
		claimed = c.ClaimedSessions(key)
	}
	if found, miss := pickPiSessionFile(labeled, folder, term, claimed, parseProcStart(er.StdoutText())); found != "" {
		return ResolvedTranscript{Path: found, Format: format, On: on}, ResolveMiss{}, nil
	} else {
		return ResolvedTranscript{}, miss, nil
	}
}

// piSessionFilesScript prints "L<TAB>mtime<TAB>path" for the session file named by $HC_SID, then
// "D<TAB>mtime<TAB>path" for the newest files in the working directory's session folder, newest first.
const piSessionFilesScript = `root="$HOME/$HC_AGENT/agent/sessions"
mtime() { stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null; }
if [ -n "$HC_SID" ]; then
  f=$(ls -1t "$root"/*/*"_$HC_SID"*.jsonl 2>/dev/null | head -n 1)
  [ -n "$f" ] && printf 'L\t%s\t%s\n' "$(mtime "$f")" "$f"
fi
` + procStartSnippet + `
ls -1t "$root/$HC_SLUG"/*.jsonl 2>/dev/null | head -n 12 | while IFS= read -r f; do
  printf 'D\t%s\t%s\n' "$(mtime "$f")" "$f"
done`

// sessionFile is one Pi/OMP session file and when it was last written.
type sessionFile struct {
	path    string
	written time.Time
}

// id is the session id in the file name, "<timestamp>_<id>.jsonl".
func (f sessionFile) id() string {
	name := strings.TrimSuffix(path.Base(f.path), ".jsonl")
	if i := strings.LastIndex(name, "_"); i >= 0 {
		return name[i+1:]
	}
	return name
}

func parsePiSessionFiles(out string) (labeled *sessionFile, folder []sessionFile) {
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimRight(line, "\r"), "\t", 3)
		if len(parts) != 3 || parts[2] == "" {
			continue
		}
		secs, _ := strconv.ParseInt(parts[1], 10, 64)
		f := sessionFile{path: parts[2], written: time.Unix(secs, 0)}
		switch parts[0] {
		case "L":
			labeled = &f
		case "D":
			folder = append(folder, f)
		}
	}
	return labeled, folder
}

// sessionClaimer is a backend that knows which session ids other terminals are labeled with.
type sessionClaimer interface {
	ClaimedSessions(except TermKey) map[string]bool
}

// piLabelSlack is how long before a terminal's last state change its session file may have last been written.
const piLabelSlack = 2 * time.Minute

// pickPiSessionFile chooses the session file for term. The alma.session label names it, but a sub-session
// started in the same folder can leave its id on the parent's label. A labeled file that stopped being
// written before the terminal last changed state is then not this terminal's: the newest file in the folder
// written since, and labeled on no other terminal, is. Without a label, only the single file in the
// folder written since the pane opened, and labeled on no other terminal, is accepted.
func pickPiSessionFile(labeled *sessionFile, folder []sessionFile, term hc.Terminal, claimed map[string]bool, procStart time.Time) (string, ResolveMiss) {
	if labeled == nil {
		if extractSessionIDFromTerm(term) != "" {
			return "", ResolveMiss{} // a named session that is not there
		}
		return pickFreshTranscript(folder, term.CreatedMS, procStart, func(f sessionFile) bool { return claimed[f.id()] })
	}
	if term.StatusMS == nil || labeled.written.IsZero() {
		return labeled.path, ResolveMiss{}
	}
	lastChange := time.UnixMilli(int64(*term.StatusMS))
	if !labeled.written.Before(lastChange.Add(-piLabelSlack)) {
		return labeled.path, ResolveMiss{}
	}
	for _, f := range folder {
		if f.path == labeled.path || claimed[f.id()] {
			continue
		}
		if f.written.After(labeled.written) && !f.written.Before(lastChange.Add(-piLabelSlack)) {
			return f.path, ResolveMiss{}
		}
	}
	return labeled.path, ResolveMiss{}
}

func (r *TranscriptResolver) resolveCodex(ctx context.Context, key TermKey, on string, term hc.Terminal, backend TranscriptBackend) (ResolvedTranscript, ResolveMiss, error) {
	sid := extractSessionIDFromTerm(term)
	cwd := term.CurrentDir()
	er, err := backend.MachineExec(ctx, key.InstanceID, hc.ExecParams{
		On:      on,
		Timeout: 5.0,
		Env: map[string]string{
			"HC_SID": sid,
			"HC_CWD": cwd,
			"HC_PID": pidEnv(term),
		},
		Line: codexSessionScript,
	})
	if err != nil {
		return ResolvedTranscript{}, ResolveMiss{}, transportErr(err)
	}
	out := er.StdoutText()
	certain, rolls := parseCodexListing(out)
	if certain != "" {
		return ResolvedTranscript{Path: certain, Format: FormatCodex, On: on, Sure: true}, ResolveMiss{}, nil
	}
	screen := func() string {
		rr, err := backend.ReadTerminal(ctx, key, 120)
		if err != nil {
			return ""
		}
		return rr.Text
	}
	path, sure, miss := pickCodexRollout(rolls, term.CreatedMS, parseProcStart(out), r.claimedPaths(key, on, backend), term.Title, screen)
	if path != "" {
		return ResolvedTranscript{Path: path, Format: FormatCodex, On: on, Sure: sure}, ResolveMiss{}, nil
	}
	return ResolvedTranscript{}, miss, nil
}

// codexRecheckAfter is how long a guessed Codex rollout stays cached before it is checked again.
const codexRecheckAfter = 20 * time.Second

// codexSessionScript prints "S<TAB>path" for the rollout named by HC_SID. Otherwise, for each recent
// rollout whose session_meta line has the pane's cwd, it prints "M<TAB>mtime<TAB>path", "X<TAB>path"
// when a sub-agent wrote it, "F<TAB>path<TAB>text" with the start of the first thing the user typed,
// and "N<TAB>path<TAB>json" with the thread's line in session_index.jsonl (its name).
const codexSessionScript = `if [ -n "$HC_SID" ]; then f=$(ls -1t "$HOME/.codex/sessions"/*/*/*/*"$HC_SID"*.jsonl 2>/dev/null | head -n 1); if [ -n "$f" ]; then printf 'S\t%s\n' "$f"; exit 0; fi; fi
` + procStartSnippet + `
ls -1t "$HOME/.codex/sessions"/*/*/*/*.jsonl 2>/dev/null | head -n 15 | while IFS= read -r f; do h=$(head -n 1 "$f"); case "$h" in *"\"cwd\":\"$HC_CWD\""*) ;; *) continue;; esac; m=$(stat -c %Y "$f" 2>/dev/null || stat -f %m "$f" 2>/dev/null); printf 'M\t%s\t%s\n' "$m" "$f"; case "$h" in *'"source":{"subagent"'*|*'"thread_source":"subagent"'*) printf 'X\t%s\n' "$f"; continue;; esac; t=$(head -n 80 "$f" | grep -o -e '"role":"user","content":\[{"type":"input_text","text":"[^"<][^"]\{0,160\}' -e '"type":"user_message","message":"[^"<][^"]\{0,160\}' | grep -v -e '"text":"# AGENTS' -e '"message":"# AGENTS' | head -n 1 | sed -e 's/.*"text":"//' -e 's/.*"message":"//'); [ -n "$t" ] && printf 'F\t%s\t%s\n' "$f" "$t"; id=$(printf '%s' "$f" | sed -n 's/.*\([0-9a-f]\{8\}-[0-9a-f]\{4\}-[0-9a-f]\{4\}-[0-9a-f]\{4\}-[0-9a-f]\{12\}\)\.jsonl$/\1/p'); if [ -n "$id" ] && [ -f "$HOME/.codex/session_index.jsonl" ]; then n=$(grep -F "\"$id\"" "$HOME/.codex/session_index.jsonl" | tail -n 1); [ -n "$n" ] && printf 'N\t%s\t%s\n' "$f" "$n"; fi; done`

func (r *TranscriptResolver) resolveAntigravity(ctx context.Context, instanceID, on string, term hc.Terminal, backend TranscriptBackend) (ResolvedTranscript, ResolveMiss, error) {
	sid := extractSessionIDFromTerm(term)
	cwd := term.CurrentDir()
	launchCwd := strings.TrimSpace(term.Cwd)
	pidStr := ""
	if p := terminalPID(term); p > 0 {
		pidStr = fmt.Sprintf("%d", p)
	}
	er, err := backend.MachineExec(ctx, instanceID, hc.ExecParams{
		On:      on,
		Timeout: 6.0,
		Env: map[string]string{
			"HC_SID":        sid,
			"HC_CWD":        cwd,
			"HC_LAUNCH_CWD": launchCwd,
			"HC_PID":        pidStr,
		},
		Line: antigravitySessionScript,
	})
	if err != nil {
		return ResolvedTranscript{}, ResolveMiss{}, transportErr(err)
	}
	certain, cands := parseTranscriptListing(er.StdoutText())
	if certain != "" {
		return ResolvedTranscript{Path: certain, Format: FormatAntigravity, On: on}, ResolveMiss{}, nil
	}
	if path, miss := pickFreshTranscript(cands, term.CreatedMS, parseProcStart(er.StdoutText()), nil); path != "" {
		return ResolvedTranscript{Path: path, Format: FormatAntigravity, On: on}, ResolveMiss{}, nil
	} else {
		return ResolvedTranscript{}, miss, nil
	}
}

// antigravitySessionScript prints "S<TAB>path" when the session id names a conversation or the
// agent process has a conversation open (lsof), else "M<TAB>mtime<TAB>path" for user conversations
// that mention the pane's folder.
const antigravitySessionScript = `brain="$HOME/.gemini/antigravity-cli/brain"
mtime() { stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null; }
if [ -n "$HC_SID" ] && [ -f "$brain/$HC_SID/.system_generated/logs/transcript.jsonl" ]; then printf 'S\t%s\n' "$brain/$HC_SID/.system_generated/logs/transcript.jsonl"; exit 0; fi
if [ -n "$HC_PID" ] && command -v lsof >/dev/null 2>&1; then
  cands=""; for cid in $(lsof -Fn -p "$HC_PID" 2>/dev/null | sed -En 's#^n.*/(presence|conversations|brain)/([0-9a-fA-F-]{8,}).*#\2#p' | sort -u); do
    tf="$brain/$cid/.system_generated/logs/transcript.jsonl"; [ -f "$tf" ] && cands="$cands $tf"
  done
  if [ -n "$cands" ]; then
    found=""; for f in $(ls -1t $cands 2>/dev/null); do head -n 1 "$f" | grep -Fq '"USER_EXPLICIT"' && { found="$f"; break; }; done
    [ -z "$found" ] && found=$(ls -1t $cands 2>/dev/null | head -n 1)
    printf 'S\t%s\n' "$found"; exit 0
  fi
fi
` + procStartSnippet + `
for f in $(ls -1t "$brain"/*/.system_generated/logs/transcript.jsonl 2>/dev/null | head -n 20); do
  head -n 1 "$f" | grep -Fq '"USER_EXPLICIT"' || continue
  if { [ -n "$HC_CWD" ] && grep -Fq "$HC_CWD" "$f"; } || { [ -n "$HC_LAUNCH_CWD" ] && grep -Fq "$HC_LAUNCH_CWD" "$f"; }; then printf 'M\t%s\t%s\n' "$(mtime "$f")" "$f"; fi
done`

func firstOutputLine(s string) string {
	for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// ChatSessionController (Root-Scope Reactive Session Transcript State)

type transcriptBoundary struct {
	afterLine  int
	transcript string
}

type optimisticMsg struct {
	transcriptBoundary
	id          string
	text        string
	mode        string
	typedAt     time.Time // when it was sent from this phone; the bubble's time until the transcript's echo replaces it
	submittedAt time.Time // the transport returned, not an acknowledgement from the agent
	// heldAt is the last time a queued message was seen waiting behind the agent's running turn.
	// The agent writes a queued message to its transcript only when it takes it up, so the wait for
	// that echo starts when the turn is over, not when the message was typed.
	heldAt          time.Time
	unconfirmed     bool
	promoting       bool
	promotionFailed bool
	imageCount      int
}

// matches reports whether a transcript user message is this optimistic message's echo.
func (o optimisticMsg) matches(text string) bool {
	text = strings.TrimSpace(text)
	if o.imageCount == 0 {
		return text == o.text
	}
	return tidyImageEcho(text) == o.text
}

// ChatSessionController manages paginated JSONL loading, error-free incremental tailing,
// optimistic send echo deduplication, collapsible card expansion state, and VT fallback.
// All NSGo signals are bound strictly to the root app scope passed to NewChatSessionController.
type ChatSessionController struct {
	cx *core.Scope
	// pinned is a subagent's chat (NewSubagentChatController): it reads one file and never looks
	// for the pane's session.
	pinned bool
	// subagentFiles is what is known of each subagent transcript, by path; openSubagent opens one.
	subagentFiles map[string]subagentProbe
	openSubagent  func(id, title string)
	key           TermKey
	backend       TranscriptBackend
	resolver      *TranscriptResolver
	snapshots     *SnapshotStore
	vtFallback    func() string
	// activityScreen reads the attached terminal's screen for the activity line, tracking its changes.
	activityScreen func() string
	noTranscript   string // one-line reason while source is SourceVTFallback
	scrollHook     func(animated bool)

	syncMu     sync.Mutex
	loopCtx    context.Context
	cancel     context.CancelFunc
	refreshing atomic.Bool // a refresh runner is running
	manualSync atomic.Bool // a refresh press is waiting or being served; only the runner clears it
	optSeq     atomic.Uint64

	mu                 sync.Mutex
	closed             bool
	cachedSnapshot     bool
	source             TranscriptSource
	resolvedPath       string
	format             TranscriptFormat
	onMachine          string
	knownLines         int
	knownTail          *hc.FileReadResult // the last lines as of knownLines, read with the path
	verifyOnOpen       bool               // resumed from a snapshot: confirm the pane's session while tailing
	firstLine          int
	lastLine           int
	totalLines         int
	rawLines           []string
	parsedItems        []ChatTurnItem
	contextUsage       ContextUsage
	seedEffort         string
	seedModel          string
	ctxWindowLookup    func(model string) int
	commandsLoaded     time.Time
	commandsLoading    bool
	discoveredCommands []slashEntry
	piSkills           []slashEntry
	pendingReply       pendingChatReply
	optimistic         []optimisticMsg
	usedReceipts       map[int]bool    // absolute JSONL lines consumed while other messages are pending
	entered            map[string]bool // optimistic message IDs whose arrival already played
	// Entrances of transcript turns (chat_entrance.go): turns shown so far, those still to rise and
	// after how long, and whether the first turns have shown.
	entranceSeen      map[string]bool
	entrancePlan      map[string]turnEntrance
	entranceStarted   bool
	glideToEnd        bool // UI thread: an arrival mounted, so the next scroll to the end glides
	mergedItems       []ChatTurnItem
	expanded          map[string]bool
	loadingOlder      bool
	staleWorkingPolls int
	lastStaleRecheck  time.Time
	lastFallbackRetry time.Time

	// Root-scope reactive signals (non-nil when cx != nil).
	rev         *core.Signal[uint64]
	searchQuery *core.Signal[string]
	scrolledUp  *core.Signal[bool]
	// readerScrolling is set from the reader's drag until the scroll view comes to rest (UI thread only),
	// so a turn arriving mid-drag does not pull the view from under the finger.
	readerScrolling bool
	scrollRef       core.Ref
	viewed          *core.Signal[*viewedImage] // the picture open full screen (chat_image_view.go)
}

func NewChatSessionController(
	cx *core.Scope,
	key TermKey,
	backend TranscriptBackend,
	resolver *TranscriptResolver,
	vtFallback func() string,
) *ChatSessionController {
	if resolver == nil {
		resolver = NewTranscriptResolver()
	}
	lctx, lcancel := context.WithCancel(context.Background())
	c := &ChatSessionController{
		cx:         cx,
		key:        key,
		backend:    backend,
		resolver:   resolver,
		vtFallback: vtFallback,
		loopCtx:    lctx,
		cancel:     lcancel,
		source:     SourceLoading,
		expanded:   make(map[string]bool),
	}
	if cx != nil {
		c.rev = core.NewSignal[uint64](cx, 0)
		c.searchQuery = core.NewSignal[string](cx, "")
		c.scrolledUp = core.NewSignal[bool](cx, false)
	}
	return c
}

// SeedFromSnapshot attaches store for persistent snapshot saving and immediately seeds
// Frame-0 conversation items in 0ms when a previous snapshot exists for this TermKey.
func (c *ChatSessionController) SeedFromSnapshot(store *SnapshotStore, live *hc.Terminal) bool {
	if c == nil || store == nil {
		return false
	}
	c.mu.Lock()
	c.snapshots = store
	key := c.key
	c.mu.Unlock()

	snap, ok := store.LoadChat(key)
	if !ok || len(snap.Items) == 0 {
		return false
	}

	c.mu.Lock()
	if len(c.parsedItems) > 0 || c.lastLine > 0 {
		c.mu.Unlock()
		return false
	}
	// Let the next sync verify which session the pane runs (so `/resume` in the same pane never
	// stays pinned to an old file); it does so alongside reading the new lines.
	c.resolver.InvalidateHolding(c.key)
	src := snap.Source
	// A live turn or a newer status means this snapshot can open the reader
	// hundreds of lines behind. Leave the history placeholder up until the tail arrives.
	if live != nil && (live.StateWord() == "working" || live.StatusMS != nil && *live.StatusMS > uint64(max(0, snap.UpdatedMS))) {
		c.mu.Unlock()
		return false
	}
	if src == "" || src == SourceLoading {
		src = SourceJSONL
	}
	c.source = src
	c.cachedSnapshot = true
	resumable := src == SourceJSONL && snap.ResolvedPath != "" && len(snap.RawLines) > 0 &&
		snap.FirstLine > 0 && snap.LastLine == snap.FirstLine+len(snap.RawLines)-1
	if resumable {
		// Resume the reader's window: the next sync reads only lines after LastLine.
		c.resolvedPath = snap.ResolvedPath
		c.format = snap.Format
		c.onMachine = snap.OnMachine
		c.firstLine = snap.FirstLine
		c.lastLine = snap.LastLine
		c.totalLines = snap.TotalLines
		c.rawLines = append([]string(nil), snap.RawLines...)
		c.parsedItems = c.parseLinesLocked(snap.Format, c.rawLines, c.firstLine)
		c.verifyOnOpen = true
	} else {
		c.parsedItems = append([]ChatTurnItem(nil), snap.Items...)
	}
	if snap.ContextUsage.Valid() {
		c.contextUsage = snap.ContextUsage
	}
	c.rebuildMergedLocked()
	c.mu.Unlock()
	c.bumpRev(true)
	return true
}

// prefetchedTranscript holds a background-fetched JSONL tail ready for 0ms UI-thread hydration.
type prefetchedTranscript struct {
	Key          TermKey
	ResolvedPath string
	Format       TranscriptFormat
	OnMachine    string
	FirstLine    int
	LastLine     int
	TotalLines   int
	RawLines     []string
	ParsedItems  []ChatTurnItem
	ContextUsage ContextUsage
	PiSkills     []slashEntry
	SeedEffort   string
	SeedModel    string
	FetchedAt    time.Time
}

// PrefetchTranscript resolves and fetches the latest JSONL tail off the UI thread so tapping
// a child sub-session or returning to a parent opens in 0ms without touching UI signals.
func PrefetchTranscript(
	ctx context.Context,
	key TermKey,
	term hc.Terminal,
	backend TranscriptBackend,
	resolver *TranscriptResolver,
	snapshots *SnapshotStore,
) (prefetchedTranscript, bool) {
	if backend == nil || resolver == nil {
		return prefetchedTranscript{}, false
	}
	res, err := resolver.Resolve(ctx, key, term, backend)
	if err != nil || res.Path == "" {
		return prefetchedTranscript{}, false
	}
	total := res.KnownLines
	if total <= 0 {
		probe, err := backend.FileRead(ctx, key.InstanceID, hc.FileReadParams{
			Path:   res.Path,
			Offset: 1,
			Limit:  1,
			On:     res.On,
		})
		if err != nil || probe.Lines <= 0 {
			return prefetchedTranscript{}, false
		}
		total = probe.Lines
	}
	want := initialTailWindowLines(res.Format, res.On)
	start := total - want + 1
	if start < 1 {
		start = 1
	}
	var win hc.FileReadResult
	if t := tailFor(res.Tail, total, want); t != nil {
		win = *t
	} else {
		w, err := backend.FileRead(ctx, key.InstanceID, hc.FileReadParams{
			Path:   res.Path,
			Offset: start,
			Limit:  total - start + 1,
			On:     res.On,
		})
		if err != nil {
			return prefetchedTranscript{}, false
		}
		win = w
	}
	chunkLines := splitJSONLLines(win.Text)
	var seedEffort, seedModel string
	var skills []slashEntry
	if res.Format == FormatPi {
		skills = piSkillManifest(chunkLines)
	}
	if (res.Format == FormatPi || res.Format == FormatPiOmp) && win.First > 1 {
		if header, herr := backend.FileRead(ctx, key.InstanceID, hc.FileReadParams{
			Path:   res.Path,
			On:     res.On,
			Offset: 1,
			Limit:  min(24, win.First-1),
		}); herr == nil {
			hdrLines := splitJSONLLines(header.Text)
			seedEffort, seedModel = parsePiSessionHeaderState(hdrLines)
			if res.Format == FormatPi && skills == nil {
				skills = piSkillManifest(hdrLines)
			}
		}
	}
	var parsed []ChatTurnItem
	switch res.Format {
	case FormatPi:
		parsed = parsePiOmpJSONLWithSeed(chunkLines, win.First, "pi", seedEffort, seedModel)
	case FormatPiOmp:
		parsed = parsePiOmpJSONLWithSeed(chunkLines, win.First, "omp", seedEffort, seedModel)
	default:
		parsed = ParseTranscriptLinesAt(res.Format, chunkLines, win.First)
	}
	usage := ParseTranscriptUsage(res.Format, chunkLines)
	if snapshots != nil && len(parsed) > 0 {
		snapshots.SaveChat(key, ChatSnapshot{
			Source:       SourceJSONL,
			Format:       res.Format,
			ResolvedPath: res.Path,
			OnMachine:    res.On,
			LastLine:     win.Last,
			Items:        append([]ChatTurnItem(nil), parsed...),
			ContextUsage: usage,
			UpdatedMS:    time.Now().UnixMilli(),
		})
	}
	return prefetchedTranscript{
		Key:          key,
		ResolvedPath: res.Path,
		Format:       res.Format,
		OnMachine:    res.On,
		FirstLine:    win.First,
		LastLine:     win.Last,
		TotalLines:   win.Lines,
		RawLines:     chunkLines,
		ParsedItems:  parsed,
		ContextUsage: usage,
		PiSkills:     skills,
		SeedEffort:   seedEffort,
		SeedModel:    seedModel,
		FetchedAt:    time.Now(),
	}, true
}

// HydratePrefetch immediately populates a fresh controller from a live background prefetch in 0ms.
func (c *ChatSessionController) HydratePrefetch(p prefetchedTranscript) bool {
	if c == nil || p.ResolvedPath == "" || p.LastLine <= 0 {
		return false
	}
	c.mu.Lock()
	if c.closed || c.lastLine > 0 {
		c.mu.Unlock()
		return false
	}
	c.resolvedPath = p.ResolvedPath
	c.format = p.Format
	c.onMachine = p.OnMachine
	c.source = SourceJSONL
	c.cachedSnapshot = false
	c.firstLine = p.FirstLine
	c.lastLine = p.LastLine
	c.totalLines = p.TotalLines
	c.rawLines = append([]string(nil), p.RawLines...)
	c.parsedItems = append([]ChatTurnItem(nil), p.ParsedItems...)
	c.contextUsage = p.ContextUsage
	c.seedEffort = p.SeedEffort
	c.seedModel = p.SeedModel
	if len(p.PiSkills) > 0 {
		c.piSkills = p.PiSkills
	}
	c.rebuildMergedLocked()
	c.mu.Unlock()
	c.bumpRev(true)
	return true
}

// Key returns the currently bound TermKey (safe on any goroutine).
func (c *ChatSessionController) Key() TermKey {
	if c == nil {
		return TermKey{}
	}
	return c.currentKey()
}

func (c *ChatSessionController) currentKey() TermKey {
	c.mu.Lock()
	k := c.key
	c.mu.Unlock()
	return k
}

// RebindKey switches this controller in place to nextKey when the underlying session migrates
// between direct and relayed routes. All loaded messages, scroll state, and JSONL tail cursor
// remain intact with zero flicker, and the next tail immediately flows over the new route.
func (c *ChatSessionController) RebindKey(nextKey TermKey) {
	if c == nil || nextKey == (TermKey{}) {
		return
	}
	newOn, _ := hc.SplitMachineAddr(nextKey.Addr)
	c.mu.Lock()
	oldKey := c.key
	if oldKey == nextKey {
		c.mu.Unlock()
		return
	}
	c.key = nextKey
	if c.resolvedPath != "" {
		c.onMachine = newOn
	}
	resolver := c.resolver
	c.mu.Unlock()

	if resolver != nil {
		resolver.RebindKey(oldKey, nextKey)
	}
	c.RefreshAsync()
}

// SetVTFallback re-binds the VT fallback source when reusing a warm cached controller.
// SetActivityScreen gives the activity line the attached terminal's screen. fn reads the screen's
// change signal, so the line follows Claude Code's working line as it ticks.
func (c *ChatSessionController) SetActivityScreen(fn func() string) {
	c.mu.Lock()
	c.activityScreen = fn
	c.mu.Unlock()
	c.bumpRev(false)
}

func (c *ChatSessionController) SetVTFallback(fn func() string) {
	c.mu.Lock()
	c.vtFallback = fn
	c.mu.Unlock()
}

// PauseLoop stops background polling while keeping parsed items and cursor warm in memory.
func (c *ChatSessionController) PauseLoop() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ResumeLoop resumes incremental tailing on a warm cached controller.
func (c *ChatSessionController) ResumeLoop() {
	c.StartLoop()
}

// SetContextWindowLookup binds an optional host-catalog model -> context window lookup
// (e.g. ~/.pi/agent/models.json contextWindow=272000) so ContextUsage uses exact limits.
func (c *ChatSessionController) SetContextWindowLookup(fn func(model string) int) {
	c.mu.Lock()
	c.ctxWindowLookup = fn
	c.mu.Unlock()
}

func (c *ChatSessionController) parseLinesLocked(format TranscriptFormat, lines []string, firstLine int) []ChatTurnItem {
	switch format {
	case FormatPi:
		return parsePiOmpJSONLWithSeed(lines, firstLine, "pi", c.seedEffort, c.seedModel)
	case FormatPiOmp:
		return parsePiOmpJSONLWithSeed(lines, firstLine, "omp", c.seedEffort, c.seedModel)
	default:
		return ParseTranscriptLinesAt(format, lines, firstLine)
	}
}

// ContextUsage returns the latest parsed token footprint for this session.
func (c *ChatSessionController) ContextUsage() ContextUsage {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	u := c.contextUsage
	lookup := c.ctxWindowLookup
	c.mu.Unlock()
	if u.Valid() && lookup != nil && u.Model != "" {
		if win := lookup(u.Model); win > 0 {
			u.WindowTokens = win
		}
	}
	return u
}

// IsActivelySyncing reports whether the UI should render an animated sync indicator
// (initial load, cached snapshot catchup, or explicit user/resume refresh).
func (c *ChatSessionController) IsActivelySyncing() bool {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	if c.manualSync.Load() {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.source == SourceLoading || c.cachedSnapshot
}

// ManualRefreshAsync triggers a user-visible animated refresh and re-verifies the active JSONL path
// in case the agent rotated to a new transcript (e.g. after `/clear` or `/resume`). A press while a
// refresh runs is served by that runner once it finishes.
func (c *ChatSessionController) ManualRefreshAsync() {
	if c.isClosed() {
		return
	}
	c.manualSync.Store(true)
	c.bumpRev(false)
	c.RefreshAsync()
}

// recheckLatestPathIfChanged switches to a newer transcript file if the harness rotated sessions (e.g. `/clear`).
func (c *ChatSessionController) recheckLatestPathIfChanged(ctx context.Context) bool {
	if c.pinned || c.backend == nil || c.resolver == nil || c.isClosed() {
		return false
	}
	key := c.currentKey()
	at, ok := c.backend.FindTerminal(key)
	if !ok {
		return false
	}
	res, err := c.resolver.ResolveLatestForStale(ctx, key, at.Terminal, c.backend)
	if err != nil || res.Path == "" {
		return false
	}
	c.mu.Lock()
	switched := res.Path != c.resolvedPath || res.On != c.onMachine
	if switched {
		c.resolvedPath = res.Path
		c.format = res.Format
		c.onMachine = res.On
		c.knownLines = res.KnownLines
		c.knownTail = res.Tail
		c.firstLine = 0
		c.lastLine = 0
		c.totalLines = 0
		c.rawLines = nil
		c.staleWorkingPolls = 0
	}
	c.lastStaleRecheck = time.Now()
	c.mu.Unlock()
	return switched
}

// IsCachedSnapshot reports whether the current items came from the local Frame-0 snapshot cache
// while the live remote sync is still catching up.
func (c *ChatSessionController) IsCachedSnapshot() bool {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cachedSnapshot
}

// SetScrollHook binds an external conversation viewport (such as chat.ConversationState.JumpToLatest)
// so optimistic user sends and tail updates keep following the bottom smoothly.
func (c *ChatSessionController) SetScrollHook(fn func(animated bool)) {
	c.mu.Lock()
	c.scrollHook = fn
	c.mu.Unlock()
}

func (c *ChatSessionController) persistSnapshotLocked() {
	if c.snapshots == nil || len(c.parsedItems) == 0 || c.source == SourceVTFallback {
		return
	}
	// Keep the newest lines within both bounds; they stay contiguous up to lastLine.
	raw := c.rawLines
	keep, size := 0, 0
	for i := len(raw) - 1; i >= 0 && keep < chatSnapshotRawLines; i-- {
		if size+len(raw[i]) > chatSnapshotRawBytes {
			break
		}
		size += len(raw[i])
		keep++
	}
	first := c.firstLine + len(raw) - keep
	raw = raw[len(raw)-keep:]
	snap := ChatSnapshot{
		Source:       c.source,
		Format:       c.format,
		ResolvedPath: c.resolvedPath,
		OnMachine:    c.onMachine,
		LastLine:     c.lastLine,
		FirstLine:    first,
		TotalLines:   c.totalLines,
		RawLines:     append([]string(nil), raw...),
		Items:        append([]ChatTurnItem(nil), c.parsedItems...),
		ContextUsage: c.contextUsage,
		UpdatedMS:    time.Now().UnixMilli(),
	}
	store := c.snapshots
	key := c.key
	go store.SaveChat(key, snap)
}

// StartLoop launches the initial sync and lightweight 1.5s working-only tail ticker.
func (c *ChatSessionController) StartLoop() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.cancel != nil {
		c.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.loopCtx = ctx
	c.cancel = cancel
	c.mu.Unlock()

	c.RefreshAsync()
	go func() {
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		// settle keeps looking for a few ticks after the agent comes to rest: Claude Code reports
		// that it is done before it writes the turn's last lines.
		settle := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if c.shouldPollWorking() {
					settle = 2
					c.RefreshAsync()
				} else if settle > 0 && !isAway() {
					settle--
					c.RefreshAsync()
				}
			}
		}
	}()
}

func (c *ChatSessionController) shouldPollWorking() bool {
	if isAway() {
		return false // nobody is reading; coming back refreshes the chat
	}
	busy := c.agentBusy()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false
	}
	pending := c.pendingReply
	if pending.id != "" && time.Since(pending.since) > 5*time.Minute {
		c.pendingReply = pendingChatReply{}
	}
	// A transport receipt alone must not spin forever or keep a dead link polling forever.
	changed := false
	hasOpt := c.pendingReply.id != ""
	now := time.Now()
	for i := range c.optimistic {
		msg := &c.optimistic[i]
		if busy && msg.mode == string(chatQueue) && !msg.unconfirmed && !msg.submittedAt.IsZero() {
			msg.heldAt = now
		}
		waitFrom := msg.submittedAt
		if msg.heldAt.After(waitFrom) {
			waitFrom = msg.heldAt
		}
		if !msg.submittedAt.IsZero() && !msg.unconfirmed && now.Sub(waitFrom) >= deliveryCheckDelay {
			msg.unconfirmed = true
			changed = true
		}
		if !msg.unconfirmed {
			hasOpt = true
		}
	}
	src := c.source
	cached := c.cachedSnapshot
	expired := pending.id != c.pendingReply.id
	c.mu.Unlock()
	if expired || changed {
		c.bumpRev(false)
	}

	if hasOpt || cached || src == SourceLoading || c.pinned {
		return true // a subagent's chat is open only while someone reads it
	}
	if c.backend != nil {
		if at, ok := c.backend.FindTerminal(c.currentKey()); ok {
			kind := DetectHarnessKind(at.Terminal)
			// Self-heal known JSONL harnesses if an initial transient hiccup dropped them to SourceVTFallback.
			if src == SourceVTFallback && isJSONLHarnessKind(kind) {
				c.mu.Lock()
				due := time.Since(c.lastFallbackRetry) >= 6*time.Second
				if due {
					c.lastFallbackRetry = time.Now()
				}
				c.mu.Unlock()
				if due {
					return true
				}
			}
			st := at.Terminal.StateWord()
			// Some Pi sessions only publish terminal liveness. Their JSONL can grow
			// after an intermediate assistant message without a working event.
			if src == SourceJSONL && at.Terminal.Status == nil && !at.Terminal.Finished() && kind != "" {
				return true
			}
			return st == "working" || st == "blocked"
		}
	}
	return false
}

func isJSONLHarnessKind(kind string) bool {
	switch kind {
	case "claude", "codex", "pi", "omp", "antigravity":
		return true
	default:
		return false
	}
}

// Close stops background polling cleanly when leaving or switching sessions.
func (c *ChatSessionController) Close() {
	c.mu.Lock()
	c.closed = true
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *ChatSessionController) isClosed() bool {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	return closed
}

func (c *ChatSessionController) bumpRev(scrollToEnd bool) {
	if c.isClosed() {
		return
	}
	if c.cx != nil && c.rev != nil {
		c.cx.Post(func() {
			if c.isClosed() {
				return
			}
			c.rev.Set(c.rev.Get() + 1)
			if scrollToEnd && c.following() {
				c.scrollRef.ScrollToEnd(false)
				c.mu.Lock()
				hook := c.scrollHook
				c.mu.Unlock()
				if hook != nil {
					hook(false)
				}
			}
		})
	}
}

// following reports whether new turns scroll into view: the reader is neither scrolling nor resting above
// the latest turn. Call it on the UI thread.
func (c *ChatSessionController) following() bool {
	return !c.readerScrolling && (c.scrolledUp == nil || !c.scrolledUp.GetUntracked())
}

// ScrollToBottom scrolls the chat viewport to the latest item.
func (c *ChatSessionController) ScrollToBottom() {
	if c.scrolledUp != nil {
		c.scrolledUp.Set(false)
	}
	c.scrollRef.ScrollToEnd(true)
	c.mu.Lock()
	hook := c.scrollHook
	c.mu.Unlock()
	if hook != nil {
		hook(true)
	}
}

// PendingQuestionTool returns the active unanswered interactive question tool call
// (AskUserQuestion / ask_question / ask_user_question) at the tail of this transcript, if any.
func (c *ChatSessionController) PendingQuestionTool() (PendingQuestion, bool) {
	if c == nil {
		return PendingQuestion{}, false
	}
	return ExtractPendingQuestionFromItems(c.Items())
}

// Items returns a snapshot of the normalized, optimistic-merged conversation items.
func (c *ChatSessionController) Items() []ChatTurnItem {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ChatTurnItem, len(c.mergedItems))
	copy(out, c.mergedItems)
	return out
}

// itemCount is how many turns the conversation holds now (not reactive).
func (c *ChatSessionController) itemCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.mergedItems)
}

// Source returns the current transcript source (JSONL, VT fallback, or loading).
// hasTranscript reports whether the controller reads a real agent transcript. Unlike Source it
// subscribes to nothing, so it is safe to call while deciding how to open a session.
func (c *ChatSessionController) hasTranscript() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.source == SourceJSONL
}

func (c *ChatSessionController) Source() TranscriptSource {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.source
}

// HasOlder reports whether earlier JSONL lines exist before the loaded window.
func (c *ChatSessionController) HasOlder() bool {
	return c.OlderRemaining() > 0
}

// OlderRemaining returns how many earlier JSONL lines remain unloaded above firstLine.
func (c *ChatSessionController) OlderRemaining() int {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.source != SourceJSONL || c.firstLine <= 1 {
		return 0
	}
	return c.firstLine - 1
}

// IsLoadingOlder reports whether an older-page fetch is currently in flight.
func (c *ChatSessionController) IsLoadingOlder() bool {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loadingOlder
}

// IsExpanded reports whether a thinking/tool item is expanded.
func (c *ChatSessionController) IsExpanded(id string) bool {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expanded[id]
}

// ToggleExpanded flips expansion state for a collapsible item.
func (c *ChatSessionController) ToggleExpanded(id string) {
	c.mu.Lock()
	c.expanded[id] = !c.expanded[id]
	c.mu.Unlock()
	c.bumpRev(false)
}

// AddOptimisticUser immediately appends a sent user message to the chat tail
// (recording its baseline file line so earlier identical prompts never eat it),
// returning an ID that RemoveOptimistic can roll back if terminal.send fails.
func (c *ChatSessionController) AddOptimisticUser(text string) string {
	return c.beginChatSend(text, "")
}

func (c *ChatSessionController) beginChatSend(text, mode string) string {
	return c.beginOptimistic(optimisticMsg{transcriptBoundary: c.sendBoundary(), text: strings.TrimSpace(text), mode: mode})
}

func (c *ChatSessionController) sendBoundary() transcriptBoundary {
	if c == nil {
		return transcriptBoundary{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return transcriptBoundary{afterLine: c.lastLine, transcript: c.resolvedPath}
}

// The transcript may already have advanced while we were waiting for the upload and submission RPCs.
func (c *ChatSessionController) recordAttachment(before transcriptBoundary, text string, imageCount int, mode string) string {
	if imageCount > 0 {
		text = strings.TrimSpace(strings.Repeat("[图片附件]\n", imageCount) + strings.TrimSpace(text))
	}
	return c.beginOptimistic(optimisticMsg{transcriptBoundary: before, text: text, mode: mode, imageCount: imageCount})
}

func (c *ChatSessionController) beginOptimistic(msg optimisticMsg) string {
	if msg.text == "" {
		return ""
	}
	seq := c.optSeq.Add(1)
	id := fmt.Sprintf("opt-%d", seq)
	msg.id = id
	if msg.typedAt.IsZero() {
		msg.typedAt = time.Now()
	}
	c.mu.Lock()
	c.pendingReply = pendingChatReply{id: id, phase: "正在发送", since: time.Now()}
	c.optimistic = append(c.optimistic, msg)
	c.rebuildMergedLocked()
	c.mu.Unlock()
	c.bumpRev(true)
	return id
}

// RemoveOptimistic removes a pending optimistic message (used when terminal.send returns an error).
func (c *ChatSessionController) RemoveOptimistic(id string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	kept := c.optimistic[:0]
	changed := c.pendingReply.id == id
	if changed {
		c.pendingReply = pendingChatReply{}
	}
	for _, opt := range c.optimistic {
		if opt.id == id {
			changed = true
			continue
		}
		kept = append(kept, opt)
	}
	c.optimistic = kept
	if changed {
		c.rebuildMergedLocked()
	}
	c.mu.Unlock()
	if changed {
		c.bumpRev(false)
	}
}

// receiptRangeLocked returns the pending messages represented by one user turn.
// Prefer one exact match. Pi can submit consecutive pastes as a single editor
// buffer, so also accept a complete newline-joined sequence, never a substring.
func (c *ChatSessionController) receiptRangeLocked(it ChatTurnItem) (int, int) {
	eligible := func(msg optimisticMsg) bool {
		return it.SourceLine > msg.afterLine && (msg.transcript == "" || msg.transcript == c.resolvedPath)
	}
	for i, msg := range c.optimistic {
		if eligible(msg) && msg.matches(it.Text) {
			return i, i + 1
		}
	}
	if c.format == FormatPi && strings.Contains(it.Text, "\n") {
		for i := range c.optimistic {
			rest := it.Text
			for j := i; j < len(c.optimistic); j++ {
				msg := c.optimistic[j]
				if msg.imageCount != 0 || !eligible(msg) {
					break
				}
				if j > i && rest == msg.text {
					return i, j + 1
				}
				var ok bool
				rest, ok = strings.CutPrefix(rest, msg.text+"\n")
				if !ok {
					break
				}
			}
		}
	}
	return 0, 0
}

func (c *ChatSessionController) reconcileReceiptsLocked() {
	if c.source == SourceJSONL && len(c.optimistic) > 0 {
		for _, it := range c.parsedItems {
			if it.Role != RoleUser || it.FromAgent != "" || it.Notice != "" || c.usedReceipts[it.SourceLine] {
				continue
			}
			start, end := c.receiptRangeLocked(it)
			if start == end {
				continue
			}
			for _, msg := range c.optimistic[start:end] {
				if c.pendingReply.id == msg.id {
					c.pendingReply.userID = it.ID
					c.pendingReply.phase = "Agent 已收到，等待回复"
				}
			}
			if c.usedReceipts == nil {
				c.usedReceipts = make(map[int]bool)
			}
			c.usedReceipts[it.SourceLine] = true
			c.optimistic = slices.Delete(c.optimistic, start, end)
			if len(c.optimistic) == 0 {
				break
			}
		}
	}
	if len(c.optimistic) == 0 {
		c.usedReceipts = nil
	}
}

func (c *ChatSessionController) rebuildMergedLocked() {
	c.reconcileReceiptsLocked()
	// Keep unmatched bubbles at the send boundary. Older history may be
	// prepended and newer assistant/tool turns must still reach the bottom.
	merged := make([]ChatTurnItem, 0, len(c.parsedItems)+len(c.optimistic))
	next := 0
	for _, opt := range c.optimistic {
		for next < len(c.parsedItems) && c.parsedItems[next].SourceLine <= opt.afterLine {
			merged = append(merged, c.parsedItems[next])
			next++
		}
		merged = append(merged, ChatTurnItem{ID: opt.id, Role: RoleUser, Text: opt.text, DeliveryMode: opt.mode, Optimistic: true, At: opt.typedAt, Images: mergeImages(nil, attachedImagePaths(opt.text))})
	}
	merged = append(merged, c.parsedItems[next:]...)
	seenUser := false
	for i := range merged {
		it := &merged[i]
		if c.pendingReply.id == "" {
			continue
		}
		if it.ID == c.pendingReply.userID {
			seenUser = true
			continue
		}
		if seenUser {
			switch it.Role {
			case RoleThinking:
				c.pendingReply.phase = "正在思考"
			case RoleToolGroup:
				c.pendingReply.phase = "正在使用工具"
			case RoleAssistant:
				c.pendingReply = pendingChatReply{}
			}
		}
	}
	c.mergedItems = merged
	c.planEntrancesLocked()
}

// RefreshAsync triggers a non-overlapping background refresh tied to the controller's lifecycle context.
// Its runner refreshes until no press is waiting: a press stores manualSync before it tries to start a
// runner, and the runner stops running before it looks at manualSync, so one of them serves the press.
func (c *ChatSessionController) RefreshAsync() {
	if c.isClosed() || !c.refreshing.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	parentCtx := c.loopCtx
	c.mu.Unlock()
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	go func() {
		for {
			manual := c.manualSync.Load()
			ctx, cancel := context.WithTimeout(parentCtx, 25*time.Second)
			if manual {
				c.recheckLatestPathIfChanged(ctx)
			}
			_ = c.RefreshSync(ctx)
			cancel()
			if manual {
				c.manualSync.Store(false)
				c.bumpRev(false)
			}
			c.refreshing.Store(false)
			if !c.manualSync.Load() || !c.refreshing.CompareAndSwap(false, true) {
				return
			}
		}
	}()
}

// RefreshSync performs one serialized transcript discovery / tail step.
func (c *ChatSessionController) RefreshSync(ctx context.Context) error {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	hasResolved := c.resolvedPath != ""
	curPath := c.resolvedPath
	curFmt := c.format
	curOn := c.onMachine
	lastLine := c.lastLine
	c.mu.Unlock()

	if c.backend == nil {
		c.applyVTFallback()
		return nil
	}

	if !hasResolved && !c.pinned {
		key := c.currentKey()
		at, ok := c.backend.FindTerminal(key)
		if ok {
			res, err := c.resolver.Resolve(ctx, key, at.Terminal, c.backend)
			if err != nil {
				// The machine could not be asked: keep what is shown and search again on the next refresh.
				return err
			}
			if res.Path != "" {
				curPath = res.Path
				curFmt = res.Format
				curOn = res.On
				hasResolved = true
				c.mu.Lock()
				c.resolvedPath = curPath
				c.format = curFmt
				c.onMachine = curOn
				if res.KnownLines > 0 {
					c.knownLines = res.KnownLines
					c.knownTail = res.Tail
				}
				c.mu.Unlock()
			}
		}
	}
	if c.isClosed() {
		return ctx.Err()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if !hasResolved {
		c.mu.Lock()
		keepJSONL := c.source == SourceJSONL && len(c.parsedItems) > 0
		c.mu.Unlock()
		if keepJSONL {
			return nil
		}
		c.applyVTFallback()
		return nil
	}

	if lastLine <= 0 {
		return c.loadInitialJSONLWindow(ctx, curPath, curFmt, curOn)
	}
	c.mu.Lock()
	verify := c.verifyOnOpen
	c.verifyOnOpen = false
	c.mu.Unlock()
	if !verify {
		err := c.tailJSONLFromLastLine(ctx, curPath, curFmt, curOn, lastLine)
		if err == nil {
			err = c.backfillSparseWindowLocked(ctx)
		}
		return err
	}
	// Resumed from a snapshot: read the new lines and confirm the pane's session at the same time,
	// so a reopen costs one round trip; a pane that now runs another session reloads from it.
	check := make(chan ResolvedTranscript, 1)
	key := c.currentKey()
	go func() {
		at, found := c.backend.FindTerminal(key)
		if !found {
			check <- ResolvedTranscript{}
			return
		}
		res, _ := c.resolver.Resolve(ctx, key, at.Terminal, c.backend) // a link error leaves Path empty: keep the current one
		check <- res
	}()
	err := c.tailJSONLFromLastLine(ctx, curPath, curFmt, curOn, lastLine)
	v := <-check
	if v.Path == "" || v.Path == curPath && v.On == curOn {
		return err
	}
	c.mu.Lock()
	c.resolvedPath, c.format, c.onMachine = v.Path, v.Format, v.On
	c.knownLines = v.KnownLines
	c.knownTail = v.Tail
	c.firstLine, c.lastLine, c.totalLines = 0, 0, 0
	c.rawLines = nil
	c.parsedItems = nil
	c.rebuildMergedLocked()
	c.mu.Unlock()
	return c.loadInitialJSONLWindow(ctx, v.Path, v.Format, v.On)
}

// readWindowAdaptive halves Limit if oversized lines hit herdr-core's 8 MiB file.read response cap.
func (c *ChatSessionController) readWindowAdaptive(ctx context.Context, path, on string, endLine, wantLines int) (hc.FileReadResult, error) {
	limit := wantLines
	for {
		if ctx.Err() != nil {
			return hc.FileReadResult{}, ctx.Err()
		}
		start := endLine - limit + 1
		if start < 1 {
			start = 1
		}
		count := endLine - start + 1
		win, err := c.backend.FileRead(ctx, c.currentKey().InstanceID, hc.FileReadParams{
			Path:   path,
			Offset: start,
			Limit:  count,
			On:     on,
		})
		if err == nil {
			return win, nil
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return hc.FileReadResult{}, err
		}
		var rpcErr *hc.RPCError
		if errors.As(err, &rpcErr) && (rpcErr.Kind() == "not_found" || rpcErr.Kind() == "invalid_params") {
			return hc.FileReadResult{}, err
		}
		if limit <= 10 {
			return hc.FileReadResult{}, err
		}
		limit /= 2
	}
}

func isTransientReadErr(err error) bool {
	if err == nil {
		return false
	}
	// Remote RPC errors (not_found, invalid_params, permission_denied) are authoritative file errors;
	// transport/offline/context errors ("instance offline", EOF, SSH reset, timeout) are transient
	// and must never downgrade a Chat session into plain-text VT fallback. So is a relay that has lost
	// the machine for now (machine_unknown, unavailable): it could not ask it.
	var rpcErr *hc.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr.Kind() == "machine_unknown" || rpcErr.Kind() == "unavailable"
	}
	return true
}

// transportErr is err when the machine could not be asked, and nil when it answered: an RPC error such
// as not_found is an answer, so a resolver takes it as a miss.
func transportErr(err error) error {
	if isTransientReadErr(err) {
		return err
	}
	return nil
}

func (c *ChatSessionController) invalidateResolvedOnHardErr(err error) {
	if c.pinned {
		return
	}
	var rpcErr *hc.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Kind() == "not_found" {
		c.resolver.Invalidate(c.currentKey())
		c.mu.Lock()
		c.resolvedPath = ""
		c.mu.Unlock()
	}
}

func (c *ChatSessionController) loadInitialJSONLWindow(ctx context.Context, path string, format TranscriptFormat, on string) error {
	c.mu.Lock()
	total := c.knownLines
	tail := c.knownTail
	c.knownLines = 0
	c.knownTail = nil
	c.mu.Unlock()

	if total <= 0 {
		probe, err := c.backend.FileRead(ctx, c.currentKey().InstanceID, hc.FileReadParams{
			Path:   path,
			Offset: 1,
			Limit:  1,
			On:     on,
		})
		if err != nil {
			if isEmptyFileOffsetErr(err) {
				c.mu.Lock()
				c.resolvedPath = path
				c.format = format
				c.onMachine = on
				c.source = SourceJSONL
				c.cachedSnapshot = false
				c.firstLine = 0
				c.lastLine = 0
				c.totalLines = 0
				c.rawLines = nil
				c.parsedItems = nil
				c.rebuildMergedLocked()
				c.mu.Unlock()
				c.bumpRev(false)
				return nil
			}
			c.invalidateResolvedOnHardErr(err)
			if !isTransientReadErr(err) {
				c.applyVTFallback()
			}
			return err
		}
		total = probe.Lines
	}

	if total <= 0 {
		c.mu.Lock()
		c.resolvedPath = path
		c.format = format
		c.onMachine = on
		c.source = SourceJSONL
		c.cachedSnapshot = false
		c.firstLine = 0
		c.lastLine = 0
		c.totalLines = 0
		c.rawLines = nil
		c.parsedItems = nil
		c.rebuildMergedLocked()
		c.mu.Unlock()
		c.bumpRev(false)
		return nil
	}

	var win hc.FileReadResult
	var err error
	if t := tailFor(tail, total, initialTailWindowLines(format, on)); t != nil {
		win = *t
	} else {
		win, err = c.readWindowAdaptive(ctx, path, on, total, initialTailWindowLines(format, on))
	}
	if err != nil {
		c.invalidateResolvedOnHardErr(err)
		if !isTransientReadErr(err) {
			c.applyVTFallback()
		}
		return err
	}

	var chunkLines []string
	var skills []slashEntry
	// commit shows a window: the first one at once (it holds the newest turns), and a wider one
	// after it when the first held too few turns, so the extra read never delays the first paint.
	commit := func(w hc.FileReadResult) []ChatTurnItem {
		chunkLines = splitJSONLLines(w.Text)
		usage := ParseTranscriptUsage(format, chunkLines)
		skills = nil
		if format == FormatPi {
			skills = piSkillManifest(chunkLines)
		}
		c.mu.Lock()
		if w.First <= 1 {
			c.seedEffort = ""
			c.seedModel = ""
		}
		c.piSkills = skills
		c.resolvedPath = path
		c.format = format
		c.onMachine = on
		c.source = SourceJSONL
		c.cachedSnapshot = false
		c.firstLine = w.First
		c.lastLine = w.Last
		c.totalLines = w.Lines
		c.rawLines = chunkLines
		c.parsedItems = c.parseLinesLocked(format, chunkLines, w.First)
		if usage.Valid() {
			c.contextUsage = usage
		}
		c.rebuildMergedLocked()
		c.persistSnapshotLocked()
		items := c.parsedItems
		c.mu.Unlock()
		c.bumpRev(true)
		return items
	}
	// Long runs of metadata can fill the first read with too few displayable turns: Claude writes
	// hundreds of data-flow-records in a row while a subagent works. Widen threefold until the window
	// holds enough turns, reaches the file's start, or spans chatMaxInitialLines.
	shown := commit(win)
	for want := initialTailWindowLines(format, on); win.First > 1 && len(shown) < chatMinInitialItems && want < chatMaxInitialLines && !c.isClosed(); {
		want *= 3
		wider, err := c.readWindowAdaptive(ctx, path, on, total, want)
		if err != nil || c.isClosed() {
			break
		}
		win = wider
		shown = commit(win)
	}
	// Read Pi/OMP session header when tail window skipped lines 1..N so initial
	// thinking_level_change (e.g. high), model_change, and skill manifest are never missed.
	if (format == FormatPi || format == FormatPiOmp) && win.First > 1 {
		header, err := c.backend.FileRead(ctx, c.currentKey().InstanceID, hc.FileReadParams{Path: path, On: on, Offset: 1, Limit: min(24, win.First-1)})
		if err == nil {
			hdrLines := splitJSONLLines(header.Text)
			hdrEffort, hdrModel := parsePiSessionHeaderState(hdrLines)
			var foundSkills []slashEntry
			if format == FormatPi && skills == nil {
				foundSkills = piSkillManifest(hdrLines)
			}
			if hdrEffort != "" || hdrModel != "" || foundSkills != nil {
				c.mu.Lock()
				if foundSkills != nil {
					c.piSkills = foundSkills
				}
				if hdrEffort != "" {
					c.seedEffort = hdrEffort
				}
				if hdrModel != "" {
					c.seedModel = hdrModel
				}
				if hdrEffort != "" || hdrModel != "" {
					c.parsedItems = c.parseLinesLocked(format, c.rawLines, c.firstLine)
					c.rebuildMergedLocked()
					c.persistSnapshotLocked()
				}
				c.mu.Unlock()
				c.bumpRev(false)
			}
		}
	}
	return nil
}

func (c *ChatSessionController) tailJSONLFromLastLine(ctx context.Context, path string, format TranscriptFormat, on string, lastLine int) error {
	curOffset := lastLine
	anyChanged := false
	grew := false
	hitSameTail := false

	// Read forward adaptively (halving limit on 8 MiB response caps so oversized screenshots/tool dumps never stall tailing!).
	for batch := 0; batch < 4; batch++ {
		limit := 121
		var win hc.FileReadResult
		var err error
		for {
			win, err = c.backend.FileRead(ctx, c.currentKey().InstanceID, hc.FileReadParams{
				Path:   path,
				Offset: curOffset,
				Limit:  limit,
				On:     on,
			})
			if err == nil {
				break
			}
			if isOffsetPastEOF(err, curOffset) {
				c.mu.Lock()
				c.lastLine = 0
				c.mu.Unlock()
				return c.loadInitialJSONLWindow(ctx, path, format, on)
			}
			var rpcErr *hc.RPCError
			if errors.As(err, &rpcErr) && rpcErr.Kind() == "not_found" && !c.pinned {
				c.resolver.Invalidate(c.currentKey())
				if c.recheckLatestPathIfChanged(ctx) {
					c.mu.Lock()
					newPath, newFmt, newOn := c.resolvedPath, c.format, c.onMachine
					c.mu.Unlock()
					return c.loadInitialJSONLWindow(ctx, newPath, newFmt, newOn)
				}
				c.mu.Lock()
				c.resolvedPath = ""
				c.lastLine = 0
				keepJSONL := c.source == SourceJSONL && len(c.parsedItems) > 0
				c.mu.Unlock()
				if !keepJSONL {
					c.applyVTFallback()
				}
				return nil
			}
			if c.pinned || isTransientReadErr(err) || limit <= 10 || (errors.As(err, &rpcErr) && rpcErr.Kind() == "invalid_params") {
				break // a subagent's chat keeps its file and tries it again on the next poll
			}
			limit /= 2
		}
		if err != nil {
			break
		}

		if win.Lines < curOffset {
			c.mu.Lock()
			c.lastLine = 0
			c.mu.Unlock()
			return c.loadInitialJSONLWindow(ctx, path, format, on)
		}

		// If the file jumped far ahead (>400 lines) while we were away, skip multi-batch catchup
		// and jump straight to the latest tail window in 1 single RTT!
		if win.Lines-curOffset > 400 {
			c.mu.Lock()
			c.lastLine = 0
			c.knownLines = win.Lines
			c.mu.Unlock()
			return c.loadInitialJSONLWindow(ctx, path, format, on)
		}

		chunk := splitJSONLLines(win.Text)
		if len(chunk) == 0 {
			break
		}

		c.mu.Lock()
		prevCount := len(c.parsedItems)
		if len(c.rawLines) > 0 && win.First == c.lastLine {
			sameTail := len(chunk) == 1 && c.rawLines[len(c.rawLines)-1] == chunk[0] && win.Lines == c.totalLines
			if sameTail {
				hitSameTail = true
				if c.cachedSnapshot {
					c.cachedSnapshot = false
					anyChanged = true
				}
				c.mu.Unlock()
				break
			}
			c.rawLines[len(c.rawLines)-1] = chunk[0]
			if len(chunk) > 1 {
				c.rawLines = append(c.rawLines, chunk[1:]...)
			}
		} else if win.First > c.lastLine {
			c.rawLines = append(c.rawLines, chunk...)
		}
		if format == FormatPi {
			if skills := piSkillManifest(chunk); skills != nil {
				c.piSkills = skills
			}
		}
		c.lastLine = win.Last
		c.totalLines = win.Lines
		c.source = SourceJSONL
		c.cachedSnapshot = false
		c.staleWorkingPolls = 0
		c.parsedItems = c.parseLinesLocked(format, c.rawLines, c.firstLine)
		if usage := ParseTranscriptUsage(format, c.rawLines); usage.Valid() {
			c.contextUsage = usage
		}
		c.rebuildMergedLocked()
		c.persistSnapshotLocked()
		if len(c.parsedItems) > prevCount {
			grew = true
		}
		anyChanged = true
		c.mu.Unlock()

		if win.Last >= win.Lines {
			break
		}
		curOffset = win.Last
	}

	if anyChanged {
		c.bumpRev(grew)
	}

	// Self-healing stale-file detection: if the agent is actively "working" yet the current JSONL
	// produced zero new lines for 2 consecutive polls, check whether `/clear` or `/resume` rotated to a newer file!
	if hitSameTail && !grew && c.backend != nil {
		if at, ok := c.backend.FindTerminal(c.currentKey()); ok && at.Terminal.StateWord() == "working" {
			c.mu.Lock()
			c.staleWorkingPolls++
			shouldRecheck := c.staleWorkingPolls >= 2 && time.Since(c.lastStaleRecheck) >= 4*time.Second
			c.mu.Unlock()
			if shouldRecheck && c.recheckLatestPathIfChanged(ctx) {
				c.mu.Lock()
				newPath, newFmt, newOn := c.resolvedPath, c.format, c.onMachine
				c.mu.Unlock()
				return c.loadInitialJSONLWindow(ctx, newPath, newFmt, newOn)
			}
		}
	}
	return nil
}

// backfillSparseWindowLocked reads 250 earlier lines when the window shows too few turns and has room
// to grow. The first read widens past bookkeeping, but a widening cut short (a timeout, a route
// swap) left a window of bookkeeping alone that following the tail never fills; each refresh now
// reaches back one step more until the turns show or the window spans chatMaxInitialLines.
func (c *ChatSessionController) backfillSparseWindowLocked(ctx context.Context) error {
	c.mu.Lock()
	sparse := c.source == SourceJSONL && c.firstLine > 1 && len(c.parsedItems) < chatMinInitialItems &&
		c.lastLine-c.firstLine+1 < chatMaxInitialLines
	c.mu.Unlock()
	if !sparse {
		return nil
	}
	return c.loadOlderLocked(ctx)
}

// LoadOlder triggers an asynchronous fetch of the previous 250 JSONL lines.
func (c *ChatSessionController) LoadOlder() {
	c.mu.Lock()
	if c.closed || c.loadingOlder || c.source != SourceJSONL || c.firstLine <= 1 {
		c.mu.Unlock()
		return
	}
	c.loadingOlder = true
	parentCtx := c.loopCtx
	c.mu.Unlock()
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	c.bumpRev(false)

	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 12*time.Second)
		defer cancel()
		_ = c.LoadOlderSync(ctx)
	}()
}

// LoadOlderSync synchronously prepends up to 250 earlier JSONL lines before firstLine.
func (c *ChatSessionController) LoadOlderSync(ctx context.Context) error {
	c.syncMu.Lock()
	defer c.syncMu.Unlock()
	return c.loadOlderLocked(ctx)
}

// loadOlderLocked is LoadOlderSync for a caller that holds syncMu.
func (c *ChatSessionController) loadOlderLocked(ctx context.Context) error {
	c.mu.Lock()
	if c.closed || c.source != SourceJSONL || c.firstLine <= 1 || c.resolvedPath == "" {
		c.loadingOlder = false
		c.mu.Unlock()
		return nil
	}
	prevEnd := c.firstLine - 1
	path := c.resolvedPath
	format := c.format
	on := c.onMachine
	c.loadingOlder = true
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.loadingOlder = false
		c.mu.Unlock()
		c.bumpRev(false)
	}()

	win, err := c.readWindowAdaptive(ctx, path, on, prevEnd, chatTailWindowLines)
	if err != nil {
		return err
	}
	olderChunk := splitJSONLLines(win.Text)

	c.mu.Lock()
	combined := make([]string, 0, len(olderChunk)+len(c.rawLines))
	combined = append(combined, olderChunk...)
	combined = append(combined, c.rawLines...)
	c.rawLines = combined
	c.firstLine = win.First
	if win.Lines > c.totalLines {
		c.totalLines = win.Lines
	}
	c.parsedItems = c.parseLinesLocked(format, c.rawLines, c.firstLine)
	c.rebuildMergedLocked()
	c.mu.Unlock()
	return nil
}

func (c *ChatSessionController) applyVTFallback() {
	if c.isClosed() {
		return
	}
	reason := c.noTranscriptReasonFor()
	c.mu.Lock()
	if c.closed || c.source == SourceJSONL && len(c.parsedItems) > 0 {
		c.mu.Unlock()
		return
	}
	// No transcript: the session screen shows the real terminal instead. Terminal text is never
	// re-parsed into chat bubbles, and this state is never saved as a chat snapshot.
	changed := c.source != SourceVTFallback || c.noTranscript != reason || len(c.parsedItems) > 0
	c.source = SourceVTFallback
	c.cachedSnapshot = false
	c.parsedItems = nil
	c.noTranscript = reason
	c.rebuildMergedLocked()
	c.mu.Unlock()
	if changed {
		c.bumpRev(false)
	}
}

// noTranscriptReasonFor explains, in one line, why this pane definitely has no readable transcript:
// the resolver found several candidates or none started since the pane opened. Anything else
// (terminal metadata not here yet, a read that failed) is not definite and yields "".
func (c *ChatSessionController) noTranscriptReasonFor() string {
	key := c.currentKey()
	if c.resolver == nil {
		return ""
	}
	miss, ok := c.resolver.Miss(key)
	if !ok {
		return ""
	}
	name := "agent"
	if c.backend != nil {
		if at, found := c.backend.FindTerminal(key); found {
			if label := harnessDisplayName(DetectHarnessKind(at.Terminal)); label != "" {
				name = label
			}
		}
	}
	switch miss.Kind {
	case MissAmbiguous:
		if miss.Candidates > 1 {
			return tr().AgentMissAmbiguousMany(miss.Candidates, name)
		}
		return tr().AgentMissAmbiguous(name)
	case MissNotStarted:
		return tr().AgentMissNotStarted(name)

	}
	return ""
}

// NoTranscriptReason is the one-line reason the pane has no transcript, or "" when it has one.
func (c *ChatSessionController) NoTranscriptReason() string {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A message the user just sent stays in view until its transcript shows up.
	if c.source != SourceVTFallback || len(c.optimistic) > 0 || c.pendingReply.id != "" {
		return ""
	}
	return c.noTranscript
}

func splitJSONLLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func isEmptyFileOffsetErr(err error) bool {
	var rpcErr *hc.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Kind() == "invalid_params" && strings.Contains(rpcErr.Message, "the file has 0 lines")
}

func isOffsetPastEOF(err error, requestedOffset int) bool {
	var rpcErr *hc.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Kind() != "invalid_params" {
		return false
	}
	return strings.Contains(rpcErr.Message, "the file has") && requestedOffset > 0
}

// agentBusy reports whether the session's agent is in a turn (or waiting on the user inside one),
// so a message queued behind that turn is still waiting its turn.
func (c *ChatSessionController) agentBusy() bool {
	if c.backend == nil {
		return false
	}
	at, ok := c.backend.FindTerminal(c.currentKey())
	if !ok {
		return false
	}
	st := at.Terminal.StateWord()
	return st == "working" || st == "blocked"
}

// resolveMissState is what of a terminal's state makes an empty search worth repeating at once.
func resolveMissState(term hc.Terminal) string {
	st := term.StateWord()
	if term.Status != nil {
		st += "|" + term.Status.Kind
	}
	return st
}
