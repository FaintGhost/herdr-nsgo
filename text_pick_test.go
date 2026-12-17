package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func pickTestApp(t *testing.T) *nsgotest.App {
	t.Helper()
	claudeKey := TermKey{InstanceID: "mac", Addr: "t1"}
	claudePath := "/Users/dev/.claude/projects/-Volumes-ExternalSSD-workspace-herdr-nsgo/live.jsonl"
	var uiRef *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		snaps := a.instances.Get()
		snaps[1].Terminals[0].Foreground = &hc.Foreground{PID: 34488, Name: "2.1.330", Cwd: "/Volumes/ExternalSSD/workspace/herdr-nsgo", Argv: []string{"claude"}}
		a.SeedSnapshots(snaps)
		a.SetTranscriptBackend(&fakeTranscriptBackend{
			terms: map[TermKey]AggregatedTerminal{claudeKey: {Key: claudeKey, Terminal: snaps[1].Terminals[0]}},
			files: map[string][]string{
				"::/Users/dev/.claude/sessions/34488.json": {`{"pid":34488,"sessionId":"live","cwd":"/Volumes/ExternalSSD/workspace/herdr-nsgo"}`},
				"::" + claudePath: {
					`{"type":"user","uuid":"u1","message":{"role":"user","content":"帮我看看部署脚本的报错"}}`,
					`{"type":"assistant","uuid":"a1","message":{"id":"m1","model":"claude-opus-4-7","role":"assistant","content":[{"type":"text","text":"报错来自 **deploy.sh** 第 12 行。"}]}}`,
				},
			},
		})
		a.transcriptResolver.SetHome("mac", "", "/Users/dev")
		node, ctrl := rootWithController(cx, a)
		uiRef = ctrl
		return node
	}, nsgotest.Size(390, 844))
	h.Press("id:session-row-mac::t1")
	_ = uiRef.activeChat.Get().RefreshSync(t.Context())
	h.Settle()
	return h
}

// Holding a message opens it in a sheet whose text field selects in part, and copies it whole.
func TestLongPressMessageOpensTextToSelect(t *testing.T) {
	h := pickTestApp(t)
	h.LongPress("id:chat-user-bubble-u1")
	h.Settle()
	if got := h.Find("id:text-pick-field").Text; got != "帮我看看部署脚本的报错" {
		t.Fatalf("the sheet shows %q", got)
	}
	h.Press("id:text-pick-copy-all")
	h.Settle()
	if h.Clipboard != "帮我看看部署脚本的报错" {
		t.Fatalf("copied %q", h.Clipboard)
	}
	if h.Exists("id:text-pick-field") {
		t.Fatal("the sheet stayed open after copying")
	}

	h.Advance(time.Second) // the sheet's exit
	h.LongPress("id:chat-assistant-m1-txt-1-0")
	h.Settle()
	if got := h.Find("id:text-pick-field").Text; !strings.Contains(got, "deploy.sh") {
		t.Fatalf("the reply's sheet shows %q", got)
	}
	h.Press("id:text-pick-close")
	h.Settle()
	if h.Exists("id:text-pick-field") {
		t.Fatal("closing left the sheet open")
	}
}

// Holding the terminal picks the lines around the finger, as drawn, for selecting.
func TestLongPressTerminalPicksItsLines(t *testing.T) {
	var st *SessionTerminal
	var picked string
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		st = NewSessionTerminal(cx, TermKey{InstanceID: "kr", Addr: "t9"}, 80, 24, true, nil, false)
		st.pickText = func(text string) { picked = text }
		return RenderSessionTerminalVisible(cx, st, LightPalette, LightVTPalette, func() float32 { return 12 }, func() bool { return true })
	}, nsgotest.Size(390, 844))
	var b strings.Builder
	for i := range 10 {
		fmt.Fprintf(&b, "line %d of the build log\r\n", i)
	}
	st.Feed([]byte(b.String()))
	h.Settle()
	h.LongPress("id:vt-press")
	if !strings.Contains(picked, "line 0 of the build log") || !strings.Contains(picked, "line 9 of the build log") {
		t.Fatalf("picked %q", picked)
	}
}

func TestVTPickTextKeepsLinesNearThePress(t *testing.T) {
	s := NewVTScreen(40, 10)
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, "row-%03d\r\n", i)
	}
	s.Write([]byte(b.String()))
	all := s.AllLines()
	rendered := min(len(all), maxVTCanvasRenderLines)
	// The press lands on the drawn line that reads row-100.
	at := -1
	for i, r := range all[len(all)-rendered:] {
		if rowToString(r) == "row-100" {
			at = i
		}
	}
	got := vtPickText(s, at)
	if !strings.Contains(got, "row-100") || !strings.Contains(got, "row-040") || strings.Contains(got, "row-039") || strings.Contains(got, "row-161") {
		t.Fatalf("picked the wrong lines: %q…", got[:min(len(got), 40)])
	}
}
