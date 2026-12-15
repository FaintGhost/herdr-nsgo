package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const sampleTaskNotification = `<task-notification>
<task-id>a83ca7635e3397978</task-id>
<output-file>/tmp/claude-0/-root-workspace/defb6a1a/tasks/a83ca7635e3397978.output</output-file>
<status>completed</status>
<summary>Agent "Fix codex blockers in Gucci plugin" is waiting on its own background work</summary>
<note>This agent stopped with background work of its own still running.</note>
<result>This agent has not reported yet: it is waiting on its own background work.</result>
</task-notification>
Read the output file to retrieve the result: /tmp/claude-0/-root-workspace/defb6a1a/tasks/a83ca7635e3397978.output`

func claudeUserLine(t *testing.T, uuid string, content any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": "user", "uuid": uuid, "message": map[string]any{"role": "user", "content": content}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A background task's notice reads as a short notice, not as XML in the person's own bubble.
func TestClaudeTaskNotificationReadsAsNotice(t *testing.T) {
	for name, content := range map[string]any{
		"string": sampleTaskNotification,
		"blocks": []map[string]any{{"type": "text", "text": sampleTaskNotification}},
	} {
		t.Run(name, func(t *testing.T) {
			items := ParseClaudeJSONL([]string{claudeUserLine(t, "u1", content)})
			if len(items) != 1 || items[0].Role != RoleUser {
				t.Fatalf("want one user item, got %+v", items)
			}
			it := items[0]
			if it.Notice != "子 agent · 已完成" {
				t.Fatalf("notice = %q", it.Notice)
			}
			for _, raw := range []string{"<task-id>", "<summary>", "output-file", "Read the output file", "a83ca7635e3397978"} {
				if strings.Contains(it.Text, raw) {
					t.Fatalf("notice still shows %q: %q", raw, it.Text)
				}
			}
			if !strings.HasPrefix(it.Text, `Agent "Fix codex blockers in Gucci plugin"`) || !strings.Contains(it.Text, "has not reported yet") {
				t.Fatalf("notice body lost the summary or result: %q", it.Text)
			}
		})
	}

	two := sampleTaskNotification + "\n" + strings.ReplaceAll(sampleTaskNotification, "completed", "failed")
	_, _, label := cleanUserPrompt(two)
	if label != "2 个后台任务有更新" {
		t.Fatalf("two notices label = %q", label)
	}
	if _, _, label := cleanUserPrompt("帮我看看 <task-id> 这个标签"); label != "" {
		t.Fatalf("the person's own words were read as a notice: %q", label)
	}
}

// On screen the notice carries its header and none of the raw tags.
func TestTaskNotificationBubbleOnScreen(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		term := AggregatedTerminal{Key: TermKey{InstanceID: "local", Addr: "t1"}}
		ctrl := NewChatSessionController(cx, term.Key, nil, nil, nil)
		ctrl.parsedItems = ParseClaudeJSONL([]string{claudeUserLine(t, "n1", sampleTaskNotification)})
		ctrl.rebuildMergedLocked()
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return term }, nil)
	}, nsgotest.Size(390, 700))
	h.Advance(time.Second)
	if !h.Exists("text:子 agent · 已完成") {
		t.Fatal("the notice has no header")
	}
	dump := h.Dump()
	if !strings.Contains(dump, "Gucci plugin") {
		t.Fatal("the task's summary is not on screen")
	}
	if strings.Contains(dump, "<task-id>") || strings.Contains(dump, "<status>") {
		t.Fatal("raw task tags are still on screen")
	}
}
