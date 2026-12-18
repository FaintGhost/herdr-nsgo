package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests drive the app against the real Codex.

// shell is Codex's call to run a command outside its sandbox, which is what makes it ask.
func shell(command, why string) mockBlock {
	return tool("exec_command", map[string]any{"cmd": command, "sandbox_permissions": "require_escalated", "justification": why})
}

// For Codex's approval dialog the card lists the dialog's own choices: "Yes, proceed", "Yes,
// and don't ask again for …" and "No, and tell Codex what to do differently".
func codexYes(addr string) string { return "id:prompt-opt-" + e2eKey(addr) + "-0" }
func codexNo(addr string) string  { return "id:prompt-opt-" + e2eKey(addr) + "-2" }

// A message typed in the app reaches Codex once, and its answer shows in the chat.
func TestE2ECodexChat(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 90*time.Second)
	rig.codex.Script("E2E:CXCHAT-1", say("Codex 的第一句回答 cx-alpha-1"))
	addr := e.codex(e.workdir("cxchat"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.must(5*time.Second, "the session opens as a chat", func() bool { return e.h.Exists("id:session-mode-chat") })
	e.send("你好 E2E:CXCHAT-1")
	e.must(20*time.Second, "Codex asks the model", func() bool { return len(rig.codex.Requests("E2E:CXCHAT-1")) > 0 })
	e.must(20*time.Second, "the answer shows in the chat", func() bool { return e.sees("Codex 的第一句回答 cx-alpha-1") })
	e.must(10*time.Second, "Codex comes to rest", func() bool { return e.rests(addr) })
	texts := rig.codex.UserTexts("E2E:CXCHAT-1")
	if n := strings.Count(strings.Join(texts, "\n"), "你好 E2E:CXCHAT-1"); n != 1 || len(texts) != 1 {
		t.Fatalf("the message reached Codex %d times, as %q", n, texts)
	}

	rig.codex.Script("E2E:CXCHAT-2", say("Codex 的第二句回答 cx-beta-2"))
	e.send("再来 E2E:CXCHAT-2")
	e.must(20*time.Second, "the second answer shows", func() bool { return e.sees("Codex 的第二句回答 cx-beta-2") })
	if texts := rig.codex.UserTexts("E2E:CXCHAT-2"); len(texts) != 2 {
		t.Fatalf("after two messages Codex holds %q", texts)
	}
}

// Codex asks to run a command; "allow once" on the chat's card runs it.
func TestE2ECodexApproveAllow(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 90*time.Second)
	dir := e.workdir("cxallow")
	rig.codex.Script("E2E:CXALLOW-1", call(shell("touch made.txt", "建一个文件")), say("文件建好了 cx-gamma-3"))
	addr := e.codex(dir, 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("建文件 E2E:CXALLOW-1")
	e.waitCard(addr, "codex", "approve-command")
	e.must(5*time.Second, "the card shows the command", func() bool { return e.h.Exists(e2eCard(addr) + " >> text:touch made.txt") })
	e.dialogRead(addr)
	if fileExists(filepath.Join(dir, "made.txt")) {
		t.Fatal("the command ran before anyone allowed it")
	}
	e.h.Press(codexYes(addr))
	e.must(15*time.Second, "the command runs", func() bool { return fileExists(filepath.Join(dir, "made.txt")) })
	e.must(15*time.Second, "Codex goes on to its answer", func() bool { return e.sees("文件建好了 cx-gamma-3") })
	e.cardGone(addr)
	if out, ok := rig.codex.ToolOutput("E2E:CXALLOW-1", "exec_command"); !ok {
		t.Fatalf("Codex never reported the command's result to the model (got %q)", out)
	}
}

// "Deny" on the card stops the command, and the chat carries on.
func TestE2ECodexApproveDeny(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 90*time.Second)
	dir := e.workdir("cxdeny")
	rig.codex.Script("E2E:CXDENY-1", call(shell("touch secret.txt", "建一个文件")), say("建好了"))
	addr := e.codex(dir, 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("建文件 E2E:CXDENY-1")
	e.waitCard(addr, "codex", "approve-command-deny")
	e.dialogRead(addr)
	e.h.Press(codexNo(addr))
	e.cardGone(addr)
	e.must(15*time.Second, "Codex comes to rest", func() bool { return e.rests(addr) })
	if fileExists(filepath.Join(dir, "secret.txt")) {
		t.Fatal("the command ran although the card said deny")
	}
	rig.codex.Script("E2E:CXDENY-2", say("好的，不建了 cx-delta-4"))
	e.send("算了 E2E:CXDENY-2")
	e.must(20*time.Second, "the next answer shows", func() bool { return e.sees("好的，不建了 cx-delta-4") })
}

// A Codex session that asks for approval shows on the home list, and can be answered there.
func TestE2ECodexApproveFromHome(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 90*time.Second)
	rig.codex.Script("E2E:CXHOME-1", call(shell("touch from-home.txt", "建一个文件")), say("好了"))
	dir := e.workdir("cxhome")
	addr := e.codex(dir, 100, 40)
	e.startApp()
	e.must(20*time.Second, "the home list shows the session", func() bool { return e.h.Exists("id:session-row-" + e2eKey(addr)) })
	if _, err := e.client.Send(e.ctx, addr, "建文件 E2E:CXHOME-1"); err != nil {
		t.Fatal(err)
	}
	e.must(30*time.Second, "Codex stops to ask", func() bool { return e.state(addr) == "blocked" })
	e.capture(addr, "codex", "approve-from-home")
	allow, expand := "id:approve-allow-"+e2eKey(addr), "id:approve-expand-"+e2eKey(addr)
	e.must(20*time.Second, "the home list offers Allow, and the dialog's own choices", func() bool { return e.h.Exists(allow) && e.h.Exists(expand) })
	e.h.Press(expand)
	e.must(5*time.Second, "opened up, the card says what is asked", func() bool { return e.sees("Yes, proceed (y)") })
	e.pause()
	e.h.Press(allow)
	e.must(15*time.Second, "the command runs", func() bool { return fileExists(filepath.Join(dir, "from-home.txt")) })
	e.must(15*time.Second, "the card leaves the home list", func() bool { return !e.h.Exists(allow) })
}

