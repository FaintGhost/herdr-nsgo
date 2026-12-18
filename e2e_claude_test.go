package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests drive the app against the real Claude Code. Each one names, in its comment, what
// a person does and what must come of it.

func bash(command, why string) mockBlock {
	return tool("Bash", map[string]any{"command": command, "description": why})
}

type askOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// ask is Claude Code's AskUserQuestion call: one or more questions, each with options.
func ask(questions ...map[string]any) mockBlock {
	return tool("AskUserQuestion", map[string]any{"questions": questions})
}

func question(header, text string, multi bool, options ...string) map[string]any {
	var opts []askOption
	for _, o := range options {
		opts = append(opts, askOption{Label: o, Description: o + " 的说明"})
	}
	return map[string]any{"question": text, "header": header, "multiSelect": multi, "options": opts}
}

// A message typed in the app reaches Claude Code once, and its answer shows in the chat.
func TestE2EClaudeChat(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:CHAT-1", say("第一句回答 alpha-731"))
	addr := e.claude(e.workdir("chat"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.must(5*time.Second, "the session opens as a chat", func() bool { return e.h.Exists("id:session-mode-chat") })
	e.send("你好 E2E:CHAT-1")
	e.must(20*time.Second, "Claude Code asks the model", func() bool { return len(rig.claude.Requests("E2E:CHAT-1")) > 0 })
	e.must(20*time.Second, "the answer shows in the chat", func() bool { return e.sees("第一句回答 alpha-731") })
	e.must(10*time.Second, "Claude Code comes to rest", func() bool { return e.rests(addr) })
	texts := rig.claude.UserTexts("E2E:CHAT-1")
	if n := strings.Count(strings.Join(texts, "\n"), "你好 E2E:CHAT-1"); n != 1 || len(texts) != 1 {
		t.Fatalf("the message reached Claude Code %d times, as %q", n, texts)
	}

	// A second message in the same chat goes through as well, again once.
	rig.claude.Script("E2E:CHAT-2", say("第二句回答 beta-642"))
	e.send("再来 E2E:CHAT-2")
	e.must(20*time.Second, "the second answer shows", func() bool { return e.sees("第二句回答 beta-642") })
	if texts := rig.claude.UserTexts("E2E:CHAT-2"); len(texts) != 2 {
		t.Fatalf("after two messages Claude Code holds %q", texts)
	}
}

// Claude Code asks to run a command; "allow once" on the chat's card runs it.
func TestE2EClaudePermissionAllow(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:ALLOW-1", call(bash("touch made.txt", "建一个文件")), say("文件建好了 gamma-1"))
	dir := e.workdir("allow")
	addr := e.claude(dir, 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("建文件 E2E:ALLOW-1")
	e.waitCard(addr, "claude", "permission-bash")
	e.must(5*time.Second, "the card shows the command", func() bool { return e.h.Exists(e2eCard(addr) + " >> text:touch made.txt") })
	e.dialogRead(addr)
	if fileExists(filepath.Join(dir, "made.txt")) {
		t.Fatal("the command ran before anyone allowed it")
	}
	e.choose(addr, tr().AgentPromptAllowOnce())
	e.must(15*time.Second, "the command runs", func() bool { return fileExists(filepath.Join(dir, "made.txt")) })
	e.must(15*time.Second, "Claude Code goes on to its answer", func() bool { return e.sees("文件建好了 gamma-1") })
	e.cardGone(addr)
	if res, ok := rig.claude.ToolResult("E2E:ALLOW-1", "Bash"); !ok || res.IsError {
		t.Fatalf("Claude Code reported the command as %+v (found %t)", res, ok)
	}
}

// Allow pressed the moment the card appears. Claude Code (2.1.351 and later) reports that it
// waits for permission before its dialog takes keys, so the card is there first.
func TestE2EClaudePermissionAllowAtOnce(t *testing.T) {
	knownIssue(t, "Allow pressed within about half a second of the card appearing types \"1\" into Claude Code's input box and the permission stays pending")
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:ATONCE-1", call(bash("touch made.txt", "建一个文件")), say("文件建好了"))
	dir := e.workdir("atonce")
	addr := e.claude(dir, 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("建文件 E2E:ATONCE-1")
	e.waitCard(addr, "claude", "permission-at-once")
	e.choose(addr, tr().AgentPromptAllowOnce())
	if !e.wait(15*time.Second, func() bool { return fileExists(filepath.Join(dir, "made.txt")) }) {
		t.Fatalf("Allow did not run the command. Claude Code's screen:\n%s", e.coreScreen(addr))
	}
}

// Claude Code asks to write a file; "deny" on the card stops it, and the chat carries on.
func TestE2EClaudePermissionDeny(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	dir := e.workdir("deny")
	target := filepath.Join(dir, "secret.txt")
	rig.claude.Script("E2E:DENY-1", call(tool("Write", map[string]any{"file_path": target, "content": "不该出现\n"})), say("写好了"))
	addr := e.claude(dir, 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("写文件 E2E:DENY-1")
	e.waitCard(addr, "claude", "permission-write")
	e.choose(addr, tr().AppDeny())
	e.cardGone(addr)
	e.must(15*time.Second, "Claude Code comes to rest", func() bool { return e.rests(addr) })
	if fileExists(target) {
		t.Fatal("the file was written although the card said deny")
	}
	// The chat is usable afterwards, and Claude Code knows the write was refused.
	rig.claude.Script("E2E:DENY-2", say("好的，不写了 delta-2"))
	e.send("算了 E2E:DENY-2")
	e.must(20*time.Second, "the next answer shows", func() bool { return e.sees("好的，不写了 delta-2") })
	reqs := rig.claude.Requests("E2E:DENY-2")
	refused := false
	for _, msg := range reqs[len(reqs)-1].Messages {
		for _, b := range msg.Blocks {
			refused = refused || (b.Type == "tool_result" && b.IsError)
		}
	}
	if !refused {
		t.Fatal("Claude Code did not record the write as refused")
	}
}

// A session that asks for permission shows on the home list and in the inbox with Allow and
// Deny; Allow there runs the command without opening the session.
func TestE2EClaudePermissionFromHome(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:HOME-1", call(bash("touch from-home.txt", "建一个文件")), say("好了"))
	rig.claude.Script("E2E:HOME-2", call(bash("touch from-inbox.txt", "再建一个")), say("好了"))
	dir := e.workdir("home")
	addr := e.claude(dir, 100, 40)
	e.startApp()
	e.must(20*time.Second, "the home list shows the session", func() bool { return e.h.Exists("id:session-row-" + e2eKey(addr)) })
	if _, err := e.client.Send(e.ctx, addr, "建文件 E2E:HOME-1"); err != nil {
		t.Fatal(err)
	}
	allow, deny := "id:approve-allow-"+e2eKey(addr), "id:approve-deny-"+e2eKey(addr)
	e.must(30*time.Second, "the home list offers Allow and Deny", func() bool { return e.h.Exists(allow) && e.h.Exists(deny) })
	e.must(5*time.Second, "the card says what is asked", func() bool { return e.sees("touch from-home.txt") })
	e.must(20*time.Second, "the card has read the dialog", func() bool { return e.h.Exists("id:approve-expand-" + e2eKey(addr)) })
	e.pause()
	e.h.Press(allow)
	e.must(15*time.Second, "the command runs", func() bool { return fileExists(filepath.Join(dir, "from-home.txt")) })
	e.must(15*time.Second, "the card leaves the home list", func() bool { return !e.h.Exists(allow) })

	// The same from the inbox tab, this time with Deny.
	e.must(15*time.Second, "Claude Code comes to rest", func() bool { return e.rests(addr) })
	if _, err := e.client.Send(e.ctx, addr, "再建 E2E:HOME-2"); err != nil {
		t.Fatal(err)
	}
	e.must(30*time.Second, "Claude Code stops to ask again", func() bool { return e.state(addr) == "blocked" })
	e.h.Press("id:tab-inbox")
	e.must(15*time.Second, "the inbox offers Allow and Deny", func() bool {
		return e.h.Exists("id:screen-inbox") && e.h.Exists(deny) && e.sees("touch from-inbox.txt")
	})
	e.h.Press(deny)
	e.must(15*time.Second, "Claude Code comes to rest", func() bool { return e.rests(addr) })
	e.must(15*time.Second, "the card leaves the inbox", func() bool { return !e.h.Exists(deny) })
	if fileExists(filepath.Join(dir, "from-inbox.txt")) {
		t.Fatal("the command ran although the inbox said deny")
	}
}

// Two permission requests in a row: the card must change to the second one, not keep (or
// answer) the first.
func TestE2EClaudePermissionsInARow(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	rig.claude.Script("E2E:ROW-1",
		call(bash("touch one.txt", "第一个")),
		call(bash("touch two.txt", "第二个")),
		say("两个都处理了 eps-5"))
	dir := e.workdir("row")
	addr := e.claude(dir, 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("建两个 E2E:ROW-1")
	e.waitCard(addr, "claude", "permission-first")
	e.must(5*time.Second, "the card shows the first command", func() bool { return e.h.Exists(e2eCard(addr) + " >> text:touch one.txt") })
	e.dialogRead(addr)
	e.choose(addr, tr().AgentPromptAllowOnce())
	e.must(15*time.Second, "the first command runs", func() bool { return fileExists(filepath.Join(dir, "one.txt")) })
	e.must(30*time.Second, "the card shows the second command", func() bool { return e.h.Exists(e2eCard(addr) + " >> text:touch two.txt") })
	e.dialogRead(addr)
	if fileExists(filepath.Join(dir, "two.txt")) {
		t.Fatal("the second command ran on the first one's allow")
	}
	e.choose(addr, tr().AgentPromptAllowOnce())
	e.must(15*time.Second, "the second command runs", func() bool { return fileExists(filepath.Join(dir, "two.txt")) })
	e.must(15*time.Second, "the answer shows", func() bool { return e.sees("两个都处理了 eps-5") })
}

// Claude Code asks one question with options; pressing an option answers it.
func TestE2EClaudeQuestionSingle(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:ASK-1", call(ask(question("数据库", "用哪个数据库？", false, "SQLite", "Postgres", "MySQL"))), say("那就用它 zeta-6"))
	addr := e.claude(e.workdir("ask"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("问我 E2E:ASK-1")
	e.waitCard(addr, "claude", "question-single")
	e.must(5*time.Second, "the card shows the question and its options", func() bool {
		return e.h.Exists(e2eCard(addr)+" >> text:用哪个数据库？") && e.h.Exists(e2eCard(addr)+" >> role:button Postgres") && e.h.Exists(e2eCard(addr)+" >> role:button MySQL")
	})
	e.choose(addr, "Postgres")
	e.must(20*time.Second, "Claude Code goes on with the answer", func() bool { return e.sees("那就用它 zeta-6") })
	e.cardGone(addr)
	res, ok := rig.claude.ToolResult("E2E:ASK-1", "AskUserQuestion")
	if !ok || res.IsError || !strings.Contains(res.Text, "Postgres") || strings.Contains(res.Text, "SQLite") || strings.Contains(res.Text, "MySQL") {
		t.Fatalf("Claude Code got the answer %+v (found %t), want Postgres alone", res, ok)
	}
}

// A question that takes several answers: tick two, submit, and Claude Code gets those two.
func TestE2EClaudeQuestionMulti(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:MULTI-1", call(ask(question("功能", "要哪些功能？", true, "登录", "搜索", "导出", "通知"))), say("记下了 eta-7"))
	addr := e.claude(e.workdir("multi"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("问我 E2E:MULTI-1")
	e.waitCard(addr, "claude", "question-multi")
	e.choose(addr, "搜索")
	e.choose(addr, "通知")
	e.h.Press("id:prompt-multi-submit-" + e2eKey(addr))
	e.answerReview(addr, "claude")
	e.must(20*time.Second, "Claude Code goes on with the answers", func() bool { return e.sees("记下了 eta-7") })
	res, ok := rig.claude.ToolResult("E2E:MULTI-1", "AskUserQuestion")
	if !ok || res.IsError || !strings.Contains(res.Text, "搜索") || !strings.Contains(res.Text, "通知") || strings.Contains(res.Text, "登录") || strings.Contains(res.Text, "导出") {
		t.Fatalf("Claude Code got the answer %+v (found %t), want 搜索 and 通知", res, ok)
	}
}

// Several questions at once: answer each in turn, confirm on the review page.
func TestE2EClaudeQuestionSeveral(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	rig.claude.Script("E2E:SEVERAL-1", call(ask(
		question("数据库", "用哪个数据库？", false, "SQLite", "Postgres"),
		question("功能", "要哪些功能？", true, "登录", "搜索", "导出"),
		question("部署", "部署到哪里？", false, "本机", "云上"),
	)), say("三个都收到了 theta-8"))
	addr := e.claude(e.workdir("several"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("问我 E2E:SEVERAL-1")
	e.waitCard(addr, "claude", "question-several-1")
	e.must(5*time.Second, "the card shows the first question", func() bool { return e.h.Exists(e2eCard(addr) + " >> text:用哪个数据库？") })
	e.choose(addr, "SQLite")
	e.must(15*time.Second, "the card moves to the second question", func() bool { return e.h.Exists(e2eCard(addr) + " >> text:要哪些功能？") })
	e.capture(addr, "claude", "question-several-2")
	e.choose(addr, "登录")
	e.choose(addr, "导出")
	e.h.Press("id:prompt-multi-submit-" + e2eKey(addr))
	e.must(15*time.Second, "the card moves to the third question", func() bool { return e.h.Exists(e2eCard(addr) + " >> text:部署到哪里？") })
	e.choose(addr, "云上")
	e.answerReview(addr, "claude")
	e.must(20*time.Second, "Claude Code goes on with the answers", func() bool { return e.sees("三个都收到了 theta-8") })
	res, ok := rig.claude.ToolResult("E2E:SEVERAL-1", "AskUserQuestion")
	if !ok || res.IsError {
		t.Fatalf("Claude Code got %+v (found %t)", res, ok)
	}
	for _, want := range []string{"SQLite", "登录", "导出", "云上"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("the answers Claude Code got lack %q: %s", want, res.Text)
		}
	}
	for _, not := range []string{"Postgres", "搜索", "本机"} {
		if strings.Contains(res.Text, not) {
			t.Errorf("the answers Claude Code got hold %q, which was not chosen: %s", not, res.Text)
		}
	}
}

// An answer typed in the card's own field, instead of one of the options.
func TestE2EClaudeQuestionTyped(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:TYPED-1", call(ask(question("名字", "项目叫什么？", false, "甲", "乙"))), say("好名字 iota-9"))
	addr := e.claude(e.workdir("typed"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("问我 E2E:TYPED-1")
	e.waitCard(addr, "claude", "question-typed")
	e.h.Type("id:prompt-other-input-"+e2eKey(addr), "叫 蓝鲸-42")
	e.h.Press("id:prompt-other-submit-" + e2eKey(addr))
	e.must(20*time.Second, "Claude Code goes on with the answer", func() bool { return e.sees("好名字 iota-9") })
	res, ok := rig.claude.ToolResult("E2E:TYPED-1", "AskUserQuestion")
	if !ok || res.IsError || !strings.Contains(res.Text, "叫 蓝鲸-42") {
		t.Fatalf("Claude Code got the answer %+v (found %t), want the typed one", res, ok)
	}
}

// The question was already on Claude Code's screen before the app started: opening the session
// must show the card all the same. (The app meets the dialog with no status change to react to.)
func TestE2EClaudeQuestionAlreadyAsked(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:EARLY-1", call(ask(question("颜色", "用什么颜色？", false, "红", "绿"))), say("就用它 kappa-10"))
	addr := e.claude(e.workdir("early"), 100, 40)
	if _, err := e.client.Send(e.ctx, addr, "问我 E2E:EARLY-1"); err != nil {
		t.Fatal(err)
	}
	e.must(30*time.Second, "Claude Code stops to ask", func() bool { return e.state(addr) == "blocked" })
	time.Sleep(2 * time.Second)
	e.startApp()
	e.openSession(addr)
	e.waitCard(addr, "claude", "question-early")
	e.choose(addr, "绿")
	e.must(20*time.Second, "Claude Code goes on with the answer", func() bool { return e.sees("就用它 kappa-10") })
	if res, ok := rig.claude.ToolResult("E2E:EARLY-1", "AskUserQuestion"); !ok || !strings.Contains(res.Text, "绿") {
		t.Fatalf("Claude Code got the answer %+v (found %t)", res, ok)
	}
}

// Claude Code asks a question in the same breath as it runs other tools, and on a narrow
// terminal, as a phone gives it.
func TestE2EClaudeQuestionBesideTools(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	dir := e.workdir("beside")
	rig.claude.Script("E2E:BESIDE-1",
		call(mockBlock{Text: "我先看看目录，再问你一个问题。"}, tool("Read", map[string]any{"file_path": filepath.Join(dir, "none.txt")}), ask(question("方案", "走哪个方案？", false, "方案甲", "方案乙"))),
		say("按它来 lambda-11"))
	addr := e.claude(dir, 52, 30)
	e.startApp()
	e.openSession(addr)
	e.send("问我 E2E:BESIDE-1")
	e.waitCard(addr, "claude", "question-beside-tools-narrow")
	e.choose(addr, "方案乙")
	e.must(20*time.Second, "Claude Code goes on with the answer", func() bool { return e.sees("按它来 lambda-11") })
	if res, ok := rig.claude.ToolResult("E2E:BESIDE-1", "AskUserQuestion"); !ok || !strings.Contains(res.Text, "方案乙") {
		t.Fatalf("Claude Code got the answer %+v (found %t)", res, ok)
	}
}

// The card for a question must be there when the question is: a person who sees "could not
// read the dialog, retry or open the terminal" first takes the app for broken.
func TestE2EClaudeQuestionCardPromptly(t *testing.T) {
	knownIssue(t, "for the first 3 to 4 seconds of a Claude Code question the chat shows the \"could not read the options\" fallback instead of the question card")
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:PROMPT-1", call(ask(question("颜色", "用什么颜色？", false, "红", "绿"))), say("好"))
	addr := e.claude(e.workdir("promptly"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("问我 E2E:PROMPT-1")
	e.must(30*time.Second, "Claude Code stops to ask", func() bool { return e.state(addr) == "blocked" })
	start := time.Now()
	fallback := false
	e.must(20*time.Second, "the card shows", func() bool {
		fallback = fallback || e.h.Exists("id:chat-prompt-fallback-"+e2eKey(addr))
		return e.h.Exists(e2eCard(addr))
	})
	if took := time.Since(start); fallback || took > 1500*time.Millisecond {
		t.Fatalf("the question card took %s to show (fallback card shown meanwhile: %t)", took.Round(10*time.Millisecond), fallback)
	}
}

// Claude Code hands work to a subagent: the chat offers the subagent's own conversation, which
// shows what the subagent was asked and what it said.
func TestE2EClaudeSubagent(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	e.claudeWithSubagent("E2E:SUB-1", "E2E:SUBCHILD-1")
	e.must(10*time.Second, "the page shows what the subagent was asked", func() bool { return e.sees("看看目录里有什么") })
	e.must(30*time.Second, "the page shows what the subagent said", func() bool { return e.sees("子 agent 的回答 nu-13") })
	e.h.Press("id:subagent-chat-back")
	e.must(10*time.Second, "back leads to the parent's chat", func() bool {
		return !e.h.Exists("id:subagent-chat") && e.h.Exists("id:session-composer") && e.sees("已经派出去了 mu-12")
	})
}

// A subagent nobody opens: the parent's chat shows that it finished, what it said, and the
// answer Claude Code gives next.
func TestE2EClaudeSubagentResult(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	rig.claude.Script("E2E:SUBRES-1",
		call(tool("Agent", map[string]any{"description": "再查一次", "prompt": "再看一眼 E2E:SUBRESCHILD-1", "subagent_type": "general-purpose"})),
		say("又派出去了"), say("第二个子任务的结果也收到了 chi-22"))
	rig.claude.Script("E2E:SUBRESCHILD-1", say("第二个子 agent 的回答 psi-23").after(3*time.Second))
	addr := e.claude(e.workdir("subres"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("派一个 E2E:SUBRES-1")
	e.must(40*time.Second, "the parent's chat shows what the subagent said", func() bool { return e.sees("第二个子 agent 的回答 psi-23") })
	e.must(20*time.Second, "the parent's chat shows the answer that follows", func() bool { return e.sees("第二个子任务的结果也收到了 chi-22") })
}

// Back from a subagent's conversation, the parent's chat must show what happened meanwhile.
func TestE2EClaudeBackFromSubagent(t *testing.T) {
	knownIssue(t, "once a subagent's conversation has been opened, the parent's chat stops following Claude Code: back on it, what arrived meanwhile is missing, and later answers only show after the next message is sent")
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	e.claudeWithSubagent("E2E:SUBBACK-1", "E2E:SUBBACKCHILD-1")
	e.h.Press("id:subagent-chat-back")
	if !e.wait(30*time.Second, func() bool { return e.sees("子任务的结果收到了 xi-14") }) {
		t.Fatal("the parent's chat never showed the answer that followed the subagent's result")
	}
}

// claudeWithSubagent starts Claude Code, has it send a subagent off, and opens the subagent's
// conversation from the chat. The subagent answers after six seconds.
func (e *e2eRun) claudeWithSubagent(marker, child string) string {
	e.t.Helper()
	e.rig.claude.Script(marker,
		call(tool("Agent", map[string]any{"description": "查目录", "prompt": "看看目录里有什么 " + child, "subagent_type": "general-purpose"})),
		say("已经派出去了 mu-12"),
		say("子任务的结果收到了 xi-14"))
	e.rig.claude.Script(child, say("子 agent 的回答 nu-13").after(6*time.Second))
	addr := e.claude(e.workdir("sub"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("派个子任务 " + marker)
	e.must(30*time.Second, "the chat offers the subagent's conversation", func() bool { return e.sees(tr().SessionViewSubagentChat()) })
	e.h.Press("text:" + tr().SessionViewSubagentChat())
	e.must(10*time.Second, "the subagent's page opens", func() bool { return e.h.Exists("id:subagent-chat") })
	return addr
}

// The stop button interrupts a turn that is under way, and the chat takes the next message.
func TestE2EClaudeInterrupt(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:LONG-1", say("这句话不该出现 omicron-15").after(40*time.Second))
	addr := e.claude(e.workdir("stop"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("慢慢想 E2E:LONG-1")
	e.must(20*time.Second, "Claude Code is working", func() bool { return e.state(addr) == "working" })
	e.must(10*time.Second, "the stop button shows", func() bool { return e.h.Exists("id:session-interrupt-btn") })
	e.pause()
	e.h.Press("id:session-interrupt-btn")
	e.must(15*time.Second, "Claude Code stops", func() bool { return e.rests(addr) })
	if e.sees("这句话不该出现") {
		t.Fatal("the interrupted answer showed all the same")
	}
	rig.claude.Script("E2E:LONG-2", say("停下之后还能聊 pi-16"))
	e.send("换个问题 E2E:LONG-2")
	e.must(20*time.Second, "the next answer shows", func() bool { return e.sees("停下之后还能聊 pi-16") })
}

// A message sent while Claude Code is still working waits its turn and then goes in, once.
func TestE2EClaudeSendWhileWorking(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	rig.claude.Script("E2E:BUSY-0", say("热身完了 rho-16"))
	rig.claude.Script("E2E:BUSY-1", say("第一件事做完了 rho-17").after(8*time.Second))
	rig.claude.Script("E2E:BUSY-2", say("第二件事也做完了 sigma-18"))
	addr := e.claude(e.workdir("busy"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("热身 E2E:BUSY-0")
	e.must(20*time.Second, "the first answer shows", func() bool { return e.sees("热身完了 rho-16") && e.rests(addr) })
	e.send("第一件 E2E:BUSY-1")
	e.must(20*time.Second, "Claude Code is working", func() bool { return e.state(addr) == "working" })
	e.pause()
	e.send("第二件 E2E:BUSY-2")
	e.must(40*time.Second, "both answers show", func() bool {
		return e.sees("第一件事做完了 rho-17") && e.sees("第二件事也做完了 sigma-18")
	})
	e.must(10*time.Second, "Claude Code comes to rest", func() bool { return e.rests(addr) })
	all := strings.Join(rig.claude.UserTexts("E2E:BUSY-2"), "\n")
	if strings.Count(all, "第一件 E2E:BUSY-1") != 1 || strings.Count(all, "第二件 E2E:BUSY-2") != 1 {
		t.Fatalf("each message must reach Claude Code once; it holds %q", rig.claude.UserTexts("E2E:BUSY-2"))
	}
}

// The same while Claude Code is still on the first task of a new session.
func TestE2EClaudeSendDuringFirstTurn(t *testing.T) {
	knownIssue(t, "a message sent while Claude Code works on the first task of a new session is not delivered: after 5 seconds the app says the core is unavailable (hc 0.1.23 answers \"still starting: its output has not settled\")")
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	rig.claude.Script("E2E:FIRST-1", say("第一件事做完了").after(8*time.Second))
	rig.claude.Script("E2E:FIRST-2", say("第二件事也做完了 upsilon-20"))
	addr := e.claude(e.workdir("first"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("第一件 E2E:FIRST-1")
	e.must(20*time.Second, "Claude Code is working", func() bool { return e.state(addr) == "working" })
	e.pause()
	e.send("第二件 E2E:FIRST-2")
	if !e.wait(40*time.Second, func() bool { return e.sees("第二件事也做完了 upsilon-20") }) {
		t.Fatalf("the second message never got its answer; the app said %q", e.toasts)
	}
}

// A new Claude Code session started from the app's own sheet, with a folder and a first task.
func TestE2EClaudeNewSession(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 120*time.Second)
	rig.claude.Script("E2E:NEW-1", say("新会话收到任务了 tau-19"))
	dir := e.workdir("new")
	e.startApp()
	e.must(20*time.Second, "the home screen shows", func() bool { return e.h.Exists("id:fab-new-session") })
	e.h.Press("id:fab-new-session")
	e.must(10*time.Second, "the sheet offers the core's templates", func() bool { return e.h.Exists("id:tpl-chip-e2e-claude") })
	e.h.Press("id:tpl-chip-e2e-claude")
	e.h.Type("id:new-session-cwd", dir)
	e.h.Type("id:new-session-name", "e2e-new-claude")
	e.h.Type("id:new-session-prompt", "开工 E2E:NEW-1")
	e.h.Press("id:new-session-submit")
	e.must(60*time.Second, "the new session's chat shows the answer", func() bool { return e.sees("新会话收到任务了 tau-19") })
	list, err := e.client.List(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, term := range list.Terminals {
		if term.Name == "e2e-new-claude" {
			found = true
			e.mine = append(e.mine, term.Address)
			if term.Cwd != dir {
				t.Errorf("the new session runs in %q, want %q", term.Cwd, dir)
			}
		}
	}
	if !found {
		t.Fatal("the core has no terminal by the name typed in the sheet")
	}
	if texts := rig.claude.UserTexts("E2E:NEW-1"); len(texts) != 1 {
		t.Fatalf("the first task reached Claude Code as %q", texts)
	}
}

// The terminal page's input bar: a line typed there and sent is a message to Claude Code.
func TestE2EClaudeSendFromTerminal(t *testing.T) {
	rig := e2eStart(t, "claude")
	e := rig.begin(t, 90*time.Second)
	rig.claude.Script("E2E:VT-1", say("终端里发的也收到了 omega-24"))
	addr := e.claude(e.workdir("vt"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.sendFromTerminal("终端里发 E2E:VT-1")
	if !e.wait(15*time.Second, func() bool { return len(rig.claude.Requests("E2E:VT-1")) > 0 }) {
		t.Fatalf("the line never reached Claude Code as a message. Its screen:\n%s", e.coreScreen(addr))
	}
	if texts := rig.claude.UserTexts("E2E:VT-1"); len(texts) != 1 {
		t.Fatalf("the line reached Claude Code as %q", texts)
	}
}
