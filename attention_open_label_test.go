package main

import (
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAttentionOpenLabel(t *testing.T) {
	question := hc.Terminal{State: "blocked", Status: &hc.Status{State: "blocked", Kind: "question"}}
	permission := hc.Terminal{State: "blocked", Status: &hc.Status{State: "blocked", Kind: "permission"}}
	failed := hc.Terminal{State: "error", Status: &hc.Status{State: "error"}}
	cases := []struct {
		t      hc.Terminal
		inChat bool
		want   string
	}{
		{question, false, "去聊天回答"},
		{question, true, "去终端回答"},
		{permission, false, "进入终端处理"},
		{permission, true, "进入终端处理"},
		{failed, false, "进入终端处理"},
	}
	for _, c := range cases {
		if got := attentionOpenLabel(c.t, c.inChat); got != c.want {
			t.Errorf("attentionOpenLabel(%s, inChat=%v) = %q, want %q", c.t.Status.Kind, c.inChat, got, c.want)
		}
	}
}

// In a question's own chat the card's button opens the terminal, so it must not say 去聊天回答.
func TestChatAttentionCardSaysTerminal(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node { _, n := testSeededApp(cx); return n }, nsgotest.Size(390, 844))
	h.Find("text:去聊天回答")
	h.Press("id:attention-open-kr::t8")
	h.Find("id:chat-surface")
	h.Find("text:去终端回答")
	if len(h.Query("text:去聊天回答")) != 0 {
		t.Fatal("chat card still offers 去聊天回答 inside the chat")
	}
	h.Press("id:attention-open-kr::t8")
	h.Find("id:vt-surface")
}
