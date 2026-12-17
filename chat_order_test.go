package main

import (
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Pi can send the contents of two pastes in a single user turn when the first
// submission was left in its editor. Keep this fixture free of real chat logs.
func TestDeliveryMergedPiUI(t *testing.T) {
	var c *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		key := TermKey{InstanceID: "test", Addr: "t1"}
		c = NewChatSessionController(cx, key, nil, nil, nil)
		c.source = SourceJSONL
		c.format = FormatPi
		c.lastLine = 180
		for _, msg := range []string{"升级 NSGo", "检查排队消息"} {
			id := c.beginChatSend(msg, string(chatSteer))
			c.confirmSubmission(id)
		}
		return RenderChatSession(cx, a, c, func() AggregatedTerminal {
			return AggregatedTerminal{Key: key, Terminal: hc.Terminal{State: "idle", Argv: []string{"pi"}}}
		}, func() {})
	}, nsgotest.Size(390, 600))
	h.Post(func() {
		c.mu.Lock()
		c.parsedItems = ParseTranscriptLinesAt(FormatPi, []string{
			`{"type":"message","id":"u","message":{"role":"user","content":[{"type":"text","text":"升级 NSGo\n检查排队消息"}]}}`,
			`{"type":"message","id":"a","message":{"role":"assistant","content":[{"type":"text","text":"已收到两项要求。"}]}}`,
			`{"type":"message","id":"u2","message":{"role":"user","content":"继续验证"}}`,
			`{"type":"message","id":"a2","message":{"role":"assistant","content":"这是最新回复。"}}`}, 182)
		c.lastLine = 185
		c.rebuildMergedLocked()
		c.rebuildMergedLocked()
		c.mu.Unlock()
		c.bumpRev(true)
	})
	h.Settle()
	h.Advance(time.Second)
	h.Screenshot("merged-pi")
	if items := c.Items(); len(items) != 4 || items[3].Text != "这是最新回复。" || c.shouldPollWorking() {
		t.Fatalf("expected 4 turns ending in latest reply, got %d, tail %q", len(items), items[len(items)-1].Text)
	}
	if h.Exists("id:chat-check-opt-1") || h.Exists("id:chat-check-opt-2") {
		t.Error("stale pending bubbles")
	}
}

func TestDeliveryPendingPosition(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.format = FormatPi
	c.lastLine = 3
	c.parsedItems = []ChatTurnItem{{Role: RoleAssistant, ID: "first", SourceLine: 3}}
	id := c.beginChatSend("继续", string(chatQueue))
	c.confirmSubmission(id)
	c.parsedItems = append(c.parsedItems, ChatTurnItem{ID: "new", Role: RoleAssistant, SourceLine: 5})
	c.lastLine = 5
	id2 := c.beginChatSend("检查", string(chatQueue))
	c.confirmSubmission(id2)
	c.parsedItems = append([]ChatTurnItem{{ID: "old", Role: RoleUser, SourceLine: 1}}, c.parsedItems...)
	c.parsedItems = append(c.parsedItems, ChatTurnItem{Role: RoleAssistant, ID: "latest", SourceLine: 6})
	c.rebuildMergedLocked()
	for i, want := range []string{"old", "first", id, "new", id2, "latest"} {
		if got := c.Items()[i].ID; got != want {
			t.Fatalf("position %d got %q want %q", i, got, want)
		}
	}
	c.parsedItems = append(c.parsedItems, ChatTurnItem{ID: "late", Role: RoleUser, Text: "继续", SourceLine: 7})
	c.rebuildMergedLocked()
	if len(c.optimistic) != 1 || c.optimistic[0].id != id2 {
		t.Fatal("late receipt lost or consumed another message")
	}
}

func TestDeliveryMergedEchoConsumedOnce(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.format = FormatPi
	c.lastLine = 2
	for _, s := range []string{"甲", "乙", "甲", "乙"} {
		c.beginChatSend(s, "")
	}
	c.parsedItems = []ChatTurnItem{{Role: RoleUser, ID: "one", SourceLine: 3, Text: "甲\n乙"}}
	c.rebuildMergedLocked()
	c.rebuildMergedLocked()
	if len(c.optimistic) != 2 || c.optimistic[0].id != "opt-3" {
		t.Fatal("combined echo consumed twice")
	}
	c.parsedItems = append(c.parsedItems, ChatTurnItem{Role: RoleUser, ID: "two", SourceLine: 4, Text: "甲\n乙"})
	c.rebuildMergedLocked()
	if len(c.optimistic) != 0 {
		t.Fatal("second combined echo lost")
	}
}

func TestDeliveryMergedEchoBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, text, agent string
		line, remaining   int
	}{
		{"complete", "一\n二\n三", "", 6, 0}, {"prefix", "一\n二\n三四", "", 6, 3}, {"different-order", "二\n一", "", 6, 3}, {"other-agent", "一\n二\n三", "hc", 6, 3}, {"history", "一\n二\n三", "", 4, 3}, {"pair", "一\n二", "", 6, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
			defer c.Close()
			c.source = SourceJSONL
			c.format = FormatPi
			c.lastLine = 4
			for _, s := range []string{"一", "二", "三"} {
				c.beginChatSend(s, "")
			}
			c.parsedItems = []ChatTurnItem{{Role: RoleUser, ID: "u", Text: tc.text, SourceLine: tc.line, FromAgent: tc.agent}}
			c.rebuildMergedLocked()
			c.rebuildMergedLocked()
			if len(c.optimistic) != tc.remaining {
				t.Fatalf("got %d pending, want %d", len(c.optimistic), tc.remaining)
			}
		})
	}
}
