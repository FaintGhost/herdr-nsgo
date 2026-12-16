package main

import (
	"encoding/base64"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSplitPathInput(t *testing.T) {
	cases := []struct{ in, dir, base string }{
		{"", "~/", ""},
		{"~", "~/", ""},
		{"~/", "~/", ""},
		{"~/wo", "~/", "wo"},
		{"~/work/", "~/work/", ""},
		{"/", "/", ""},
		{"/Us", "/", "Us"},
		{"/Users/me/pro", "/Users/me/", "pro"},
		{"proj", "~/", "proj"},
		{"a/b", "~/a/", "b"},
	}
	for _, c := range cases {
		dir, base := splitPathInput(c.in)
		if dir != c.dir || base != c.base {
			t.Errorf("splitPathInput(%q) = (%q,%q), want (%q,%q)", c.in, dir, base, c.dir, c.base)
		}
	}
}

func TestMatchDirEntries(t *testing.T) {
	entries := []string{".config", "Documents", "docs", "dotfiles", "Work", "workspace"}
	if got := matchDirEntries(entries, ""); !slices.Equal(got, []string{"Documents", "docs", "dotfiles", "Work", "workspace"}) {
		t.Fatalf("empty prefix should hide dotdirs: %v", got)
	}
	if got := matchDirEntries(entries, "."); !slices.Equal(got, []string{".config"}) {
		t.Fatalf("dot prefix should show dotdirs: %v", got)
	}
	// Exact-case matches come first, then case-insensitive ones.
	if got := matchDirEntries(entries, "wo"); !slices.Equal(got, []string{"workspace", "Work"}) {
		t.Fatalf("case ordering: %v", got)
	}
	if got := matchDirEntries(entries, "Do"); !slices.Equal(got, []string{"Documents", "docs", "dotfiles"}) {
		t.Fatalf("case ordering: %v", got)
	}
}

func TestParseDirListing(t *testing.T) {
	home, entries := parseDirListing("/Users/me\nwork\n.config\n\n")
	if home != "/Users/me" || !slices.Equal(entries, []string{"work", ".config"}) {
		t.Fatalf("got %q %v", home, entries)
	}
}

func TestCollapseHome(t *testing.T) {
	if got := collapseHome("/Users/me/work", "/Users/me"); got != "~/work" {
		t.Fatal(got)
	}
	if got := collapseHome("/Users/me", "/Users/me"); got != "~" {
		t.Fatal(got)
	}
	if got := collapseHome("/Users/meow", "/Users/me"); got != "/Users/meow" {
		t.Fatal(got)
	}
	if got := collapseHome("/x", ""); got != "/x" {
		t.Fatal(got)
	}
}

func TestExpandHome(t *testing.T) {
	cases := map[string]string{
		"~":        "/Users/me",
		"~/":       "/Users/me",
		"~/work/":  "/Users/me/work",
		"/tmp/":    "/tmp",
		"/":        "/",
		"rel/dir/": "rel/dir",
		"":         "",
	}
	for in, want := range cases {
		if got := expandHome(in, "/Users/me"); got != want {
			t.Errorf("expandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRecentCwds(t *testing.T) {
	terms := []hc.Terminal{
		{Address: "t1", Cwd: "/Users/me/a", CreatedMS: 1},
		{Address: "t2", Cwd: "/Users/me/b", CreatedMS: 3},
		{Address: "t3", Cwd: "/Users/me/a", CreatedMS: 5},
		{Address: "peer/t4", Cwd: "/srv/x", CreatedMS: 9},
		{Address: "t5", Cwd: "", CreatedMS: 10},
	}
	if got := recentCwds(terms, ""); !slices.Equal(got, []string{"/Users/me/a", "/Users/me/b"}) {
		t.Fatalf("local: %v", got)
	}
	if got := recentCwds(terms, "peer"); !slices.Equal(got, []string{"/srv/x"}) {
		t.Fatalf("peer: %v", got)
	}
}

func TestNewSessionRunParamsShellUsesHostDefaultShell(t *testing.T) {
	p := newSessionRunParams("shell", "/w", "n", "", "")
	if len(p.Argv) != 0 || p.Line != "" {
		t.Fatalf("plain shell must omit argv/line so herdr-core starts the machine's own login shell, got %+v", p)
	}
	if p.Cwd != "/w" || p.Name != "n" {
		t.Fatalf("got %+v", p)
	}
	p = newSessionRunParams("shell", "", "", "make test", "peer")
	if p.Line != "make test" || len(p.Argv) != 0 || p.On != "peer" {
		t.Fatalf("got %+v", p)
	}
	p = newSessionRunParams("claude", "", "", "fix it", "")
	if !slices.Equal(p.Argv, []string{"claude", "fix it"}) {
		t.Fatalf("got %+v", p)
	}
}

func TestNewSessionCwdSuggestions(t *testing.T) {
	var calls atomic.Int32
	b := &fakeTranscriptBackend{execHandler: func(_ string, p hc.ExecParams) (hc.ExecResult, error) {
		calls.Add(1)
		out := "/Users/me\n"
		switch p.Env["HC_DIR"] {
		case "~/":
			out += "workspace\nDocuments\n.config\n"
		case "~/workspace/":
			out += "herdr\nnsgo\n"
		}
		return hc.ExecResult{Code: new(int32(0)), Stdout: base64.StdEncoding.EncodeToString([]byte(out))}, nil
	}}
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		app, node := testSeededApp(cx)
		app.SetTranscriptBackend(b)
		return node
	}, nsgotest.Size(390, 844))
	wait := func(selector string) {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
			h.Settle()
			if len(h.Query(selector)) > 0 {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		h.Find(selector)
	}
	h.Press("id:fab-new-session")
	h.Type("id:new-session-cwd", "~/wo")
	wait("id:cwd-suggest-~/workspace/")
	if len(h.Query("id:cwd-suggest-~/Documents/")) != 0 {
		t.Fatal("non-matching entry shown")
	}
	h.Press("id:cwd-suggest-~/workspace/")
	wait("id:cwd-suggest-~/workspace/herdr/")
	wait("id:cwd-suggest-~/workspace/nsgo/")
	if n := calls.Load(); n != 2 {
		t.Fatalf("expected one listing per directory, got %d exec calls", n)
	}
}

func TestNarrowCwdSuggestions(t *testing.T) {
	rows := []cwdSuggestion{{Value: "~/workspace/"}, {Value: "~/Documents/"}, {Value: "/srv/api/", Recent: true}}
	got := func(in string) []string {
		var out []string
		for _, r := range narrowCwdSuggestions(rows, in) {
			out = append(out, r.Value)
		}
		return out
	}
	if g := got("~/wo"); !slices.Equal(g, []string{"~/workspace/"}) {
		t.Fatalf("~/wo: %v", g)
	}
	if g := got("doc"); !slices.Equal(g, []string{"~/Documents/"}) {
		t.Fatalf("doc: %v", g)
	}
	if g := got(""); len(g) != 3 {
		t.Fatalf("empty input keeps all: %v", g)
	}
	if g := got("~/workspace/"); len(g) != 0 {
		t.Fatalf("an exact match is not a suggestion: %v", g)
	}
}
