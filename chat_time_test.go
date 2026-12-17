package main

import (
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Each harness's transcript carries the time its lines were written; the items keep it.
func TestTranscriptItemsCarryTheirTime(t *testing.T) {
	want := time.Date(2026, 12, 17, 1, 30, 5, 0, time.UTC)
	cases := map[TranscriptFormat][]string{
		FormatClaude: {
			`{"type":"user","uuid":"u1","timestamp":"2026-12-17T01:30:05.000Z","message":{"role":"user","content":"hi"}}`,
			`{"type":"assistant","uuid":"a1","timestamp":"2026-12-17T01:30:09.000Z","message":{"id":"m1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"hello"}]}}`,
		},
		FormatCodex: {
			`{"timestamp":"2026-12-17T01:30:05.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}`,
			`{"timestamp":"2026-12-17T01:30:09.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}}`,
		},
		FormatPi: {
			`{"type":"message","id":"p1","timestamp":"2026-12-17T01:30:05.000Z","message":{"role":"user","content":[{"type":"text","text":"hi"}]}}`,
			`{"type":"message","id":"p2","timestamp":"2026-12-17T01:30:09.000Z","message":{"role":"assistant","content":[{"type":"text","text":"hello"}]}}`,
		},
	}
	for format, lines := range cases {
		items := ParseTranscriptLinesAt(format, lines, 1)
		if len(items) != 2 {
			t.Fatalf("%v: got %d items: %+v", format, len(items), items)
		}
		if !items[0].At.Equal(want) || !items[1].At.Equal(want.Add(4*time.Second)) {
			t.Fatalf("%v: times %v and %v, want %v and 4s later", format, items[0].At, items[1].At, want)
		}
	}
	// A line without a time leaves its item without one.
	items := ParseTranscriptLinesAt(FormatClaude, []string{`{"type":"user","uuid":"u1","message":{"role":"user","content":"hi"}}`}, 1)
	if len(items) != 1 || !items[0].At.IsZero() {
		t.Fatalf("untimed line: %+v", items)
	}
}

func TestTranscriptTimeReadsNumbers(t *testing.T) {
	if got := transcriptTime([]byte(`1796032790783`)); !got.Equal(time.UnixMilli(1796032790783)) {
		t.Fatalf("milliseconds: %v", got)
	}
	if got := transcriptTime([]byte(`1796032790`)); !got.Equal(time.Unix(1796032790, 0)) {
		t.Fatalf("seconds: %v", got)
	}
	if got := transcriptTime([]byte(`"not a time"`)); !got.IsZero() {
		t.Fatalf("garbage: %v", got)
	}
}

func TestChatTimeLabel(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	defer func() { time.Local = old }()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.Local)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 17, 9, 5, 0, 0, time.Local), "09:05"},
		{time.Date(2026, 12, 17, 1, 5, 0, 0, time.UTC), "09:05"}, // shown in the phone's zone
		{time.Date(2026, 12, 16, 23, 59, 0, 0, time.Local), "昨天 23:59"},
		{time.Date(2026, 12, 3, 14, 32, 0, 0, time.Local), "12月3日 14:32"},
		{time.Date(2025, 12, 31, 8, 0, 0, 0, time.Local), "2025年12月31日 08:00"},
		{time.Time{}, ""},
	} {
		if got := chatTimeLabel(c.at, now); got != c.want {
			t.Errorf("chatTimeLabel(%v) = %q, want %q", c.at, got, c.want)
		}
	}
}

// Both sides of the conversation show when they were written, and a message just sent shows
// its time before the agent echoes it.
func TestUIChatMessagesShowTheirTime(t *testing.T) {
	at := time.Now().Add(-3 * time.Minute)
	var ctrl *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		term := AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: "t1"}, Terminal: hc.Terminal{Address: "t1", State: "live", Status: &hc.Status{App: "claude-code", State: "idle"}}}
		ctrl = NewChatSessionController(cx, term.Key, nil, nil, nil)
		ctrl.parsedItems = []ChatTurnItem{
			{ID: "u1", Role: RoleUser, Text: "看一下日志", At: at, SourceLine: 1},
			{ID: "a1", Role: RoleAssistant, Text: "好的，日志没问题。", At: at.Add(2 * time.Minute), SourceLine: 2},
			{ID: "a2", Role: RoleAssistant, Text: "没有时间的回复"},
		}
		ctrl.rebuildMergedLocked()
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return term }, nil)
	}, nsgotest.Size(390, 844))
	h.Find("id:chat-user-time-u1")
	h.Find("text:" + chatTimeLabel(at, time.Now()))
	h.Find("id:chat-time-a1")
	h.Find("text:" + chatTimeLabel(at.Add(2*time.Minute), time.Now()))
	if h.Exists("id:chat-time-a2") {
		t.Fatal("a reply without a time shows one")
	}
	id := ctrl.AddOptimisticUser("刚发的")
	h.Advance(time.Second)
	h.Find("id:chat-user-time-" + id)
}

// A child waiting on an approval counts as needing you, not as running.
func TestSubTerminalsSummaryCountsWaitingApart(t *testing.T) {
	live := func(addr, state string) AggregatedTerminal {
		return AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: addr}, Terminal: hc.Terminal{Address: addr, State: "live", Status: &hc.Status{App: "codex", State: state}}}
	}
	parent := "t1"
	kid := func(addr, state string) AggregatedTerminal {
		at := live(addr, state)
		at.Terminal.Parent = &parent
		return at
	}
	for _, c := range []struct {
		kids []AggregatedTerminal
		want string
	}{
		{[]AggregatedTerminal{kid("t2", "blocked")}, "1 个子终端 · 1 个需要你"},
		{[]AggregatedTerminal{kid("t2", "blocked"), kid("t3", "working")}, "2 个子终端 · 1 个在运行 · 1 个需要你"},
		{[]AggregatedTerminal{kid("t2", "working")}, "1 个子终端 · 1 个在运行"},
		{[]AggregatedTerminal{kid("t2", "idle")}, "1 个子终端"},
	} {
		groups, _ := GroupSessions(append([]AggregatedTerminal{live("t1", "working")}, c.kids...))
		if len(groups) != 1 {
			t.Fatalf("groups: %+v", groups)
		}
		if got := subTerminalsSummary(groups[0]); got != c.want {
			t.Errorf("summary = %q, want %q", got, c.want)
		}
	}
}
