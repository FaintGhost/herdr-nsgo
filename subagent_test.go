package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// An Agent call learns its subagent from the structured toolUseResult Claude Code writes with its
// result, background ("async_launched") and foreground ("completed") alike, so the chat can open the
// subagent's own transcript from the call.
func TestClaudeAgentCallCarriesItsSubagentID(t *testing.T) {
	lines := []string{
		`{"type":"assistant","uuid":"a1","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"toolu_bg","name":"Agent","input":{"description":"Design and implement system audit log","subagent_type":"general-purpose","prompt":"…","run_in_background":"true"}},{"type":"tool_use","id":"toolu_fg","name":"Agent","input":{"description":"Find the callers","prompt":"…"}}]}}`,
		`{"type":"user","uuid":"u1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_bg","content":[{"type":"text","text":"Async agent launched successfully."}]}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"aba283092586a04de","description":"Design and implement system audit log"}}`,
		`{"type":"user","uuid":"u2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_fg","content":"Found 3 callers."}]},"toolUseResult":{"status":"completed","agentId":"a7f00c1d2e3b4a596","content":[]}}`,
		`{"type":"user","uuid":"u3","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_x","content":"ok"}]},"toolUseResult":"plain text result"}`,
	}
	got := map[string]string{}
	for _, it := range ParseTranscriptLinesAt(FormatClaude, lines, 1) {
		for _, tc := range it.Tools {
			got[tc.ID] = tc.AgentID
		}
	}
	if got["toolu_bg"] != "aba283092586a04de" || got["toolu_fg"] != "a7f00c1d2e3b4a596" {
		t.Fatalf("agent ids by call: %v", got)
	}
}

func subagentTestLines(prefix string, n int) []string {
	var out []string
	for i := 1; i <= n; i++ {
		out = append(out, fmt.Sprintf(`{"type":"assistant","isSidechain":true,"uuid":"%s-%d","message":{"id":"%s-m%d","role":"assistant","content":[{"type":"text","text":"%s step %d"}]}}`, prefix, i, prefix, i, prefix, i))
	}
	return out
}

// A subagent's chat reads its own file and stays on it: a failed read never sends it looking for the
// pane's session, whose transcript is the parent's.
func TestSubagentChatStaysOnItsFile(t *testing.T) {
	const session = "/Users/dev/.claude/projects/-Volumes-ExternalSSD-workspace-app/s1.jsonl"
	sub := subagentTranscriptPath(session, "aba283092586a04de")
	if sub != "/Users/dev/.claude/projects/-Volumes-ExternalSSD-workspace-app/s1/subagents/agent-aba283092586a04de.jsonl" {
		t.Fatalf("subagent path %q", sub)
	}
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	be := &fakeTranscriptBackend{
		terms: map[TermKey]AggregatedTerminal{key: {Key: key, Terminal: hc.Terminal{
			Address:    "t1",
			Cwd:        "/Volumes/ExternalSSD/workspace/app",
			State:      "live",
			Foreground: &hc.Foreground{PID: 34488, Name: "2.1.330", Cwd: "/Volumes/ExternalSSD/workspace/app", Argv: []string{"claude"}},
			Status:     &hc.Status{App: "claude-code", State: "working"},
		}}},
		files: map[string][]string{
			"::/Users/dev/.claude/sessions/34488.json": {`{"pid":34488,"sessionId":"s1","cwd":"/Volumes/ExternalSSD/workspace/app"}`},
			"::" + session: subagentTestLines("parent", 3),
			"::" + sub:     subagentTestLines("sub", 4),
		},
	}
	c := NewSubagentChatController(nil, key, be, sub, "")
	ctx := context.Background()
	if err := c.RefreshSync(ctx); err != nil {
		t.Fatal(err)
	}
	texts := func() string {
		var b strings.Builder
		for _, it := range c.Items() {
			b.WriteString(it.Text + ";")
		}
		return b.String()
	}
	if got := texts(); !strings.Contains(got, "sub step 4") || strings.Contains(got, "parent") {
		t.Fatalf("subagent chat shows %q", got)
	}
	be.mu.Lock()
	delete(be.files, "::"+sub)
	be.mu.Unlock()
	for range 3 {
		_ = c.RefreshSync(ctx)
	}
	c.mu.Lock()
	path := c.resolvedPath
	c.mu.Unlock()
	if path != sub {
		t.Fatalf("after its file went missing the subagent chat reads %q", path)
	}
	if got := texts(); !strings.Contains(got, "sub step 4") || strings.Contains(got, "parent") {
		t.Fatalf("after its file went missing the subagent chat shows %q", got)
	}
	if !c.shouldPollWorking() {
		t.Fatal("an open subagent chat should keep following its file")
	}
}

// A working record can be opened when its subagent has a transcript; a background shell has none.
func TestSubagentTranscriptProbe(t *testing.T) {
	const session = "/home/u/.claude/projects/p/s1.jsonl"
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	be := &fakeTranscriptBackend{files: map[string][]string{
		"::" + subagentTranscriptPath(session, "aba283092586a04de"): subagentTestLines("sub", 1),
	}}
	c := NewChatSessionController(nil, key, be, nil, nil)
	c.resolvedPath, c.format = session, FormatClaude
	var opened string
	c.SetSubagentOpener(func(id, title string) { opened = id + "|" + title })
	if c.subagentOpener("aba283092586a04de", "Audit log") != nil {
		t.Fatal("tappable before the machine answered")
	}
	deadline := time.Now().Add(3 * time.Second)
	var open func()
	for open == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		open = c.subagentOpener("aba283092586a04de", "Audit log")
	}
	if open == nil {
		t.Fatal("the subagent with a transcript never became tappable")
	}
	open()
	if opened != "aba283092586a04de|Audit log" {
		t.Fatalf("opened %q", opened)
	}
	c.HasSubagentTranscript("b9uwq9wvj")
	time.Sleep(50 * time.Millisecond)
	if c.HasSubagentTranscript("b9uwq9wvj") || c.HasSubagentTranscript("../../etc/passwd") {
		t.Fatal("a shell or a bad id reads as a subagent")
	}
}

