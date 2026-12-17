package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// chatOpenResult is one measured chat open over a weak link.
type chatOpenResult struct {
	Snapshot   time.Duration // cached items on screen (0 when there was no snapshot)
	Fresh      time.Duration // the newest transcript line is in the items
	Calls      int64
	SeqRTs     int
	MaxPar     int64
	BytesDown  int64
	ItemsShown int
	NewBytes   int // bytes of the transcript lines written since the snapshot (warm only)
}

func (r chatOpenResult) String() string {
	snap := "—"
	if r.Snapshot > 0 {
		snap = r.Snapshot.Round(time.Millisecond).String()
	}
	return fmt.Sprintf("snapshot %-7s fresh %-8s calls %2d seq-RT %2d max-par %d down %6.1f KB items %d",
		snap, r.Fresh.Round(time.Millisecond), r.Calls, r.SeqRTs, r.MaxPar, float64(r.BytesDown)/1024, r.ItemsShown)
}

// chatOpenFixture is a remote VPS (instance "vps", reached directly) running one
// Claude pane whose transcript grew by `grown` lines since the last snapshot.
type chatOpenFixture struct {
	key      TermKey
	backend  *fakeTranscriptBackend
	path     string
	lines    []string
	lastMsg  string
	newBytes int
}

func newChatOpenFixture(turns int) *chatOpenFixture {
	key := TermKey{InstanceID: "vps", Addr: "t3"}
	cwd := "/home/dev/app"
	path := "/home/dev/.claude/projects/" + claudeProjectSlug(cwd) + "/sess-weak.jsonl"
	lines := realisticClaudeTranscript(turns)
	be := &fakeTranscriptBackend{
		terms: map[TermKey]AggregatedTerminal{
			key: {Key: key, Terminal: hc.Terminal{
				Address:    "t3",
				Cwd:        cwd,
				State:      "live",
				Foreground: &hc.Foreground{PID: 4242, Name: "2.1.333", Cwd: cwd, Argv: []string{"claude"}},
				Status:     &hc.Status{App: "claude-code", State: "done"},
			}},
		},
		files: map[string][]string{
			"::/home/dev/.claude/sessions/4242.json": {`{"pid":4242,"sessionId":"sess-weak","cwd":"/home/dev/app","startedAt":1796092158778}`},
			"::" + path:                              lines,
		},
		claudeHome: "/home/dev",
	}
	be.execHandler = func(_ string, p hc.ExecParams) (hc.ExecResult, error) {
		code := int32(0)
		if strings.Contains(p.Line, "$HOME") && !strings.Contains(p.Line, ".claude") {
			return hc.ExecResult{Code: &code, Stdout: base64.StdEncoding.EncodeToString([]byte("/home/dev"))}, nil
		}
		return hc.ExecResult{Code: &code}, nil
	}
	return &chatOpenFixture{key: key, backend: be, path: path, lines: lines, lastMsg: fmt.Sprintf("Step %d is done.", turns)}
}

// grow appends n more turns so a cached snapshot is behind the transcript.
func (f *chatOpenFixture) grow(n int) {
	base := len(f.lines)
	more := realisticClaudeTranscript(n)
	for i := range more {
		more[i] = strings.Replace(more[i], `"uuid":"`, fmt.Sprintf(`"uuid":"g%d-`, base), 1)
		more[i] = strings.Replace(more[i], `"text":"Step `, `"text":"Grown step `, 1)
	}
	for _, l := range more {
		f.newBytes += len(l) + 1
	}
	f.lines = append(f.lines, more...)
	f.backend.mu.Lock()
	f.backend.files["::"+f.path] = f.lines
	f.backend.mu.Unlock()
	f.lastMsg = fmt.Sprintf("Grown step %d is done.", n)
}

func itemsContain(items []ChatTurnItem, text string) bool {
	for i := len(items) - 1; i >= 0; i-- {
		if strings.Contains(items[i].Text, text) {
			return true
		}
	}
	return false
}

