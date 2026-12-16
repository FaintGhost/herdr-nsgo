package main

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"

	"github.com/herdr/herdr-nsgo/hc"
)

// listDirsScript prints the remote $HOME on its first line, then the names of the subdirectories of
// $HC_DIR ("~" expanded), one per line. The directory comes in through the environment, never through
// the script text, so a typed path can't inject shell syntax. Exit 3 means the directory isn't there.
const listDirsScript = `d=$HC_DIR
case $d in "~"|"~/"*) d=$HOME${d#"~"};; esac
printf '%s\n' "$HOME"
cd -- "${d:-/}" 2>/dev/null || exit 3
for e in * .*; do
  case $e in .|..) continue;; esac
  [ -d "$e" ] && printf '%s\n' "$e"
done | head -n 500`

// maxCwdSuggestions caps the rows shown under the working-directory field.
const maxCwdSuggestions = 6

// cwdSuggestion is one row under the working-directory field. Value ends with "/" so picking it
// lists that directory's children next.
type cwdSuggestion struct {
	Value  string
	Recent bool // a directory an existing terminal on that machine runs in
}

// splitPathInput splits a typed working directory into the directory to list and the name prefix to
// match there. Relative input is read under the home directory, matching where herdr-core starts a
// terminal on another machine when no cwd is given.
func splitPathInput(s string) (dir, base string) {
	s = strings.TrimSpace(s)
	if s == "" || s == "~" {
		return "~/", ""
	}
	if !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "~/") {
		s = "~/" + s
	}
	i := strings.LastIndex(s, "/")
	return s[:i+1], s[i+1:]
}

// matchDirEntries returns entries starting with prefix: exact-case matches first, then the
// case-insensitive ones, each in listing order. Hidden directories show only once a "." is typed.
func matchDirEntries(entries []string, prefix string) []string {
	var exact, loose []string
	lp := strings.ToLower(prefix)
	for _, e := range entries {
		if strings.HasPrefix(e, ".") && !strings.HasPrefix(prefix, ".") {
			continue
		}
		switch {
		case strings.HasPrefix(e, prefix):
			exact = append(exact, e)
		case strings.HasPrefix(strings.ToLower(e), lp):
			loose = append(loose, e)
		}
	}
	return append(exact, loose...)
}

// parseDirListing splits listDirsScript's output into the home directory and the entries.
func parseDirListing(out string) (home string, entries []string) {
	lines := strings.Split(out, "\n")
	home = strings.TrimRight(strings.TrimSpace(lines[0]), "/")
	for _, l := range lines[1:] {
		if l = strings.TrimRight(l, "\r"); l != "" {
			entries = append(entries, l)
		}
	}
	return home, entries
}

// collapseHome writes p under home as "~/...".
func collapseHome(p, home string) string {
	if home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+"/"); ok {
		return "~/" + rest
	}
	return p
}

// expandHome turns a typed working directory into the path sent to terminal.run: "~" becomes home
// and a trailing "/" is dropped.
func expandHome(p, home string) string {
	p = strings.TrimSpace(p)
	if home != "" {
		if p == "~" || p == "~/" {
			return home
		}
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			p = home + "/" + rest
		}
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	return p
}

// recentCwds lists the working directories of terminals on machine on ("" = the instance itself),
// newest terminal first, without repeats.
func recentCwds(terms []hc.Terminal, on string) []string {
	rows := make([]hc.Terminal, 0, len(terms))
	for _, t := range terms {
		if m, _ := hc.SplitMachineAddr(t.Address); m == on && strings.TrimSpace(t.Cwd) != "" {
			rows = append(rows, t)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CreatedMS > rows[j].CreatedMS })
	var out []string
	seen := map[string]bool{}
	for _, t := range rows {
		if !seen[t.Cwd] {
			seen[t.Cwd] = true
			out = append(out, t.Cwd)
		}
	}
	return out
}

// cwdCompleter lists remote directories through machine.exec, once per directory for the life of
// the New Session sheet.
type cwdCompleter struct {
	backend TranscriptBackend

	mu       sync.Mutex
	listings map[string][]string
	homes    map[string]string
	inflight map[string]chan struct{}
}

