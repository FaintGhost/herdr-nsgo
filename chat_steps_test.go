package main

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestStepSummaryCounts(t *testing.T) {
	cases := []struct {
		tools []string
		want  string
	}{
		{[]string{"Bash", "Bash", "Edit", "Write", "Bash"}, "执行了 3 条命令，编辑了 2 个文件"},
		{[]string{"Read", "Grep", "Glob", "Read"}, "读取了 2 个文件，搜索了 2 次"},
		{[]string{"WebFetch", "Task", "TodoWrite"}, "查阅了 1 个网页，运行了 1 个子 agent，其他 1 步"},
		{[]string{"exec_command", "apply_patch"}, "执行了 1 条命令，编辑了 1 个文件"},
	}
	for _, c := range cases {
		var tools []ChatToolCall
		for _, n := range c.tools {
			tools = append(tools, ChatToolCall{Name: n})
		}
		if got := stepSummary(tools); got != c.want {
			t.Errorf("stepSummary(%v) = %q, want %q", c.tools, got, c.want)
		}
	}
}

func TestThinkingDurationFromTimestamps(t *testing.T) {
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-01T09:00:00.000Z","message":{"role":"user","content":"why is it slow"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-01T09:00:12.400Z","message":{"id":"m1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"thinking","thinking":"The tail window is read by lines."}]}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-12-01T09:00:13.000Z","message":{"id":"m1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"It reads 250 lines."}]}}`,
	}
	items := ParseTranscriptLinesAt(FormatClaude, lines, 1)
	var th *ChatTurnItem
	for i := range items {
		if items[i].Role == RoleThinking {
			th = &items[i]
		}
	}
	if th == nil {
		t.Fatalf("no thinking item in %+v", items)
	}
	if th.DurationMS != 12400 {
		t.Fatalf("thinking lasted %dms, want 12400 (from the prompt at :00.000 to the thought at :12.400)", th.DurationMS)
	}
	if got := thinkingSummary(*th); got != "思考了 12 秒" {
		t.Fatalf("summary %q, want 思考了 12 秒", got)
	}
	if got := thinkingSummary(ChatTurnItem{Role: RoleThinking}); got != "思考过程" {
		t.Fatalf("without timestamps the summary is %q, want 思考过程", got)
	}
}

func TestUIToolGroupCollapsedSummary(t *testing.T) {
	ctrl := (*ChatSessionController)(nil)
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		term := AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: "t1"}}
		ctrl = NewChatSessionController(cx, term.Key, nil, nil, nil)
		ctrl.parsedItems = []ChatTurnItem{
			{ID: "u1", Role: RoleUser, Text: "run the tests"},
			{ID: "g1", Role: RoleToolGroup, Tools: []ChatToolCall{
				{ID: "t1", Name: "Bash", Target: "go test ./...", InputSummary: `{"command":"go test ./..."}`, HasResult: true},
				{ID: "t2", Name: "Edit", Target: "screen_chat.go", HasResult: true},
				{ID: "t3", Name: "Bash", Target: "go vet ./...", HasResult: true},
			}},
		}
		ctrl.rebuildMergedLocked()
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return term }, nil)
	}, nsgotest.Size(390, 844))

	h.Find("text:执行了 2 条命令，编辑了 1 个文件")
	if n := len(h.Query("id:chat-tool-g1-0")); n != 0 {
		t.Fatal("a group of several steps starts collapsed to its summary")
	}
	h.Press("id:chat-tool-summary-g1")
	h.Press("id:chat-tool-g1-0")
	h.Find("text:go test ./...")
	if len(h.Query(`text:参数: {"command":"go test ./..."}`)) != 0 {
		t.Fatal("tool details show raw parameter JSON")
	}
	if strings.Contains(stepSummary(nil), "执行") {
		t.Fatal("an empty group has no summary")
	}
}
