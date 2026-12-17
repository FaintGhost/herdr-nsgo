package main

import (
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestCompactionAndClearMarkersParsed(t *testing.T) {
	lines := []string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"long task"}}`,
		`{"type":"system","subtype":"compact_boundary","uuid":"cb1","content":"Conversation compacted","compactMetadata":{"trigger":"auto"}}`,
		`{"type":"assistant","uuid":"a1","message":{"id":"m1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"continuing"}]}}`,
	}
	items := ParseTranscriptLinesAt(FormatClaude, lines, 1)
	if len(items) != 3 || items[1].Role != RoleMarker || items[1].Text != "对话已压缩" {
		t.Fatalf("compaction: got %+v", items)
	}
	cleared := []string{
		`{"type":"user","uuid":"c0","message":{"role":"user","content":"<local-command-caveat>The command below was run directly in Claude Code.</local-command-caveat>"}}`,
		`{"type":"user","uuid":"c1","message":{"role":"user","content":"<command-name>/clear</command-name>\n            <command-message>clear</command-message>\n            <command-args></command-args>"}}`,
	}
	items = ParseTranscriptLinesAt(FormatClaude, cleared, 1)
	if len(items) != 1 || items[0].Role != RoleMarker || items[0].Text != "已清空上下文" {
		t.Fatalf("/clear: got %+v", items)
	}
}

func TestWorkingSubagents(t *testing.T) {
	items := []ChatTurnItem{
		{ID: "u0", Role: RoleUser, Text: "earlier"},
		{ID: "g0", Role: RoleToolGroup, Tools: []ChatToolCall{{Name: "Task"}}}, // interrupted long ago: never answered
		{ID: "u1", Role: RoleUser, Text: "review it"},
		{ID: "g1", Role: RoleToolGroup, Tools: []ChatToolCall{
			{Name: "Task", HasResult: true},
			{Name: "Agent"},
			{Name: "Task"},
			{Name: "Bash"},
		}},
	}
	if n := workingSubagents(items); n != 2 {
		t.Fatalf("working subagents = %d, want 2 (unanswered since the latest prompt)", n)
	}
}

func TestUIJumpToBottomCountsNewMessages(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 600))
	h.Scroll("id:chat-transcript-scroll", -300)
	h.Advance(time.Second)
	h.Find("text:↓ 最新")
	ctrl.AddOptimisticUser("第一条")
	ctrl.AddOptimisticUser("第二条")
	h.Advance(time.Second)
	h.Find("text:↓ 2 条新消息")
}

func TestUISubagentPill(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		term := AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: "t1"}, Terminal: hc.Terminal{Address: "t1", State: "live", Status: &hc.Status{App: "claude-code", State: "working"}}}
		ctrl := NewChatSessionController(cx, term.Key, nil, nil, nil)
		ctrl.parsedItems = []ChatTurnItem{
			{ID: "u1", Role: RoleUser, Text: "review"},
			{ID: "g1", Role: RoleToolGroup, Tools: []ChatToolCall{{Name: "Task"}, {Name: "Task"}}},
		}
		ctrl.rebuildMergedLocked()
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return term }, nil)
	}, nsgotest.Size(390, 844))
	h.Find("text:2 个子 agent 在工作")
}

// Claude Code writes what it injects into the conversation, such as a loaded skill's whole text,
// as user lines marked isMeta. They are not the user's words and never show as user bubbles.
func TestClaudeMetaUserLinesStayHidden(t *testing.T) {
	lines := []string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"做一版动效设计"}}`,
		`{"type":"assistant","uuid":"a1","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Skill","input":{"skill":"adeck:interface-craft"}}]}}`,
		`{"type":"user","uuid":"u2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"Launching skill: adeck:interface-craft"}]}}`,
		`{"type":"user","uuid":"u3","isMeta":true,"sourceToolUseID":"tu1","message":{"role":"user","content":[{"type":"text","text":"Base directory for this skill: /skills/interface-craft\n\n# Interface Craft\n\nA design technique."}]}}`,
		`{"type":"user","uuid":"u4","isMeta":true,"message":{"role":"user","content":"<local-command-caveat>Caveat: injected</local-command-caveat> plain meta text"}}`,
		`{"type":"assistant","uuid":"a2","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"先读设计规范"}]}}`,
	}
	items := ParseTranscriptLinesAt(FormatClaude, lines, 1)
	var users []string
	for _, it := range items {
		if it.Role == RoleUser {
			users = append(users, it.Text)
		}
	}
	if len(users) != 1 || users[0] != "做一版动效设计" {
		t.Fatalf("only the user's own message is a user bubble, got %q", users)
	}
	attached := false
	for _, it := range items {
		for _, tc := range it.Tools {
			if tc.ID == "tu1" && strings.Contains(tc.Output, "Launching skill") {
				attached = true
			}
		}
	}
	if !attached {
		t.Fatal("the skill call's tool result must still attach to its tool call")
	}
}
