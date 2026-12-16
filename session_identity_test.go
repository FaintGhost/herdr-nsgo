package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
)

// identityFixture is one VPS folder /home/dev/app with Claude transcripts in
// ~/.claude/projects/-home-dev-app/. The pane under test (t1, pid 4242) opened
// at paneCreatedSec; `mtimes` holds each transcript's modification time.
type identityFixture struct {
	key     TermKey
	be      *fakeTranscriptBackend
	mtimes  map[string]int64 // session id -> mtime (seconds)
	pidFile bool
	pidSID  string
}

const paneCreatedSec = 1796090000

func identityPath(sid string) string {
	return "/home/dev/.claude/projects/-home-dev-app/" + sid + ".jsonl"
}

func newIdentityFixture() *identityFixture {
	f := &identityFixture{key: TermKey{InstanceID: "vps", Addr: "t1"}, mtimes: map[string]int64{}}
	created := uint64(paneCreatedSec) * 1000
	f.be = &fakeTranscriptBackend{
		terms: map[TermKey]AggregatedTerminal{
			f.key: {Key: f.key, Terminal: hc.Terminal{
				Address:    "t1",
				Cwd:        "/home/dev/app",
				State:      "live",
				CreatedMS:  created,
				Foreground: &hc.Foreground{PID: 4242, Name: "2.1.333", Cwd: "/home/dev/app", Argv: []string{"claude"}},
				Status:     &hc.Status{App: "claude-code", State: "done"},
			}},
		},
		files: map[string][]string{},
	}
	f.be.execHandler = func(_ string, p hc.ExecParams) (hc.ExecResult, error) {
		code := int32(0)
		out := ""
		switch {
		case strings.Contains(p.Line, "HC_SLUG"):
			// The folder listing: one "M<TAB>mtime<TAB>path" line per transcript.
			var b strings.Builder
			for sid, m := range f.mtimes {
				fmt.Fprintf(&b, "M\t%d\t%s\n", m, identityPath(sid))
			}
			out = b.String()
		case strings.Contains(p.Line, "$HOME"):
			out = "/home/dev"
		}
		return hc.ExecResult{Code: &code, Stdout: base64.StdEncoding.EncodeToString([]byte(out))}, nil
	}
	return f
}

// addSession creates a transcript with one assistant line saying `text`.
func (f *identityFixture) addSession(sid string, mtime int64, text string) {
	f.mtimes[sid] = mtime
	f.be.mu.Lock()
	f.be.files["::"+identityPath(sid)] = []string{
		fmt.Sprintf(`{"type":"assistant","uuid":"%s-a","message":{"id":"%s-m","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":%q}]}}`, sid, sid, text),
	}
	f.be.mu.Unlock()
}

func (f *identityFixture) setPidFile(sid string) {
	f.be.mu.Lock()
	defer f.be.mu.Unlock()
	f.pidFile, f.pidSID = true, sid
	f.be.files["::/home/dev/.claude/sessions/4242.json"] = []string{
		fmt.Sprintf(`{"pid":4242,"sessionId":%q,"cwd":"/home/dev/app","startedAt":%d}`, sid, int64(paneCreatedSec)*1000+800),
	}
}

func (f *identityFixture) resolver() *TranscriptResolver {
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	return r
}

func (f *identityFixture) resolve(t *testing.T, r *TranscriptResolver) (ResolvedTranscript, bool) {
	t.Helper()
	at, _ := f.be.FindTerminal(f.key)
	res, err := r.Resolve(context.Background(), f.key, at.Terminal, f.be)
	if err != nil {
		t.Fatal(err)
	}
	return res, res.Path != ""
}

func TestClaudeResolveTwoSessionsSameFolderUsesPidFile(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-mine", paneCreatedSec+60, "mine")
	f.addSession("sess-other", paneCreatedSec+300, "other pane") // newer, another pane in the same folder
	f.setPidFile("sess-mine")
	res, ok := f.resolve(t, f.resolver())
	if !ok || res.Path != identityPath("sess-mine") {
		t.Fatalf("resolved %q (ok=%v), want the pid file's session %q", res.Path, ok, identityPath("sess-mine"))
	}
}

func TestClaudeResolveAmbiguousWithoutPidFile(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-a", paneCreatedSec+60, "a")
	f.addSession("sess-b", paneCreatedSec+300, "b")
	r := f.resolver()
	res, ok := f.resolve(t, r)
	if ok {
		t.Fatalf("resolved %q, want no answer: two transcripts changed since the pane opened", res.Path)
	}
	miss, has := r.Miss(f.key)
	if !has || miss.Kind != MissAmbiguous || miss.Candidates != 2 {
		t.Fatalf("miss = %+v (has=%v), want ambiguous with 2 candidates", miss, has)
	}
}

