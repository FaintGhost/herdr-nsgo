package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// fakeClaudeTUI is Claude Code's prompt and agent list as a real one (v2.1.351) behaves, seen
// through core: ↓ on an empty prompt opens the list on main, ↑ from main leaves it, enter shows the
// selected agent, and esc in a working subagent's view stops it.
type fakeClaudeTUI struct {
	mu        sync.Mutex
	state     string   // core's state word
	rows      []string // the agent list, main first
	viewed    int      // the agent shown: 0 is main
	inList    bool
	sel       int
	prompt    string
	sent      map[int][]string // what reached each agent
	stopped   bool             // esc stopped the viewed subagent
	keys      []string
	readCount int
}

func newFakeClaudeTUI(rows ...string) *fakeClaudeTUI {
	return &fakeClaudeTUI{state: "working", rows: append([]string{"main"}, rows...), sent: map[int][]string{}}
}

func (f *fakeClaudeTUI) screen() string {
	var b strings.Builder
	b.WriteString("● MAIN-LAUNCHED\n✻ Waiting for 1 background agent to finish\n")
	rule := strings.Repeat("─", 60)
	if f.viewed > 0 {
		title := f.rows[f.viewed][strings.Index(f.rows[f.viewed], "  ")+2:]
		fmt.Fprintf(&b, "%s %s ─\n", rule, title)
	} else {
		b.WriteString(rule + "\n")
	}
	switch {
	case f.prompt != "":
		b.WriteString("❯ " + f.prompt + "\n")
	case f.viewed > 0:
		b.WriteString("❯ Message @general-purpose…\n")
	default:
		b.WriteString("❯ \n")
	}
	b.WriteString(rule + "\n")
	switch {
	case f.inList && f.sel == 0:
		b.WriteString("  ↑/↓ to select · enter to view\n")
	case f.inList:
		b.WriteString("  enter to view · x to stop\n")
	default:
		b.WriteString("  ⏸ manual mode on · ? for shortcuts · ↓ to manage\n")
	}
	for i, r := range f.rows {
		mark := "  "
		if f.inList && f.sel == i {
			mark = "❯ "
		}
		dot := "◯"
		if i == f.viewed {
			dot = "●"
		}
		b.WriteString(mark + dot + " " + r + "     9s · ↓ 15 tokens\n")
	}
	return b.String()
}

func (f *fakeClaudeTUI) Get(context.Context, string) (hc.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return hc.Terminal{Address: "t1", Status: &hc.Status{App: "claude-code", State: f.state}}, nil
}

func (f *fakeClaudeTUI) Read(context.Context, string, int) (hc.ReadResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCount++
	return hc.ReadResult{Text: f.screen()}, nil
}

func (f *fakeClaudeTUI) Keys(_ context.Context, _ string, keys ...string) (hc.KeysResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range keys {
		f.keys = append(f.keys, k)
		switch k {
		case "down":
			if f.inList {
				f.sel = min(f.sel+1, len(f.rows)-1)
			} else if f.prompt == "" {
				f.inList, f.sel = true, 0
			}
		case "up":
			if f.inList {
				if f.sel == 0 {
					f.inList = false
				} else {
					f.sel--
				}
			} else {
				f.prompt = "an old prompt from history"
			}
		case "enter":
			if f.inList {
				f.viewed, f.inList = f.sel, false
			}
		case "esc":
			if f.viewed > 0 {
				f.stopped = true
			}
		}
	}
	return hc.KeysResult{}, nil
}

func (f *fakeClaudeTUI) SendForced(_ context.Context, _ string, text string) (hc.SendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent[f.viewed] = append(f.sent[f.viewed], text)
	return hc.SendResult{}, nil
}

func driveFake(f *fakeClaudeTUI, title, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return subagentDriver{pt: f, addr: "t1", settle: time.Millisecond}.send(ctx, title, text)
}