// From a session's chat the reader opens a subagent's own chat: from the pill of one at work and from
// the Agent call that started it. It reads the subagent's transcript, has no composer, and back
// returns to the session.
func TestOpenSubagentChat(t *testing.T) {
	p := openChatPane(t, nil)
	const session = "/Users/dev/.claude/projects/-Volumes-ExternalSSD-workspace-app/s1.jsonl"
	be := p.app.TranscriptBackend().(*fakeTranscriptBackend)
	be.mu.Lock()
	be.files["::"+session] = []string{
		`{"type":"user","uuid":"u0","message":{"role":"user","content":"add an audit log"}}`,
		`{"type":"assistant","uuid":"a1","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"toolu_sh","name":"Bash","input":{"command":"git status"}},{"type":"tool_use","id":"toolu_bg","name":"Agent","input":{"description":"Design the audit log","prompt":"…","run_in_background":"true"}}]}}`,
		`{"type":"user","uuid":"u1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_bg","content":"Async agent launched successfully."}]},"toolUseResult":{"isAsync":true,"status":"async_launched","agentId":"aba283092586a04de"}}`,
	}
	be.files["::"+subagentTranscriptPath(session, "aba283092586a04de")] = []string{
		`{"type":"user","isSidechain":true,"uuid":"s0","message":{"role":"user","content":"Design the audit log for the console."}}`,
		`{"type":"assistant","isSidechain":true,"uuid":"s1","message":{"id":"sm1","role":"assistant","content":[{"type":"text","text":"Reading the schema first."}]}}`,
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
				"b9uwq9wvj":         {App: "claude-code", State: "working", Title: "Run tests in background"},
			}
		}
	}
	p.app.aggTerms.Set(terms)

	// The Agent call shares a collapsed group with a command; the group still offers the chat.
	if !p.until(func() bool { return p.h.Exists("text:查看子 agent 对话 · Design the audit log") }) {
		t.Fatal("the Agent call never offered its subagent's chat")
	}
	open := func(sel string) {
		t.Helper()
		p.h.Press(sel)
		if !p.until(func() bool { return p.h.Exists("text:Reading the schema first.") }) {
			t.Fatalf("pressing %s never showed the subagent's transcript", sel)
		}
		// The subagent works, so it can be messaged, as in Claude Code's own terminal.
		if !p.h.Exists("id:subagent-message-bar") || p.h.Exists("text:子 agent · 只读") {
			t.Fatal("a working subagent's chat offers no way to message it")
		}
		if p.ui.subagentChat.Get().ctrl.pinned != true {
			t.Fatal("the subagent chat is not pinned to its file")
		}
		// Nothing of the session's can be reached under it: no composer, no interrupt, no reply.
		for _, sel := range []string{"id:chat-glass-composer", "text:add an audit log"} {
			if p.h.Exists(sel) {
				t.Fatalf("%s is reachable under the subagent chat", sel)
			}
		}
		p.h.Press("id:subagent-chat-back")
		if !p.until(func() bool { return !p.h.Exists("id:subagent-chat") }) {
			t.Fatal("back never closed the subagent chat")
		}
	}
	open("text:查看子 agent 对话 · Design the audit log")
	open("id:chat-subagent-aba283092586a04de")

	// Once it stops working, its chat is read-only.
	p.h.Press("id:chat-subagent-aba283092586a04de")
	if !p.until(func() bool { return p.h.Exists("id:subagent-chat") }) {
		t.Fatal("the pill did not open the subagent chat again")
	}
	done := slices.Clone(p.app.aggTerms.Get())
	for i := range done {
		if r, ok := done[i].Terminal.Records["aba283092586a04de"]; ok {
			recs := maps.Clone(done[i].Terminal.Records)
			r.State = "done"
			recs["aba283092586a04de"] = r
			done[i].Terminal.Records = recs
		}
	}
	p.app.aggTerms.Set(done)
	if !p.until(func() bool { return p.h.Exists("text:子 agent · 只读") && !p.h.Exists("id:subagent-message-bar") }) {
		t.Fatal("a finished subagent's chat still offers to message it")
	}
	p.app.aggTerms.Set(terms)
	p.h.Press("id:subagent-chat-back")
	p.h.Settle()

	// Switching to the terminal closes it, so it stops reading and the back key goes to the session.
	p.h.Press("id:chat-subagent-aba283092586a04de")
	if !p.until(func() bool { return p.h.Exists("id:subagent-chat") }) {
		t.Fatal("the pill did not open the subagent chat again")
	}
	sub := p.ui.subagentChat.Get().ctrl
	p.ui.setSessionMode("vt")
	p.h.Settle()
	if p.ui.subagentChat.Get() != nil || !sub.isClosed() {
		t.Fatal("the subagent chat stayed open behind the terminal")
	}
	p.ui.setSessionMode("chat")
	p.h.Settle()

	// A background shell has no transcript: pressing its pill opens nothing.
	p.h.Press("id:chat-subagent-b9uwq9wvj")
	p.h.Settle()
	if p.ui.subagentChat.Get() != nil {
		t.Fatal("a background shell opened a subagent chat")
	}
}
