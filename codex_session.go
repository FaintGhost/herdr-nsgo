package main

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/herdr/herdr-nsgo/hc"
)

// SessionChoice is one transcript the user can pick for a pane the resolver could not tell apart.
type SessionChoice struct {
	Path    string
	Format  TranscriptFormat
	Label   string // the thread's name, or the start of the first thing the user typed
	Written time.Time
}

// codexRollout is one Codex rollout in the pane's folder, with what the listing script found in it.
type codexRollout struct {
	sessionFile
	sub   bool   // a sub-agent wrote it: never a pane's own conversation
	first string // the start of the first thing the user typed
	name  string // the thread's name in session_index.jsonl
}

// parseCodexListing reads codexSessionScript's output: the certain path ("S"), or the candidates
// ("M") with what the script found in each ("X", "F", "N").
func parseCodexListing(out string) (certain string, rolls []codexRollout) {
	byPath := map[string]int{}
	var extras [][]string
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimRight(line, "\r"), "\t", 3)
		switch {
		case len(parts) == 2 && parts[0] == "S" && parts[1] != "":
			if certain == "" {
				certain = parts[1]
			}
		case len(parts) == 3 && parts[0] == "M" && parts[2] != "":
			if _, seen := byPath[parts[2]]; seen {
				continue
			}
			secs, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
			if err != nil {
				continue
			}
			byPath[parts[2]] = len(rolls)
			rolls = append(rolls, codexRollout{sessionFile: sessionFile{path: parts[2], written: time.Unix(secs, 0)}})
		case len(parts) >= 2 && (parts[0] == "X" || parts[0] == "F" || parts[0] == "N"):
			extras = append(extras, parts)
		}
	}
	for _, parts := range extras {
		i, ok := byPath[parts[1]]
		if !ok {
			continue
		}
		switch parts[0] {
		case "X":
			rolls[i].sub = true
		case "F":
			if len(parts) == 3 {
				rolls[i].first = unescapeJSONFragment(parts[2])
			}
		case "N":
			if len(parts) == 3 {
				var idx struct {
					Name string `json:"thread_name"`
				}
				if json.Unmarshal([]byte(parts[2]), &idx) == nil {
					rolls[i].name = strings.TrimSpace(idx.Name)
				}
			}
		}
	}
	return certain, rolls
}

// unescapeJSONFragment decodes the escapes in the start of a JSON string value that may have been cut
// anywhere, even inside an escape.
func unescapeJSONFragment(s string) string {
	for cut := 0; cut <= 6 && cut <= len(s); cut++ {
		var out string
		if json.Unmarshal([]byte(`"`+s[:len(s)-cut]+`"`), &out) == nil {
			return strings.TrimSpace(out)
		}
	}
	return strings.TrimSpace(s)
}

// pickCodexRollout chooses the rollout for one pane among the Codex rollouts in its folder, and says
// whether the choice is sure enough for other panes to leave that rollout alone.
//
// Sub-agent rollouts are never candidates. The pane's title comes first: Codex puts the thread's name
// there, also for a thread it resumed, whose rollout may not have been written since the pane opened.
// One rollout named like the title is the answer, even when another pane's guess holds it. Without
// that, only rollouts no other pane is sure of, written since the pane opened (or its Codex started),
// count; one of them is the answer unless it is named after another thread than the title says. The
// screen, which shows what was typed after "›", may then tell several apart. When nothing can, the miss
// lists the candidates so the user can pick one.
func pickCodexRollout(rolls []codexRollout, createdMS uint64, procStart time.Time, claimed map[string]bool, title string, screen func() string) (string, bool, ResolveMiss) {
	var pool []codexRollout
	for _, c := range rolls {
		if !c.sub {
			pool = append(pool, c)
		}
	}
	if len(pool) == 0 {
		return "", false, ResolveMiss{Kind: MissNotStarted}
	}
	topic := codexTitleTopic(title)
	var named []codexRollout
	if topic != "" {
		var byName, byFirst []codexRollout
		for _, c := range pool {
			switch {
			case topicMatches(topic, c.name):
				byName = append(byName, c)
			case c.name == "" && topicMatches(topic, c.first):
				byFirst = append(byFirst, c)
			}
		}
		named = append(byName, byFirst...)
		if len(named) == 1 {
			return named[0].path, true, ResolveMiss{}
		}
	}

	cands := named
	if len(cands) == 0 {
		for _, c := range pool {
			if !claimed[c.path] {
				cands = append(cands, c)
			}
		}
	}
	fresh := cands
	if createdMS != 0 || !procStart.IsZero() {
		ref := time.UnixMilli(int64(createdMS))
		if procStart.After(ref) {
			ref = procStart
		}
		since := ref.Add(-2 * time.Second) // mtime has whole-second precision
		fresh = nil
		for _, c := range cands {
			if !c.written.Before(since) {
				fresh = append(fresh, c)
			}
		}
	}
	if len(named) > 1 && len(fresh) == 0 {
		fresh = named
	}
	switch {
	case len(fresh) == 0 && topic == "":
		return "", false, ResolveMiss{Kind: MissNotStarted}
	case len(fresh) == 1 && (topic == "" || len(named) > 0 || fresh[0].name == ""):
		return fresh[0].path, false, ResolveMiss{}
	}

	if screen != nil && len(fresh) > 1 {
		if text := normSpace(screen()); text != "" {
			var hits []codexRollout
			for _, c := range fresh {
				if snip := snippetRunes(normSpace(c.first), 40); utf8.RuneCountInString(snip) >= 4 && strings.Contains(text, "› "+snip) {
					hits = append(hits, c)
				}
			}
			if len(hits) == 1 {
				return hits[0].path, false, ResolveMiss{}
			}
		}
	}
	offer := fresh
	if len(offer) < 2 {
		// The title names a thread no fresh rollout is: offer every thread in the folder.
		offer = pool
	}
	return "", false, ResolveMiss{Kind: MissAmbiguous, Candidates: len(offer), Choices: codexChoices(offer)}
}

