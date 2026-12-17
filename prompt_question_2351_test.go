package main

import (
	"os"
	"strings"
	"testing"
)

// Screens and a transcript from Claude Code 2.1.351, which reworked the AskUserQuestion dialog:
// a row of tabs that starts with "Ask", "3. Type something else", and a Review screen with no
// heading that lists each answer under its header.

func askQuestions2351() PendingQuestion {
	opt := func(l string) PendingQuestionOption { return PendingQuestionOption{Label: l} }
	return PendingQuestion{ToolID: "toolu_demo", ToolName: "AskUserQuestion", Questions: []PendingQuestionItem{
		{Question: "仪表盘首页先放哪种数据？", Header: "首页数据", Options: []PendingQuestionOption{opt("只放渠道销量"), opt("销量和库存都放")}},
		{Question: "演示账号能看哪些门店？", Header: "门店范围", Options: []PendingQuestionOption{opt("北岸店和南湖店"), opt("全部门店")}},
		{Question: "#24 分享页密码：密码怎么设？", Header: "分享密码", Options: []PendingQuestionOption{opt("每个链接必须设密码"), opt("建链接时可选")}},
	}}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/askq/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAskReviewScreenWithoutHeadingGetsACard(t *testing.T) {
	pq := askQuestions2351()
	screen := readFixture(t, "claude-2.1.351-review.screen.txt")
	d, ok := readAskDialog(screen, "claude", pq)
	if !ok || !d.review() || d.Row != 1 {
		t.Fatalf("the Review screen did not read as Review: ok=%v step=%d row=%d", ok, d.Step, d.Row)
	}
	p := askPrompt(d, screen)
	want := "首页数据:  只放渠道销量\n门店范围:  全部门店\n分享密码:  每个链接必须设密码"
	if p.Detail != want {
		t.Fatalf("summary = %q, want %q", p.Detail, want)
	}
	if len(p.Options) != 1 || p.Options[0].Label != "Submit answers" {
		t.Fatalf("options = %+v", p.Options)
	}
	keys, _, err := askKeys(d, PromptSubmitRequest{OptionIndex: 0})
	if err != nil || strings.Join(keys, " ") != "enter" {
		t.Fatalf("keys = %v, %v; want enter", keys, err)
	}

	// With ❯ on Cancel, Enter would cancel, so there is no card.
	moved := strings.Replace(strings.Replace(screen, "❯ 1. Submit", "  1. Submit", 1), "    2. Cancel", "  ❯ 2. Cancel", 1)
	if _, ok := readAskDialog(moved, "claude", pq); ok {
		t.Fatal("a Review screen with ❯ on Cancel got a card")
	}
}

func TestAskQuestionScreen2351StillReads(t *testing.T) {
	pq := askQuestions2351()
	d, ok := readAskDialog(readFixture(t, "claude-2.1.351-question.screen.txt"), "claude", pq)
	if !ok || d.Step != 2 || d.Row != 1 {
		t.Fatalf("ok=%v step=%d row=%d, want the third question with ❯ on row 1", ok, d.Step, d.Row)
	}
}

// Claude Code ran a background command and a quick command called beside the question; both
// finished while the question still waited.
func TestPendingQuestionBesideToolsThatFinished(t *testing.T) {
	raw := strings.TrimSpace(readFixture(t, "claude-2.1.351-beside-tools.jsonl"))
	items := ParseClaudeJSONL(strings.Split(raw, "\n"))
	pq, ok := ExtractPendingQuestionFromItems(items)
	if !ok || len(pq.Questions) != 1 || pq.Questions[0].Question != "#24 分享页密码：密码怎么设？" {
		t.Fatalf("pending question = %+v, %v", pq, ok)
	}
	screen := "────────────────────────────────────────\n  Ask · 分享密码\n\n  #24 分享页密码：密码怎么设？\n  ❯ 1. 每个链接必须设密码\n       更安全\n    2. 建链接时可选\n       更方便\n    3. Type something else\n\n  ↑/↓ to navigate · enter to select · esc to cancel\n"
	if d, ok := readAskDialog(screen, "claude", pq); !ok || d.Step != 0 {
		t.Fatalf("the question beside finished tools got no card: ok=%v step=%d", ok, d.Step)
	}

	// Once the question has its own result, it is answered, whatever else ran beside it.
	answered := append([]ChatTurnItem(nil), items...)
	for i := range answered {
		if answered[i].Role != RoleToolGroup {
			continue
		}
		tools := append([]ChatToolCall(nil), answered[i].Tools...)
		for j := range tools {
			if isQuestionToolName(tools[j].Name) {
				tools[j].HasResult = true
			}
		}
		answered[i].Tools = tools
	}
	if _, ok := ExtractPendingQuestionFromItems(answered); ok {
		t.Fatal("an answered question still reads as pending")
	}
}