func TestClaudeResolveSingleNewFileAccepted(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-old", paneCreatedSec-86400, "yesterday") // older than the pane: not this pane's
	f.addSession("sess-new", paneCreatedSec+40, "today")
	res, ok := f.resolve(t, f.resolver())
	if !ok || res.Path != identityPath("sess-new") {
		t.Fatalf("resolved %q (ok=%v), want the only transcript changed since the pane opened", res.Path, ok)
	}
}

func TestClaudeResolveNotStartedWhenOnlyOlderFiles(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-old", paneCreatedSec-86400, "yesterday")
	r := f.resolver()
	if res, ok := f.resolve(t, r); ok {
		t.Fatalf("resolved %q, want no answer: the pane's own session has not started", res.Path)
	}
	if miss, _ := r.Miss(f.key); miss.Kind != MissNotStarted {
		t.Fatalf("miss = %+v, want not-started", miss)
	}
}

func TestClaudeResolveFollowsClearViaPidFile(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-a", paneCreatedSec+60, "before clear")
	f.addSession("sess-other", paneCreatedSec+900, "other pane") // newest file belongs to another pane
	f.setPidFile("sess-a")
	r := f.resolver()
	if res, ok := f.resolve(t, r); !ok || res.Path != identityPath("sess-a") {
		t.Fatalf("first resolve %q", res.Path)
	}
	// /clear in this pane: same pid, new session id.
	f.addSession("sess-c", paneCreatedSec+600, "after clear")
	f.setPidFile("sess-c")
	at, _ := f.be.FindTerminal(f.key)
	res, err := r.ResolveLatestForStale(context.Background(), f.key, at.Terminal, f.be)
	if err != nil || res.Path != identityPath("sess-c") {
		t.Fatalf("after /clear resolved %q (err=%v), want %q", res.Path, err, identityPath("sess-c"))
	}
}

func TestResolveLatestForStaleNeverHopsToOtherPane(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-mine", paneCreatedSec+60, "mine")
	ctrl := NewChatSessionController(nil, f.key, f.be, f.resolver(), func() string { return "" })
	defer ctrl.Close()
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !itemsContain(ctrl.Items(), "mine") {
		t.Fatalf("first open did not show this pane's session: %+v", ctrl.Items())
	}
	// Another pane in the same folder starts writing a newer transcript.
	f.addSession("sess-other", paneCreatedSec+500, "other pane")
	ctrl.recheckLatestPathIfChanged(context.Background())
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if itemsContain(ctrl.Items(), "other pane") {
		t.Fatal("chat hopped to another pane's transcript")
	}
}

// otherHarnessFixture runs `agent` in pane t2 (opened at paneCreatedSec) and answers
// the resolver's folder listing with one "M<TAB>mtime<TAB>path" line per file
// (Pi/OMP's script uses "D" for the same thing).
func otherHarnessFixture(agent string, listTag string, files map[string]int64) (*fakeTranscriptBackend, TermKey) {
	key := TermKey{InstanceID: "vps", Addr: "t2"}
	be := &fakeTranscriptBackend{
		terms: map[TermKey]AggregatedTerminal{
			key: {Key: key, Terminal: hc.Terminal{
				Address:    "t2",
				Cwd:        "/home/dev/app",
				State:      "live",
				CreatedMS:  uint64(paneCreatedSec) * 1000,
				Foreground: &hc.Foreground{PID: 5151, Name: agent, Cwd: "/home/dev/app", Argv: []string{agent}},
				Status:     &hc.Status{App: agent, State: "done"},
			}},
		},
		files: map[string][]string{},
	}
	be.execHandler = func(_ string, p hc.ExecParams) (hc.ExecResult, error) {
		code := int32(0)
		var b strings.Builder
		if !strings.Contains(p.Line, "$HOME") || strings.Contains(p.Line, "printf %s") {
			// home lookup
			b.WriteString("/home/dev")
		} else {
			for path, m := range files {
				fmt.Fprintf(&b, "%s\t%d\t%s\n", listTag, m, path)
			}
		}
		return hc.ExecResult{Code: &code, Stdout: base64.StdEncoding.EncodeToString([]byte(b.String()))}, nil
	}
	return be, key
}

func resolveOther(t *testing.T, be *fakeTranscriptBackend, key TermKey) (ResolvedTranscript, bool, ResolveMiss) {
	t.Helper()
	r := NewTranscriptResolver()
	r.SetHome("vps", "", "/home/dev")
	at, _ := be.FindTerminal(key)
	res, err := r.Resolve(context.Background(), key, at.Terminal, be)
	if err != nil {
		t.Fatal(err)
	}
	miss, _ := r.Miss(key)
	return res, res.Path != "", miss
}

func TestCodexResolveAmbiguousTwoSessionsSameCwd(t *testing.T) {
	be, key := otherHarnessFixture("codex", "M", map[string]int64{
		"/home/dev/.codex/sessions/2026/12/01/rollout-a.jsonl": paneCreatedSec + 30,
		"/home/dev/.codex/sessions/2026/12/01/rollout-b.jsonl": paneCreatedSec + 90,
	})
	res, ok, miss := resolveOther(t, be, key)
	if ok || miss.Kind != MissAmbiguous || miss.Candidates != 2 {
		t.Fatalf("resolved %q ok=%v miss=%+v, want ambiguous between 2", res.Path, ok, miss)
	}
}