// codexMaxChoices bounds the picker: the newest threads are the likely ones.
const codexMaxChoices = 8

func codexChoices(rolls []codexRollout) []SessionChoice {
	out := make([]SessionChoice, 0, len(rolls))
	for _, c := range rolls {
		label := c.name
		if label == "" {
			label = c.first
		}
		out = append(out, SessionChoice{Path: c.path, Format: FormatCodex, Label: snippetRunes(normSpace(label), 80), Written: c.written})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Written.After(out[j].Written) })
	if len(out) > codexMaxChoices {
		out = out[:codexMaxChoices]
	}
	return out
}

// stableTitle drops the spinner and status marks agents put in front of a terminal title, so a
// title that only changes its spinner frame stays the same title.
func stableTitle(t string) string {
	return strings.TrimSpace(strings.TrimLeftFunc(t, func(r rune) bool {
		if r >= 0x2800 && r <= 0x28FF { // braille spinners
			return true
		}
		switch r {
		case '✳', '✢', '✶', '✻', '✽', '⏺', '●', '○', '◐', '◓', '◑', '◒', '·', '*', '•', '◇', '◆':
			return true
		}
		return unicode.IsSpace(r)
	}))
}

// codexTitleTopic is the thread part of a Codex terminal title, "⠼ <thread> | <folder>".
// It is "" when the title shows only the folder, as before the first message.
func codexTitleTopic(title string) string {
	t := stableTitle(title)
	i := strings.LastIndex(t, " | ")
	if i < 0 {
		return ""
	}
	return normSpace(t[:i])
}

// topicMatches reports whether the title's thread part names this thread: equal, or one a cut-off
// start of the other.
func topicMatches(topic, s string) bool {
	s = normSpace(s)
	if topic == "" || s == "" {
		return false
	}
	trim := func(x string) string {
		return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(x), "…."))
	}
	a, b := trim(topic), trim(s)
	if a == b {
		return true
	}
	short, long := a, b
	if utf8.RuneCountInString(short) > utf8.RuneCountInString(long) {
		short, long = long, short
	}
	return utf8.RuneCountInString(short) >= 6 && strings.HasPrefix(long, short)
}

func normSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func snippetRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// claimedPaths lists the transcripts other live panes on the same machine are sure they show.
func (r *TranscriptResolver) claimedPaths(self TermKey, on string, backend TranscriptBackend) map[string]bool {
	r.mu.Lock()
	type held struct {
		key  TermKey
		path string
	}
	var all []held
	for k, e := range r.byKey {
		if k == self || k.InstanceID != self.InstanceID || e.resolved.Path == "" || e.resolved.On != on || !e.resolved.Sure {
			continue
		}
		all = append(all, held{k, e.resolved.Path})
	}
	r.mu.Unlock()
	claimed := map[string]bool{}
	for _, h := range all {
		if backend != nil {
			at, ok := backend.FindTerminal(h.key)
			if !ok || at.Terminal.Finished() {
				continue
			}
			if at.CanonicalID() != "" {
				if me, ok := backend.FindTerminal(self); ok && me.CanonicalID() == at.CanonicalID() {
					continue // the same pane reached another way
				}
			}
		}
		claimed[h.path] = true
	}
	return claimed
}

// Pin makes path the transcript of key, as the user picked it, until its program or title changes.
func (r *TranscriptResolver) Pin(key TermKey, term hc.Terminal, choice SessionChoice) {
	on, _ := hc.SplitMachineAddr(key.Addr)
	r.mu.Lock()
	r.byKey[key] = cachedTranscriptEntry{
		resolved:   ResolvedTranscript{Path: choice.Path, Format: choice.Format, On: on, Sure: true},
		fgPID:      terminalPID(term),
		title:      stableTitle(term.Title),
		resolvedAt: time.Now(),
	}
	delete(r.missAt, key)
	delete(r.misses, key)
	r.mu.Unlock()
}

// SessionChoices lists the transcripts the user can pick for this pane, when the resolver could not
// tell which one is its own.
func (c *ChatSessionController) SessionChoices() []SessionChoice {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	if c.resolver == nil {
		return nil
	}
	c.mu.Lock()
	resolved := c.resolvedPath != ""
	c.mu.Unlock()
	if resolved {
		return nil
	}
	miss, ok := c.resolver.Miss(c.currentKey())
	if !ok || miss.Kind != MissAmbiguous {
		return nil
	}
	return miss.Choices
}

// PickSession shows choice as this pane's conversation.
func (c *ChatSessionController) PickSession(choice SessionChoice) {
	if c.resolver == nil || c.backend == nil {
		return
	}
	key := c.currentKey()
	at, ok := c.backend.FindTerminal(key)
	if !ok {
		return
	}
	c.resolver.Pin(key, at.Terminal, choice)
	c.bumpRev(false)
	c.RefreshAsync()
}
