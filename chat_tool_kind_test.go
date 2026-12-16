package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
)

// Each kind of helper reads as itself: a plain command, a command left running in the background,
// a Monitor, a subagent, and herdr's own child terminals, which before all read as "Bash".
func TestToolKindsReadApart(t *testing.T) {
	cases := []struct {
		name, input string
		kind, label string
		target      string
	}{
		{"Bash", `{"command":"git status --short"}`, toolKindCommand, "命令", "git status --short"},
		{"Bash", `{"command":"npm test -- --watch","run_in_background":true}`, toolKindBackground, "后台命令", "npm test -- --watch"},
		{"Monitor", `{"command":"tail -f dev.log","description":"盯着报错"}`, toolKindMonitor, "监视", "盯着报错"},
		{"TaskOutput", `{"task_id":"b7x2"}`, toolKindBgRead, "看后台输出", "b7x2"},
		{"KillShell", `{"shell_id":"b7x2"}`, toolKindBgStop, "停后台命令", "b7x2"},
		{"Agent", `{"description":"查登录页报错","subagent_type":"Explore","prompt":"x"}`, toolKindAgent, "子 agent", "查登录页报错"},
		{"Bash", `{"command":"hc run --bg reviewer \"review src/x.ts\""}`, toolKindHerdr, "开子终端", `reviewer "review src/x.ts"`},
		{"Bash", `{"command":"cd app && hc send t4 \"look at logout\""}`, toolKindHerdr, "发给子终端", `t4 "look at logout"`},
		{"Bash", `{"command":"hc wait t4 --output DONE"}`, toolKindHerdr, "等子终端", "t4 --output DONE"},
		{"Bash", `{"command":"echo hc run is not a call"}`, toolKindCommand, "命令", "echo hc run is not a call"},
		{"Read", `{"file_path":"/a/b/login.ts"}`, toolKindRead, "读取", "login.ts"},
	}
	for _, c := range cases {
		tc := buildToolCall("id", c.name, json.RawMessage(c.input))
		if tc.Kind != c.kind || toolKindLabel(tc) != c.label || tc.Target != c.target {
			t.Errorf("%s %s: kind %q label %q target %q, want %q %q %q", c.name, c.input, tc.Kind, toolKindLabel(tc), tc.Target, c.kind, c.label, c.target)
		}
	}
	// A call parsed before kinds existed still sorts by its name.
	if got := toolKindLabel(ChatToolCall{Name: "Task"}); got != "子 agent" {
		t.Errorf("old Task call reads %q", got)
	}
}

func TestStepSummaryNamesEachKind(t *testing.T) {
	var tools []ChatToolCall
	for _, in := range []struct{ name, input string }{
		{"Bash", `{"command":"go test","run_in_background":true}`},
		{"Bash", `{"command":"hc run --bg claude"}`},
		{"Bash", `{"command":"hc send t2 hi"}`},
		{"Monitor", `{"command":"tail -f x"}`},
		{"Bash", `{"command":"ls"}`},
	} {
		tools = append(tools, buildToolCall("x", in.name, json.RawMessage(in.input)))
	}
	want := "执行了 1 条命令，开了 1 个后台命令，监视了 1 处输出，操作了 2 次子终端"
	if got := stepSummary(tools); got != want {
		t.Fatalf("summary %q, want %q", got, want)
	}
}

func TestWorkingRecordKinds(t *testing.T) {
	items := ParseClaudeJSONL([]string{
		`{"type":"assistant","uuid":"a1","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tb","name":"Bash","input":{"command":"npm run dev","run_in_background":true}},{"type":"tool_use","id":"tm","name":"Monitor","input":{"command":"tail -f x"}}]}}`,
		`{"type":"user","uuid":"u1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tb","content":"Command running in background with ID: bq1"},{"type":"tool_result","tool_use_id":"tm","content":"Monitor started with ID: zz9"}]}}`,
	})
	known := recordKinds(items)
	for id, want := range map[string]string{
		"bq1":               "后台命令",
		"zz9":               "监视",
		"aba283092586a04de": "子 agent",
		"b9uwq9wvj":         "后台命令",
		"x":                 "",
	} {
		if got := recordKindLabel(id, known); got != want {
			t.Errorf("record %s reads %q, want %q", id, got, want)
		}
	}
	for summary, want := range map[string]string{
		`Agent "Fix it" completed`:          "子 agent",
		`Background command "npm test" ...`: "后台命令",
		`Monitor "dev log" matched`:         "监视",
	} {
		if got := taskNoticeKind("", summary); got != want {
			t.Errorf("notice %q reads %q, want %q", summary, got, want)
		}
	}
	// Reading or stopping a background command names the command, not its id.
	items = append(items, ParseClaudeJSONL([]string{
		`{"type":"assistant","uuid":"a2","message":{"id":"m2","role":"assistant","content":[{"type":"tool_use","id":"to","name":"TaskOutput","input":{"task_id":"bq1"}}]}}`,
	})...)
	read := items[len(items)-1].Tools[0]
	if got := toolRowTarget(read, func() []ChatTurnItem { return items }); got != "npm run dev" {
		t.Errorf("reading bq1 names %q", got)
	}
	if got := userBubbleHeader(ChatTurnItem{FromAgent: "t4"}); got != "子终端 t4 发来" {
		t.Errorf("child terminal's message header %q", got)
	}
}