// A message sent while Codex is still working waits its turn and then goes in, once.
func TestE2ECodexSendWhileWorking(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 120*time.Second)
	rig.codex.Script("E2E:CXBUSY-0", say("热身完了 cx-6"))
	rig.codex.Script("E2E:CXBUSY-1", say("第一件事做完了 cx-7").after(8*time.Second))
	rig.codex.Script("E2E:CXBUSY-2", say("第二件事也做完了 cx-8"))
	addr := e.codex(e.workdir("cxbusy"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("热身 E2E:CXBUSY-0")
	e.must(30*time.Second, "the first answer shows", func() bool { return e.sees("热身完了 cx-6") && e.rests(addr) })
	e.send("第一件 E2E:CXBUSY-1")
	e.must(20*time.Second, "Codex is working", func() bool { return e.state(addr) == "working" })
	e.pause()
	e.send("第二件 E2E:CXBUSY-2")
	e.must(50*time.Second, "both answers show", func() bool {
		return e.sees("第一件事做完了 cx-7") && e.sees("第二件事也做完了 cx-8")
	})
	e.must(10*time.Second, "Codex comes to rest", func() bool { return e.rests(addr) })
	all := strings.Join(rig.codex.UserTexts("E2E:CXBUSY-2"), "\n")
	if strings.Count(all, "第一件 E2E:CXBUSY-1") != 1 || strings.Count(all, "第二件 E2E:CXBUSY-2") != 1 {
		t.Fatalf("each message must reach Codex once; it holds %q", rig.codex.UserTexts("E2E:CXBUSY-2"))
	}
}

// The stop button interrupts Codex, and the chat takes the next message.
func TestE2ECodexInterrupt(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 120*time.Second)
	rig.codex.Script("E2E:CXLONG-0", say("热身完了 cx-9"))
	rig.codex.Script("E2E:CXLONG-1", say("这句话不该出现 cx-10").after(40*time.Second))
	addr := e.codex(e.workdir("cxstop"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.send("热身 E2E:CXLONG-0")
	e.must(30*time.Second, "the first answer shows", func() bool { return e.sees("热身完了 cx-9") && e.rests(addr) })
	e.send("慢慢想 E2E:CXLONG-1")
	e.must(20*time.Second, "Codex is working", func() bool { return e.state(addr) == "working" })
	e.must(10*time.Second, "the stop button shows", func() bool { return e.h.Exists("id:session-interrupt-btn") })
	e.pause()
	e.h.Press("id:session-interrupt-btn")
	e.must(15*time.Second, "Codex stops", func() bool { return e.rests(addr) })
	if e.sees("这句话不该出现") {
		t.Fatal("the interrupted answer showed all the same")
	}
	rig.codex.Script("E2E:CXLONG-2", say("停下之后还能聊 cx-11"))
	e.send("换个问题 E2E:CXLONG-2")
	e.must(30*time.Second, "the next answer shows", func() bool { return e.sees("停下之后还能聊 cx-11") })
}

// Two Codex sessions in one folder: each chat shows its own conversation and not the other's.
func TestE2ECodexTwoInOneFolder(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 150*time.Second)
	rig.codex.Script("E2E:CXTWO-A", say("这是甲会话的回答 cx-12"))
	rig.codex.Script("E2E:CXTWO-B", say("这是乙会话的回答 cx-13"))
	dir := e.workdir("cxtwo")
	a := e.codex(dir, 100, 40)
	b := e.codex(dir, 100, 40)
	e.startApp()
	e.openSession(a)
	e.send("甲的任务 E2E:CXTWO-A")
	e.must(30*time.Second, "the first session's answer shows in its chat", func() bool { return e.sees("这是甲会话的回答 cx-12") })
	e.h.Press("id:session-back-btn")
	e.openSession(b)
	e.toChat()
	if e.sees("这是甲会话的回答 cx-12") {
		t.Fatal("the second session's chat shows the first session's conversation")
	}
	e.send("乙的任务 E2E:CXTWO-B")
	e.must(30*time.Second, "the second session's answer shows in its chat", func() bool { return e.sees("这是乙会话的回答 cx-13") })
	if e.sees("这是甲会话的回答 cx-12") {
		t.Fatal("the second session's chat shows the first session's answer as well")
	}
	e.h.Press("id:session-back-btn")
	e.openSession(a)
	e.must(20*time.Second, "back on the first session, its own conversation shows", func() bool { return e.sees("这是甲会话的回答 cx-12") })
	if e.wait(25*time.Second, func() bool { return e.sees("这是乙会话的回答 cx-13") }) {
		t.Fatal("the first session's chat turned into the second session's conversation")
	}
}

// A new session started from the app with the core's Codex template takes its first task.
func TestE2ECodexNewSession(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 120*time.Second)
	rig.codex.Script("E2E:CXNEW-1", say("新会话收到任务了 cx-14"))
	dir := e.workdir("cxnew")
	e.startApp()
	e.must(20*time.Second, "the home screen shows", func() bool { return e.h.Exists("id:fab-new-session") })
	e.h.Press("id:fab-new-session")
	e.must(10*time.Second, "the sheet offers the core's templates", func() bool { return e.h.Exists("id:tpl-chip-e2e-codex") })
	e.h.Press("id:tpl-chip-e2e-codex")
	e.h.Type("id:new-session-cwd", dir)
	e.h.Type("id:new-session-name", "e2e-new-codex")
	e.h.Type("id:new-session-prompt", "开工 E2E:CXNEW-1")
	e.h.Press("id:new-session-submit")
	e.must(60*time.Second, "the new session's chat shows the answer", func() bool { return e.sees("新会话收到任务了 cx-14") })
	list, err := e.client.List(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range list.Terminals {
		if term.Name == "e2e-new-codex" {
			e.mine = append(e.mine, term.Address)
		}
	}
	if texts := rig.codex.UserTexts("E2E:CXNEW-1"); len(texts) != 1 {
		t.Fatalf("the first task reached Codex as %q", texts)
	}
}

// The terminal page's input bar: a line typed there and sent is a message to Codex.
func TestE2ECodexSendFromTerminal(t *testing.T) {
	knownIssue(t, "a line sent from the terminal page's input bar is typed into Codex's box but not submitted; only a separate press of the ↵ key sends it")
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 90*time.Second)
	rig.codex.Script("E2E:CXVT-1", say("终端里发的也收到了 cx-15"))
	addr := e.codex(e.workdir("cxvt"), 100, 40)
	e.startApp()
	e.openSession(addr)
	e.sendFromTerminal("终端里发 E2E:CXVT-1")
	if !e.wait(15*time.Second, func() bool { return len(rig.codex.Requests("E2E:CXVT-1")) > 0 }) {
		t.Fatalf("the line never reached Codex as a message. Its screen:\n%s", e.coreScreen(addr))
	}
}

