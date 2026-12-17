package main

import (
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

// A long subagent chat scrolls all the way down: its last turn clears the phone's bottom edge (the
// navigation or gesture bar), which the session's own chat leaves to its composer.
func TestSubagentChatScrollsToItsLastLine(t *testing.T) {
	p := openChatPane(t, nil)
	p.h.SetEnvironment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, SafeArea: core.Edges{Top: 32, Bottom: 48}})
	p.h.Settle()
	const session = "/Users/dev/.claude/projects/-Volumes-ExternalSSD-workspace-app/s1.jsonl"
	const id = "aba283092586a04de"
	be := p.app.TranscriptBackend().(*fakeTranscriptBackend)
	lines := []string{`{"type":"user","isSidechain":true,"uuid":"s0","message":{"role":"user","content":"Design the audit log."}}`}
	for i := 1; i <= 40; i++ {
		text := fmt.Sprintf("Step %d of the audit log design, with enough words to wrap onto a second line on a phone.", i)
		if i == 40 {
			text = "LAST-LINE of the subagent."
		}
		lines = append(lines, fmt.Sprintf(`{"type":"assistant","isSidechain":true,"uuid":"s%d","message":{"id":"sm%d","role":"assistant","content":[{"type":"text","text":%q}]}}`, i, i, text))
	}
	be.mu.Lock()
	be.files["::"+session] = []string{`{"type":"user","uuid":"u0","message":{"role":"user","content":"add an audit log"}}`}
	be.files["::"+subagentTranscriptPath(session, id)] = lines
	be.mu.Unlock()
	parent := p.ui.activeChat.Get()
	parent.mu.Lock()
	parent.resolvedPath, parent.format, parent.lastLine = session, FormatClaude, 0
	parent.mu.Unlock()

	p.h.Post(func() { p.ui.openSubagent(id, "Design the audit log") })
	if !p.until(func() bool { return p.h.Exists("text:LAST-LINE of the subagent.") }) {
		t.Fatal("the subagent chat never showed its last line")
	}
	// The chat opens at its end; that end is as far as the reader can drag.
	sv := p.h.Find("id:subagent-chat >> id:chat-transcript-scroll")
	if sv.Offset.Y+sv.Frame.Size.Height < sv.Content.Height-1 {
		t.Fatalf("the subagent chat opened at %.0f of %.0f, not at its end", sv.Offset.Y, sv.Content.Height-sv.Frame.Size.Height)
	}
	// The whole last turn, its time and copy button included.
	last := p.h.Find("id:chat-assistant-sm40-txt-40-0").WindowFrame()
	win := p.h.Find("id:subagent-chat").WindowFrame()
	visibleBottom := win.Origin.Y + win.Size.Height - 48
	if bottom := last.Origin.Y + last.Size.Height; bottom > visibleBottom {
		t.Fatalf("the last line ends at %.0f, under the bottom edge at %.0f: the chat cannot be scrolled to its end", bottom, visibleBottom)
	}
}