// On screen: each step names its kind, and a working pill says whether it is a subagent or a
// background command.
func TestToolKindsOnScreen(t *testing.T) {
	p := openChatPane(t, nil)
	const session = "/Users/dev/.claude/projects/-Volumes-ExternalSSD-workspace-app/s1.jsonl"
	be := p.app.TranscriptBackend().(*fakeTranscriptBackend)
	be.mu.Lock()
	be.files["::"+session] = []string{
		`{"type":"user","uuid":"u0","message":{"role":"user","content":"run the tests"}}`,
		`{"type":"assistant","uuid":"a1","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tb","name":"Bash","input":{"command":"npm test","run_in_background":true}}]}}`,
		`{"type":"assistant","uuid":"a15","message":{"id":"m15","role":"assistant","content":[{"type":"text","text":"tests are running"}]}}`,
		`{"type":"assistant","uuid":"a2","message":{"id":"m2","role":"assistant","content":[{"type":"tool_use","id":"th","name":"Bash","input":{"command":"hc run --bg reviewer"}}]}}`,
	}
	be.mu.Unlock()
	parent := p.ui.activeChat.Get()
	parent.mu.Lock()
	parent.resolvedPath, parent.format, parent.lastLine = session, FormatClaude, 0
	parent.mu.Unlock()
	parent.RefreshAsync()
	terms := slices.Clone(p.app.aggTerms.Get())
	for i := range terms {
		if terms[i].Key == (TermKey{InstanceID: "mac", Addr: "t1"}) {
			terms[i].Terminal.Records = map[string]hc.Status{
				"aba283092586a04de": {App: "claude-code", State: "working", Title: "Design the audit log"},
				"b9uwq9wvj":         {App: "claude-code", State: "working", Title: "npm test"},
			}
		}
	}
	p.app.aggTerms.Set(terms)
	for _, sel := range []string{"text:后台命令", "text:开子终端", "id:chat-subagent-kind-aba283092586a04de", "id:chat-subagent-kind-b9uwq9wvj"} {
		if !p.until(func() bool { return p.h.Exists(sel) }) {
			t.Fatalf("%s never showed", sel)
		}
	}
	if got := p.h.Find("id:chat-subagent-kind-aba283092586a04de").Text; got != "子 agent" {
		t.Fatalf("subagent pill reads %q", got)
	}
	if got := p.h.Find("id:chat-subagent-kind-b9uwq9wvj").Text; got != "后台命令" {
		t.Fatalf("background pill reads %q", got)
	}
}

// On the home list a running session, a finished turn and an idle agent read differently: running
// is a filled green dot and 运行中, a finished turn a ring and 已完成, an idle agent 空闲.
func TestHomeStatesReadApart(t *testing.T) {
	pal := LightPalette()
	run := withStateDot(core.Style{}, pal, "working")
	done := withStateDot(core.Style{}, pal, "done")
	if run.Background == done.Background || done.BorderWidth == 0 {
		t.Fatalf("running and finished dots look alike: %+v / %+v", run, done)
	}
	runFg, _, runLbl := stateColor(pal, "working")
	doneFg, _, doneLbl := stateColor(pal, "done")
	if runFg == doneFg || runLbl == doneLbl {
		t.Fatalf("running and finished labels look alike: %v %q / %v %q", runFg, runLbl, doneFg, doneLbl)
	}
}