func newCwdCompleter(backend TranscriptBackend) *cwdCompleter {
	return &cwdCompleter{
		backend:  backend,
		listings: map[string][]string{},
		homes:    map[string]string{},
		inflight: map[string]chan struct{}{},
	}
}

var errNoBackend = errors.New("no backend")

// list returns the subdirectory names of dir on the instance (or its machine on).
func (c *cwdCompleter) list(ctx context.Context, inst, on, dir string) ([]string, error) {
	key := inst + "\x00" + on + "\x00" + dir
	for {
		c.mu.Lock()
		if entries, ok := c.listings[key]; ok {
			c.mu.Unlock()
			return entries, nil
		}
		wait, busy := c.inflight[key]
		if !busy {
			wait = make(chan struct{})
			c.inflight[key] = wait
		}
		c.mu.Unlock()
		if !busy {
			break
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer func() {
		c.mu.Lock()
		close(c.inflight[key])
		delete(c.inflight, key)
		c.mu.Unlock()
	}()
	if c.backend == nil {
		return nil, errNoBackend
	}
	res, err := c.backend.MachineExec(ctx, inst, hc.ExecParams{
		Line:    listDirsScript,
		On:      on,
		Env:     map[string]string{"HC_DIR": dir},
		Timeout: 4,
	})
	if err != nil {
		return nil, err
	}
	home, entries := parseDirListing(res.StdoutText())
	if res.Code != nil && *res.Code != 0 {
		entries = nil // missing directory: remember it has nothing to offer
	}
	c.mu.Lock()
	c.listings[key] = entries
	if home != "" {
		c.homes[inst+"\x00"+on] = home
	}
	c.mu.Unlock()
	return entries, nil
}

// home returns the remote home directory, listing "~/" to learn it when not yet known.
func (c *cwdCompleter) home(ctx context.Context, inst, on string) string {
	c.mu.Lock()
	h := c.homes[inst+"\x00"+on]
	c.mu.Unlock()
	if h != "" {
		return h
	}
	_, _ = c.list(ctx, inst, on, "~/")
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.homes[inst+"\x00"+on]
}

// suggest returns the rows for typed input: matching recent directories, then matching
// subdirectories of the directory being typed.
func (c *cwdCompleter) suggest(ctx context.Context, inst, on, input string, recent []string) []cwdSuggestion {
	dir, base := splitPathInput(input)
	entries, err := c.list(ctx, inst, on, dir)
	if err != nil {
		return nil
	}
	home := c.home(ctx, inst, on)
	typed := strings.TrimSpace(input)
	var out []cwdSuggestion
	seen := map[string]bool{}
	add := func(v string, rec bool) {
		if len(out) >= maxCwdSuggestions || seen[v] || v == typed {
			return
		}
		seen[v] = true
		out = append(out, cwdSuggestion{Value: v, Recent: rec})
	}
	lt := strings.ToLower(typed)
	for _, r := range recent {
		v := collapseHome(r, home)
		if v != "~" && v != "/" {
			v += "/"
		}
		if strings.HasPrefix(strings.ToLower(v), lt) && len(out) < 3 {
			add(v, true)
		}
	}
	for _, e := range matchDirEntries(entries, base) {
		add(dir+e+"/", false)
	}
	return out
}

// narrowCwdSuggestions keeps the suggestions that still extend input, as suggest would list them.
func narrowCwdSuggestions(rows []cwdSuggestion, input string) []cwdSuggestion {
	typed := strings.ToLower(strings.TrimSpace(input))
	if typed == "" || typed == "~" {
		return rows
	}
	if !strings.HasPrefix(typed, "/") && !strings.HasPrefix(typed, "~/") {
		typed = "~/" + typed // as splitPathInput reads it
	}
	var out []cwdSuggestion
	for _, r := range rows {
		v := strings.ToLower(r.Value)
		if v != typed && strings.HasPrefix(v, typed) {
			out = append(out, r)
		}
	}
	return out
}
