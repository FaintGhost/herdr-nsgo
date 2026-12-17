package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
)

// hcFileRead is what hc's file.read answers for lines first..last of raw: each line with its own
// newline, and a last line without one counted as a line.
func hcFileRead(raw string, first int) hc.FileReadResult {
	var lines []string
	for rest := raw; rest != ""; {
		i := strings.IndexByte(rest, '\n')
		if i < 0 {
			lines = append(lines, rest)
			break
		}
		lines = append(lines, rest[:i+1])
		rest = rest[i+1:]
	}
	return hc.FileReadResult{Text: strings.Join(lines[first-1:], ""), First: first, Last: len(lines), Lines: len(lines)}
}

// claudeHome lays out a Claude session for pid 4242 under a fresh home, the way Claude Code does.
func claudeHome(t *testing.T, cwd, transcript string) (home, path string) {
	t.Helper()
	home = t.TempDir()
	sessions := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"sessionId": "sess-1", "cwd": cwd, "pid": 4242})
	if err := os.WriteFile(filepath.Join(sessions, "4242.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	path = fmt.Sprintf("%s/.claude/projects/%s/sess-1.jsonl", home, claudeProjectSlug(cwd))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	return home, path
}

// countingBackend counts the round trips a resolve and a first read cost.
type countingBackend struct {
	*localShellExecBackend
	reads, execs atomic.Int32
	noPython     bool
}

func (c *countingBackend) FileRead(ctx context.Context, id string, p hc.FileReadParams) (hc.FileReadResult, error) {
	c.reads.Add(1)
	raw, err := os.ReadFile(p.Path)
	if err != nil {
		e := &hc.RPCError{Message: "not_found"}
		e.Data.Kind = "not_found"
		return hc.FileReadResult{}, e
	}
	full := hcFileRead(string(raw), 1)
	if p.Offset > full.Lines {
		e := &hc.RPCError{Message: "offset past the end"}
		e.Data.Kind = "invalid_params"
		return hc.FileReadResult{}, e
	}
	w := hcFileRead(string(raw), max(1, p.Offset))
	if p.Limit > 0 && w.First+p.Limit-1 < w.Last {
		w = hcFileRead(strings.Join(strings.SplitAfter(string(raw), "\n")[:w.First+p.Limit-1], ""), w.First)
		w.Lines = full.Lines
	}
	return w, nil
}

func (c *countingBackend) MachineExec(ctx context.Context, id string, p hc.ExecParams) (hc.ExecResult, error) {
	c.execs.Add(1)
	if c.noPython && strings.Contains(p.Line, "python3") {
		code := int32(127)
		return hc.ExecResult{Code: &code}, nil
	}
	return c.localShellExecBackend.MachineExec(ctx, id, p)
}

func claudeTerm(cwd string) hc.Terminal {
	return hc.Terminal{Address: "t1", Cwd: cwd, Argv: []string{"claude"}, Foreground: &hc.Foreground{PID: 4242, Name: "claude", Cwd: cwd}}
}

// The far side's script hands back exactly the window file.read would, whatever the file's end looks like.
func TestClaudeOpenScriptMatchesFileRead(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not here")
	}
	var long strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&long, `{"type":"user","n":%d,"message":{"role":"user","content":"第 %d 个"}}`+"\n", i, i)
	}
	for _, tc := range []struct{ name, cwd, text string }{
		{"long", "/repo", long.String()},
		{"half-written last line", "/repo", long.String() + `{"type":"assist`},
		{"shorter than a window", "/repo", "{\"a\":1}\n{\"b\":2}\n"},
		{"one line without newline", "/repo", "{\"a\":1}"},
		{"blank and CRLF lines", "/repo", "{\"a\":1}\r\n\n{\"b\":2}\n"},
		{"empty", "/repo", ""},
		{"folder with spaces and CJK", "/Users/dev/我的 项目.v2", long.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, path := claudeHome(t, tc.cwd, tc.text)
			b := &countingBackend{localShellExecBackend: &localShellExecBackend{home: home}}
			res, ran := NewTranscriptResolver().claudeFastOpen(context.Background(), b, "mac", "", []uint32{4242}, claudeTerm(tc.cwd), true)
			if !ran {
				t.Fatal("the script did not run")
			}
			if res.home != home || res.path != path {
				t.Fatalf("found home %q path %q, want %q %q", res.home, res.path, home, path)
			}
			want := hcFileRead(tc.text, 1)
			if res.total != want.Lines {
				t.Fatalf("counted %d lines, file.read counts %d", res.total, want.Lines)
			}
			if want.Lines == 0 {
				if res.tail != nil {
					t.Fatal("an empty transcript came with lines")
				}
				return
			}
			w := hcFileRead(tc.text, max(1, want.Lines-chatInitialTailLines+1))
			if res.tail == nil || *res.tail != w {
				t.Fatalf("window = %+v\nwant %+v", res.tail, w)
			}
		})
	}
}