// measureChatOpen opens the fixture's chat the way the session screen does:
// seed from the snapshot store when it has one, then sync until fresh.
func measureChatOpen(t *testing.T, f *chatOpenFixture, link weakLink, resolver *TranscriptResolver, store *SnapshotStore) chatOpenResult {
	t.Helper()
	wb := newWeakTranscriptBackend(f.backend, link)
	ctrl := NewChatSessionController(nil, f.key, wb, resolver, func() string { return "" })
	defer ctrl.Close()
	var res chatOpenResult
	start := time.Now()
	if store != nil {
		live, _ := f.backend.FindTerminal(f.key)
		if ctrl.SeedFromSnapshot(store, &live.Terminal) {
			res.Snapshot = time.Since(start)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// Fresh is when the newest turn first shows, not when the sync finishes: a sync may go on
	// to widen the window after the first paint.
	synced := make(chan error, 1)
	go func() {
		for !itemsContain(ctrl.Items(), f.lastMsg) && ctx.Err() == nil {
			if err := ctrl.RefreshSync(ctx); err != nil {
				synced <- err
				return
			}
		}
		synced <- nil
	}()
	for !itemsContain(ctrl.Items(), f.lastMsg) {
		if ctx.Err() != nil {
			t.Fatalf("fresh content never arrived over %s", link.Name)
		}
		time.Sleep(2 * time.Millisecond)
	}
	res.Fresh = time.Since(start)
	if err := <-synced; err != nil {
		t.Fatalf("RefreshSync: %v", err)
	}
	res.Calls = wb.calls.Load()
	res.SeqRTs = wb.sequentialRoundTrips()
	res.MaxPar = wb.maxPar.Load()
	res.BytesDown = wb.bytesDown.Load()
	res.ItemsShown = len(ctrl.Items())
	return res
}

func runChatOpenScenarios(t *testing.T, link weakLink) (cold, warm chatOpenResult) {
	t.Helper()
	cold, _, warm = runChatOpenScenariosAll(t, link)
	return cold, warm
}

// runChatOpenScenariosAll measures three opens of a 120-turn chat:
//   - first: the phone has never talked to this machine (its $HOME is not known yet);
//   - cold: no snapshot of this chat, but the machine's $HOME is remembered (persisted after
//     the first contact), which is every later first open of a chat;
//   - warm: the chat was opened before and 3 turns were written since.
func runChatOpenScenariosAll(t *testing.T, link weakLink) (cold, first, warm chatOpenResult) {
	t.Helper()
	first = measureChatOpen(t, newChatOpenFixture(120), link, NewTranscriptResolver(), nil)

	f := newChatOpenFixture(120)
	coldResolver := NewTranscriptResolver()
	coldResolver.SetHome("vps", "", "/home/dev")
	cold = measureChatOpen(t, f, link, coldResolver, nil)

	// Warm: an earlier open left a snapshot and the remote home cached; the
	// agent wrote 3 more turns since.
	f2 := newChatOpenFixture(120)
	store := NewSnapshotStore(nil)
	resolver := NewTranscriptResolver()
	resolver.SetSnapshotStore(store)
	resolver.SetHome("vps", "", "/home/dev")
	prime := NewChatSessionController(nil, f2.key, f2.backend, resolver, func() string { return "" })
	prime.SeedFromSnapshot(store, nil)
	if err := prime.RefreshSync(context.Background()); err != nil {
		t.Fatalf("prime: %v", err)
	}
	prime.Close()
	waitFor(t, func() bool { _, ok := store.LoadChat(f2.key); return ok })
	f2.grow(3)
	warm = measureChatOpen(t, f2, link, resolver, store)
	warm.NewBytes = f2.newBytes
	return cold, first, warm
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in 5s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestChatOpenBaselineWeakLink prints how opening a chat behaves on the two
// cross-border profiles. Run with -v to read the table.
func TestChatOpenBaselineWeakLink(t *testing.T) {
	if testing.Short() {
		t.Skip("weak-link measurement sleeps for real")
	}
	for _, link := range []weakLink{weakLinkA, weakLinkB} {
		cold, first, warm := runChatOpenScenariosAll(t, link)
		t.Logf("%-18s first: %s", link.Name, first)
		t.Logf("%-18s cold:  %s", link.Name, cold)
		t.Logf("%-18s warm:  %s", link.Name, warm)
	}
}

// realisticTerminalHistory returns `lines` lines of colored shell/agent output,
// about the size a busy pane holds.
func realisticTerminalHistory(lines int) []byte {
	var b strings.Builder
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&b, "\x1b[38;5;245m%4d\x1b[0m \x1b[32m✓\x1b[0m internal/chat/parser.go:%d: keep the reading position when the tail grows\r\n", i, i)
	}
	return []byte(b.String())
}

type homeTerminalResult struct {
	Home     time.Duration // hello → subscribe → machines, as coreWorker.run does before the first emit
	Terminal time.Duration // terminal.attach → all initial screen bytes received
	AttachKB float64
}

func measureHomeAndTerminal(t *testing.T, link weakLink, history int) homeTerminalResult {
	t.Helper()
	cli, srv := weakPipe(link)
	defer cli.Close()
	terms := make([]hc.Terminal, 12)
	for i := range terms {
		terms[i] = hc.Terminal{Address: fmt.Sprintf("t%d", i+1), Name: fmt.Sprintf("pane-%d", i+1), Cwd: "/home/dev/app", State: "live",
			Foreground: &hc.Foreground{PID: uint32(4000 + i), Name: "claude", Cwd: "/home/dev/app"}, Status: &hc.Status{App: "claude-code", State: "done"}}
	}
	screen := realisticTerminalHistory(history)
	hc.FakeFramedServer(t, srv, func(method string, params json.RawMessage, writeFrame func(uint32, hc.FrameKind, []byte)) (any, error) {
		switch method {
		case "events.subscribe":
			ch := uint32(2)
			return hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: terms}, nil
		case "machine.list":
			return map[string]any{"machines": []hc.MachineView{{ID: "vps", Name: "vps"}}}, nil
		case "terminal.attach":
			go func() {
				var sz [4]byte
				binary.LittleEndian.PutUint16(sz[0:2], 100)
				binary.LittleEndian.PutUint16(sz[2:4], 32)
				writeFrame(1, hc.FrameResize, sz[:])
				for off := 0; off < len(screen); off += 16 * 1024 {
					end := min(off+16*1024, len(screen))
					writeFrame(1, hc.FrameData, screen[off:end])
				}
			}()
			return hc.AttachResult{Channel: 1, ResizeNotifications: true, Terminal: hc.Terminal{Address: "t1", Cols: 100, Rows: 32}}, nil
		}
		return map[string]any{}, nil
	}, nil)

	c := hc.NewClient(cli)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var res homeTerminalResult
	start := time.Now()
	if _, err := c.HelloFramed(ctx); err != nil {
		t.Fatalf("hello: %v", err)
	}
	if _, err := c.Subscribe(ctx); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	_, _ = c.Machines(ctx)
	res.Home = time.Since(start)

	start = time.Now()
	stream, _, err := c.Attach(ctx, hc.AttachParams{Terminal: "t1", Cols: 100, Rows: 32, History: history, ResizeNotifications: true})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	go func() { <-ctx.Done(); _ = stream.Close() }()
	got := 0
	buf := make([]byte, 64*1024)
	for got < len(screen) {
		n, err := stream.Read(buf)
		got += n
		if err != nil {
			t.Fatalf("screen never arrived over %s (%d/%d bytes): %v", link.Name, got, len(screen), err)
		}
	}
	res.Terminal = time.Since(start)
	res.AttachKB = float64(len(screen)) / 1024
	return res
}

// TestHomeAndTerminalBaselineWeakLink prints the first-screen cost of the home
// list and a terminal attach on both profiles. SSH setup is not modelled.
func TestHomeAndTerminalBaselineWeakLink(t *testing.T) {
	if testing.Short() {
		t.Skip("weak-link measurement sleeps for real")
	}
	for _, link := range []weakLink{weakLinkA, weakLinkB} {
		for _, hist := range []int{2000, vtInitialHistory} {
			r := measureHomeAndTerminal(t, link, hist)
			t.Logf("%-18s home (sequential hello+subscribe+machines): %-8s terminal attach %4d lines: %-8s (%.0f KB)",
				link.Name, r.Home.Round(time.Millisecond), hist, r.Terminal.Round(time.Millisecond), r.AttachKB)
		}
	}
}
