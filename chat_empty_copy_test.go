package main

import (
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// The empty chat card names which case the reader is in: an agent that has not been
// spoken to yet, or a shell, which never keeps a conversation.
func TestChatEmptyCardSaysWhichCase(t *testing.T) {
	for _, tc := range []struct {
		argv  []string
		title string
	}{
		{[]string{"claude"}, "还没有对话"},
		{[]string{"bash"}, "Shell 没有对话记录"},
	} {
		h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			a := NewApp(cx)
			term := AggregatedTerminal{
				Key:      TermKey{InstanceID: "local", Addr: "t1"},
				Terminal: hc.Terminal{Address: "t1", Argv: tc.argv},
			}
			ctrl := NewChatSessionController(cx, term.Key, nil, nil, nil)
			ctrl.source = SourceJSONL
			ctrl.rebuildMergedLocked()
			return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return term }, nil)
		}, nsgotest.Size(390, 844))
		h.Settle()
		h.Find("text:" + tc.title)
		if h.Exists("text:当前暂无结构化对话记录") {
			t.Fatalf("%v: still shows the old jargon title", tc.argv)
		}
	}
}