// A Claude chat's first open costs one round trip: the far side finds the transcript and sends its
// last lines together, and the chat shows them without reading again.
func TestClaudeFirstOpenIsOneRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not here")
	}
	var text strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&text, `{"type":"user","uuid":"u%d","message":{"role":"user","content":"问题 %d"}}`+"\n", i, i)
		fmt.Fprintf(&text, `{"type":"assistant","uuid":"a%d","message":{"id":"m%d","role":"assistant","content":[{"type":"text","text":"回答 %d"}]}}`+"\n", i, i, i)
	}
	home, path := claudeHome(t, "/repo", text.String())
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	b := &countingBackend{localShellExecBackend: &localShellExecBackend{home: home, term: claudeTerm("/repo")}}
	got, ok := PrefetchTranscript(context.Background(), key, claudeTerm("/repo"), b, NewTranscriptResolver(), nil)
	if !ok || got.ResolvedPath != path {
		t.Fatalf("prefetch found %q (ok=%v), want %q", got.ResolvedPath, ok, path)
	}
	if n := len(got.ParsedItems); n == 0 || !strings.Contains(fmt.Sprint(got.ParsedItems[n-1]), "回答 40") {
		t.Fatalf("the newest turn is not shown: %d items", n)
	}
	if r, e := b.reads.Load(), b.execs.Load(); r != 0 || e != 1 {
		t.Errorf("a first open cost %d reads and %d execs, want one exec and nothing else", r, e)
	}

	// Without Python on the far side, the chat still opens the old way.
	b2 := &countingBackend{localShellExecBackend: &localShellExecBackend{home: home, term: claudeTerm("/repo")}, noPython: true}
	got2, ok := PrefetchTranscript(context.Background(), key, claudeTerm("/repo"), b2, NewTranscriptResolver(), nil)
	if !ok || got2.ResolvedPath != path || len(got2.ParsedItems) != len(got.ParsedItems) {
		t.Fatalf("without Python the chat opened %q with %d items (ok=%v), want %q with %d", got2.ResolvedPath, len(got2.ParsedItems), ok, path, len(got.ParsedItems))
	}
}

// A path the resolver remembers never brings back the lines it read with it: they are only for
// the open that found them.
func TestResolverDoesNotCacheTail(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not here")
	}
	home, _ := claudeHome(t, "/repo", "{\"a\":1}\n")
	b := &countingBackend{localShellExecBackend: &localShellExecBackend{home: home}}
	r := NewTranscriptResolver()
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	first, _ := r.Resolve(context.Background(), key, claudeTerm("/repo"), b)
	again, _ := r.Resolve(context.Background(), key, claudeTerm("/repo"), b)
	if first.Tail == nil {
		t.Fatal("the first resolve read no lines")
	}
	if again.Tail != nil {
		t.Error("a remembered path came back with old lines")
	}
}

// emulateClaudeOpen answers claudeOpenScript from a fake's files, each line ending in a newline,
// so fake backends take the same first-open path a real machine does.
func emulateClaudeOpen(home string, env map[string]string, file func(path string) ([]string, bool)) []byte {
	var out strings.Builder
	out.WriteString("H\t" + home + "\n")
	want, _ := strconv.Atoi(env["HC_WANT"])
	for _, pid := range strings.Fields(env["HC_PIDS"]) {
		meta, ok := file(home + "/.claude/sessions/" + pid + ".json")
		if !ok || len(meta) == 0 {
			continue
		}
		var m struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
		}
		if json.Unmarshal([]byte(strings.Join(meta, "\n")), &m) != nil || m.SessionID == "" {
			continue
		}
		cwd := strings.TrimSpace(m.Cwd)
		if cwd == "" {
			cwd = strings.TrimSpace(env["HC_CWD"])
		}
		path := home + "/.claude/projects/" + claudeProjectSlug(cwd) + "/" + m.SessionID + ".jsonl"
		lines, ok := file(path)
		if !ok {
			continue
		}
		total := len(lines)
		if want <= 0 {
			fmt.Fprintf(&out, "P\t%s\t%d\t1\t-1\n", path, total)
			break
		}
		first := max(1, total-want+1)
		data := ""
		if total > 0 {
			data = strings.Join(lines[first-1:], "\n") + "\n"
		}
		fmt.Fprintf(&out, "P\t%s\t%d\t%d\t%d\n%s", path, total, first, len(data), data)
		break
	}
	return []byte(out.String())
}