// codexThread is the id of the rig's Codex thread by that name, from Codex's own index.
func (e *e2eRun) codexThread(name string) string {
	e.t.Helper()
	id := ""
	e.must(10*time.Second, "Codex lists the thread "+name, func() bool {
		raw, _ := os.ReadFile(filepath.Join(e.rig.home, ".codex", "session_index.jsonl"))
		for _, line := range strings.Split(string(raw), "\n") {
			var entry struct {
				ID   string `json:"id"`
				Name string `json:"thread_name"`
			}
			if json.Unmarshal([]byte(line), &entry) == nil && entry.Name == name {
				id = entry.ID
			}
		}
		return id != ""
	})
	return id
}

// A pane that resumed an older Codex thread, beside a busy Codex in the same folder: each
// chat shows its own thread. (The resumed pane writes nothing until its next message, which
// is what once sent both panes to the wrong conversation.)
func TestE2ECodexResumedBesideAnother(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 150*time.Second)
	rig.codex.Script("E2E:CXOLD-1", say("旧线程里的回答 cx-16"))
	rig.codex.Script("E2E:CXNEIGH-1", say("邻居线程里的回答 cx-17"))
	dir := e.workdir("cxresume")
	old := e.codex(dir, 100, 40)
	if _, err := e.client.Send(e.ctx, old, "旧线程 E2E:CXOLD-1"); err != nil {
		t.Fatal(err)
	}
	e.must(30*time.Second, "the old thread gets its answer", func() bool {
		return strings.Contains(e.coreScreen(old), "旧线程里的回答 cx-16") && e.rests(old)
	})
	thread := e.codexThread("线程 CXOLD-1")
	if _, err := e.client.Kill(e.ctx, old); err != nil {
		t.Fatal(err)
	}
	_ = e.client.Rm(e.ctx, old)

	neighbour := e.codex(dir, 100, 40)
	if _, err := e.client.Send(e.ctx, neighbour, "邻居 E2E:CXNEIGH-1"); err != nil {
		t.Fatal(err)
	}
	e.must(30*time.Second, "the neighbour gets its answer", func() bool {
		return strings.Contains(e.coreScreen(neighbour), "邻居线程里的回答 cx-17") && e.rests(neighbour)
	})
	resumed := e.codex(dir, 100, 40, "resume", thread)
	e.must(15*time.Second, "the resumed pane shows the old thread", func() bool {
		return strings.Contains(e.coreScreen(resumed), "旧线程里的回答 cx-16")
	})

	e.startApp()
	e.openSession(resumed)
	e.must(30*time.Second, "the resumed pane's chat shows the old thread", func() bool { return e.sees("旧线程里的回答 cx-16") })
	if e.sees("邻居线程里的回答 cx-17") {
		t.Fatal("the resumed pane's chat shows the neighbour's conversation")
	}
	e.h.Press("id:session-back-btn")
	e.openSession(neighbour)
	e.must(30*time.Second, "the neighbour's chat shows its own thread", func() bool { return e.sees("邻居线程里的回答 cx-17") })
	if e.sees("旧线程里的回答 cx-16") {
		t.Fatal("the neighbour's chat shows the resumed thread")
	}
}