func TestCodexResolveSingleCandidate(t *testing.T) {
	be, key := otherHarnessFixture("codex", "M", map[string]int64{
		"/home/dev/.codex/sessions/2026/11/30/rollout-old.jsonl": paneCreatedSec - 3600,
		"/home/dev/.codex/sessions/2026/12/01/rollout-new.jsonl": paneCreatedSec + 30,
	})
	res, ok, _ := resolveOther(t, be, key)
	if !ok || res.Path != "/home/dev/.codex/sessions/2026/12/01/rollout-new.jsonl" {
		t.Fatalf("resolved %q ok=%v, want the only rollout changed since the pane opened", res.Path, ok)
	}
}

func TestAntigravityResolveAmbiguous(t *testing.T) {
	be, key := otherHarnessFixture("antigravity", "M", map[string]int64{
		"/home/dev/.gemini/antigravity-cli/brain/c1/.system_generated/logs/transcript.jsonl": paneCreatedSec + 20,
		"/home/dev/.gemini/antigravity-cli/brain/c2/.system_generated/logs/transcript.jsonl": paneCreatedSec + 40,
	})
	res, ok, miss := resolveOther(t, be, key)
	if ok || miss.Kind != MissAmbiguous {
		t.Fatalf("resolved %q ok=%v miss=%+v, want ambiguous", res.Path, ok, miss)
	}
}

func TestPiResolveUnlabeledAmbiguous(t *testing.T) {
	be, key := otherHarnessFixture("pi", "D", map[string]int64{
		"/home/dev/.pi/agent/sessions/--home-dev-app--/2026-12-01_a.jsonl": paneCreatedSec + 20,
		"/home/dev/.pi/agent/sessions/--home-dev-app--/2026-12-01_b.jsonl": paneCreatedSec + 40,
	})
	res, ok, miss := resolveOther(t, be, key)
	if ok || miss.Kind != MissAmbiguous {
		t.Fatalf("resolved %q ok=%v miss=%+v, want ambiguous", res.Path, ok, miss)
	}
}

func TestPiResolveUnlabeledSingleFresh(t *testing.T) {
	be, key := otherHarnessFixture("pi", "D", map[string]int64{
		"/home/dev/.pi/agent/sessions/--home-dev-app--/2026-11-30_old.jsonl": paneCreatedSec - 7200,
		"/home/dev/.pi/agent/sessions/--home-dev-app--/2026-12-01_new.jsonl": paneCreatedSec + 40,
	})
	res, ok, _ := resolveOther(t, be, key)
	if !ok || !strings.HasSuffix(res.Path, "2026-12-01_new.jsonl") {
		t.Fatalf("resolved %q ok=%v, want the only session changed since the pane opened", res.Path, ok)
	}
}

// A long-lived pane ran codex once, quit, and runs it again: both rollouts were written after
// the pane opened, but only one since the current codex process started.
func TestCodexResolveRestartedInLongLivedPane(t *testing.T) {
	be, key := otherHarnessFixture("codex", "M", map[string]int64{
		"/home/dev/.codex/sessions/2026/12/01/rollout-first-run.jsonl": paneCreatedSec + 100,
		"/home/dev/.codex/sessions/2026/12/01/rollout-second-run.jsonl": paneCreatedSec + 4000,
	})
	inner := be.execHandler
	be.execHandler = func(id string, p hc.ExecParams) (hc.ExecResult, error) {
		res, err := inner(id, p)
		if p.Env["HC_PID"] == "5151" {
			// The host says: now is pane+4100s, and codex (pid 5151) has run for 10 minutes.
			out, _ := base64.StdEncoding.DecodeString(res.Stdout)
			out = append(out, []byte(fmt.Sprintf("T\t%d\t10:00\n", paneCreatedSec+4100))...)
			res.Stdout = base64.StdEncoding.EncodeToString(out)
		}
		return res, err
	}
	res, ok, miss := resolveOther(t, be, key)
	if !ok || !strings.HasSuffix(res.Path, "rollout-second-run.jsonl") {
		t.Fatalf("resolved %q ok=%v miss=%+v, want the rollout of the codex that runs now", res.Path, ok, miss)
	}
}

func TestParseProcessElapsed(t *testing.T) {
	cases := map[string]int64{"10:00": 600, "01:02:03": 3723, "2-00:00:05": 172805, "59": 59}
	for in, want := range cases {
		if got, ok := parseElapsed(in); !ok || got != want {
			t.Errorf("parseElapsed(%q) = %d,%v want %d", in, got, ok, want)
		}
	}
	if _, ok := parseElapsed("garbage"); ok {
		t.Error("garbage must not parse")
	}
}