// A message for a working subagent reaches it, and the terminal is back on the main agent after,
// without esc, which would stop the subagent.
func TestSendToSubagentReachesItAndComesBack(t *testing.T) {
	f := newFakeClaudeTUI("Explore  Map the routes", "general-purpose  Design the audit log")
	if err := driveFake(f, "Design the audit log", "also log reads"); err != nil {
		t.Fatal(err)
	}
	if got := f.sent[2]; len(got) != 1 || got[0] != "also log reads" {
		t.Fatalf("the subagent got %q, all sent %v", got, f.sent)
	}
	if len(f.sent[0]) != 0 || len(f.sent[1]) != 0 {
		t.Fatalf("text reached another agent: %v", f.sent)
	}
	if f.viewed != 0 || f.inList || f.prompt != "" {
		t.Fatalf("left the terminal on agent %d, list open %v, prompt %q", f.viewed, f.inList, f.prompt)
	}
	for _, k := range f.keys {
		if k == "esc" {
			t.Fatal("pressed esc, which stops a working subagent")
		}
	}
}

// A long title that the agent list cuts short still finds its row.
func TestSendToSubagentFindsATitleCutShort(t *testing.T) {
	f := newFakeClaudeTUI("general-purpose  Design the audit … stopped")
	if err := driveFake(f, "Design the audit log for the console", "go on"); err != nil {
		t.Fatal(err)
	}
	if len(f.sent[1]) != 1 {
		t.Fatalf("sent %v", f.sent)
	}
}

// Nothing is sent, and the terminal is left as it was, when the subagent cannot be told apart, is
// gone, the prompt holds a draft or a dialog waits.
func TestSendToSubagentRefusesWhenUnsure(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeClaudeTUI)
		title string
	}{
		{"gone", func(*fakeClaudeTUI) {}, "Write the docs"},
		{"two rows", func(f *fakeClaudeTUI) { f.rows = append(f.rows, "Explore  Design the audit log") }, "Design the audit log"},
		{"draft", func(f *fakeClaudeTUI) { f.prompt = "half a thought" }, "Design the audit log"},
		{"dialog", func(f *fakeClaudeTUI) { f.state = "blocked" }, "Design the audit log"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeClaudeTUI("general-purpose  Design the audit log")
			c.setup(f)
			prompt := f.prompt
			if err := driveFake(f, c.title, "hello"); err == nil {
				t.Fatal("sent with nothing to be sure of")
			}
			if len(f.sent) != 0 {
				t.Fatalf("text went out: %v", f.sent)
			}
			if f.viewed != 0 || f.inList || f.prompt != prompt || f.stopped {
				t.Fatalf("left the terminal on agent %d, list open %v, prompt %q, stopped %v", f.viewed, f.inList, f.prompt, f.stopped)
			}
		})
	}
}

// Text the person typed to a working subagent shows in its chat as theirs.
func TestSubagentTranscriptShowsQueuedMessage(t *testing.T) {
	lines := []string{
		`{"type":"user","isSidechain":true,"uuid":"s0","message":{"role":"user","content":"Design the audit log."}}`,
		`{"type":"attachment","isSidechain":true,"uuid":"q1","attachment":{"type":"queued_command","prompt":"also log reads","origin":{"kind":"human"},"isMeta":false,"humanTurn":true}}`,
		`{"type":"attachment","isSidechain":false,"uuid":"q2","attachment":{"type":"queued_command","prompt":"main session queue","origin":{"kind":"human"}}}`,
		`{"type":"attachment","isSidechain":true,"uuid":"q3","attachment":{"type":"queued_command","prompt":"from the parent","origin":{"kind":"agent"}}}`,
	}
	items := ParseClaudeJSONL(lines)
	var users []string
	for _, it := range items {
		if it.Role == RoleUser {
			users = append(users, it.Text)
		}
	}
	if strings.Join(users, "|") != "Design the audit log.|also log reads" {
		t.Fatalf("user turns %q", users)
	}
}