// Two Codex sessions in one folder that nothing tells apart (same thread name, same first
// words): the chat asks which conversation the pane is, and shows the one picked.
func TestE2ECodexPickSession(t *testing.T) {
	rig := e2eStart(t, "codex")
	e := rig.begin(t, 150*time.Second)
	const same = "请看一下这个目录里现在都有哪些文件再告诉我它们各自是做什么用的多谢 "
	rig.codex.Name("E2E:CXPICK-A", "同名线程")
	rig.codex.Name("E2E:CXPICK-B", "同名线程")
	rig.codex.Script("E2E:CXPICK-A", say("先开的那个会话的回答 cx-18"))
	rig.codex.Script("E2E:CXPICK-B", say("后开的那个会话的回答 cx-19"))
	dir := e.workdir("cxpick")
	first := e.codex(dir, 100, 40)
	second := e.codex(dir, 100, 40)
	for _, send := range []struct{ addr, marker, answer string }{
		{first, "E2E:CXPICK-A", "先开的那个会话的回答 cx-18"},
		{second, "E2E:CXPICK-B", "后开的那个会话的回答 cx-19"},
	} {
		if _, err := e.client.Send(e.ctx, send.addr, same+send.marker); err != nil {
			t.Fatal(err)
		}
		e.must(30*time.Second, "Codex answers "+send.marker, func() bool {
			return strings.Contains(e.coreScreen(send.addr), send.answer) && e.rests(send.addr)
		})
	}
	e.startApp()
	e.openSession(first)
	e.must(30*time.Second, "the chat asks which conversation this pane is", func() bool {
		return e.h.Exists("id:session-picker") && e.h.Exists("id:session-pick-0") && e.h.Exists("id:session-pick-1")
	})
	if e.sees("先开的那个会话的回答 cx-18") || e.sees("后开的那个会话的回答 cx-19") {
		t.Fatal("the chat shows a conversation before anyone picked one")
	}
	// The list is newest first, so the pane opened first is the second row.
	e.pause()
	e.h.Press("id:session-pick-1")
	e.must(20*time.Second, "the picked conversation shows", func() bool { return e.sees("先开的那个会话的回答 cx-18") })
	if e.h.Exists("id:session-picker") || e.sees("后开的那个会话的回答 cx-19") {
		t.Fatal("after the pick the chat still asks, or shows the other conversation")
	}
}
