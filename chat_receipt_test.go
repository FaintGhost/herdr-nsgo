package main

import (
	"encoding/json"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Exercise the wire contract in CI even on hosts that have neither hc nor Pi.
func TestDeliveryPiKeyProtocol(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  chatSubmitMode
		draft string
		want  []string
	}{
		{"queue", chatQueue, "", []string{"\x1b[200~follow\x1b[201~", "alt+enter"}},
		{"steer", chatSteer, "", []string{"\x1b[200~follow\x1b[201~", "enter"}},
		{"desktop-draft", chatQueue, "unfinished", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left, right := net.Pipe()
			term := hc.Terminal{Address: "t1", Cols: 100, Rows: 30, Status: &hc.Status{App: "pi", State: "working"}}
			events := make(chan string, 8)
			hc.FakeFramedServer(t, right, func(method string, p json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
				switch method {
				case "terminal.get":
					return term, nil
				case "terminal.attach":
					return hc.AttachResult{Terminal: term, Channel: 7, AutomaticInput: true}, nil
				case "terminal.read":
					return hc.ReadResult{Text: "── Working ──\n" + tc.draft + "\n──────────"}, nil
				case "terminal.keys":
					var args struct{ Keys []string }
					if err := json.Unmarshal(p, &args); err != nil {
						t.Error(err)
					}
					for _, key := range args.Keys {
						events <- key
					}
				default:
					events <- method
				}
				return hc.KeysResult{}, nil
			}, func(_ uint32, kind hc.FrameKind, body []byte) {
				if len(body) > 0 {
					if kind != hc.FrameAutomaticInput {
						t.Error("input marked as manual")
					}
					events <- string(body)
				}
			})
			client := hc.NewClient(left)
			defer client.Close()
			if _, err := client.HelloFramed(t.Context()); err != nil {
				t.Fatal(err)
			}
			err := submitChat(t.Context(), client, "t1", "follow", "pi", tc.mode)
			if (err != nil) != (tc.draft != "") {
				t.Fatalf("unexpected submission result %v", err)
			}
			// A final RPC places a barrier after the last stream frame.
			if _, err := client.Get(t.Context(), "t1"); err != nil {
				t.Fatal(err)
			}
			var got []string
			for len(events) > 0 {
				got = append(got, <-events)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("terminal received %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDeliveryNeedsTranscript(t *testing.T) {
	for _, mode := range []chatSubmitMode{chatNormal, chatQueue, chatSteer} {
		c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
		c.source, c.lastLine = SourceJSONL, 3
		id := c.beginChatSend("继续", string(mode))
		if c.CanSteerItem(id) {
			t.Error("in-flight message can be promoted")
		}
		c.confirmSubmission(id)
		if got := c.activity(hc.Terminal{State: "idle"}); got == "已送达" || got == "已插队" {
			t.Errorf("%q claimed %s from transport alone", mode, got)
		}
		c.parsedItems = []ChatTurnItem{{ID: "old", Role: RoleUser, Text: "继续", SourceLine: 3}, {ID: "child", Role: RoleUser, Text: "继续", SourceLine: 4, FromAgent: "other"}}
		c.rebuildMergedLocked()
		if len(c.optimistic) != 1 {
			t.Error("old or other-agent message consumed our receipt")
		}
		c.parsedItems = append(c.parsedItems, ChatTurnItem{ID: "new", Role: RoleUser, Text: "继续", SourceLine: 5})
		c.rebuildMergedLocked()
		if len(c.optimistic) != 0 || c.CanSteerItem("new") || c.activity(hc.Terminal{}) != "已送达" {
			t.Error("a recorded turn should be confirmed and no longer steerable")
		}
		c.Close()
	}
}

func TestDeliveryEchoConsumedOnce(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.beginChatSend("继续", string(chatQueue))
	c.beginChatSend("继续", string(chatQueue))
	c.parsedItems = []ChatTurnItem{{ID: "u1", Role: RoleUser, Text: "继续", SourceLine: 1}}
	c.rebuildMergedLocked()
	c.rebuildMergedLocked()
	if len(c.optimistic) != 1 {
		t.Fatal("one user echo acknowledged two pending messages")
	}
}

func TestDeliveryQueueGuards(t *testing.T) {
	const empty = "\n↳ Alt+Up to edit all queued messages\n── Working ──\n\n────────────"
	for _, tc := range []struct {
		screen string
		want   bool
	}{
		{"Follow-up: test" + empty, true},
		{"Follow-up: test\nFollow-up: other" + empty, false},
		{"Steering: other\nFollow-up: test" + empty, false},
		{"Follow-up: different" + empty, false},
		{"Follow-up: test\n↳ Alt+Up to edit all queued messages\n── Working ──\ndesktop draft\n────────────", false},
		{"Follow-up: test\n↳ Alt+Up to edit all queued messages\n── Working ──\n\n──────────\nAllow request? [y/n]", false},
		{"Follow-up: test\n↳ Alt+Up to edit all queued messages\n── Working ──\n\n──────────\n── Working ──\n\n──────────", false},
	} {
		if got := piOnlyFollowUp(tc.screen, "test"); got != tc.want {
			t.Errorf("promotion eligibility %v for %q", got, tc.screen)
		}
	}
}

func TestDeliveryTimeoutAndLateEcho(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	id := c.beginChatSend("follow", string(chatQueue))
	c.confirmSubmission(id)
	c.optimistic[0].submittedAt = time.Now().Add(-20 * time.Second)
	c.shouldPollWorking()
	if msg, ok := c.pendingDelivery(id); !ok || !msg.unconfirmed || c.CanSteerItem(id) {
		t.Fatal("missing overdue receipt state")
	}
	c.pendingReply.since = time.Now().Add(-6 * time.Minute)
	if c.shouldPollWorking() {
		t.Fatal("unconfirmed message kept polling forever")
	}
	c.parsedItems = []ChatTurnItem{{Role: RoleUser, ID: "late", Text: "follow", SourceLine: 1}}
	c.rebuildMergedLocked()
	if len(c.Items()) != 1 || c.Items()[0].Optimistic {
		t.Fatal("late echo duplicated the message")
	}
}

func TestDeliveryPiQueueUI(t *testing.T) {
	var screen *core.Signal[string]
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		key := TermKey{InstanceID: "test", Addr: "t1"}
		ctrl := NewChatSessionController(cx, key, nil, nil, nil)
		ctrl.source = SourceJSONL
		screen = core.NewSignal(cx, "── Working ──\n检查构建进度\n──────")
		ctrl.SetActivityScreen(screen.Get)
		id := ctrl.beginChatSend("检查构建进度", string(chatQueue))
		ctrl.confirmSubmission(id)
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal {
			return AggregatedTerminal{Key: key, Terminal: hc.Terminal{State: "working", Argv: []string{"pi"}}}
		}, func() {})
	}, nsgotest.Size(390, 600))
	if h.Exists("id:chat-steer-opt-1") {
		t.Error("draft preview is not queued")
	}
	h.Post(func() {
		screen.Set("Follow-up: 检查构建进度\n↳ Alt+Up to edit all queued messages\n── Working ──\n\n──────────")
	})
	h.Settle()
	h.Find("id:chat-steer-opt-1")
	h.Screenshot("delivery-queued")
	h.Press("id:chat-steer-opt-1") // instance disconnected
	h.Settle()
	if h.Exists("text:已插队") || h.Exists("id:chat-steer-opt-1") {
		t.Fatal("offline promotion must not claim success or allow a double-tap")
	}
	h.Find("id:chat-check-opt-1")
}

func TestDeliveryPreviewUI(t *testing.T) {
	var ctrl *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		key := TermKey{InstanceID: "test", Addr: "t1"}
		ctrl = NewChatSessionController(cx, key, nil, nil, nil)
		ctrl.source = SourceJSONL
		id := ctrl.beginChatSend("检查构建进度", string(chatQueue))
		ctrl.confirmSubmission(id)
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal {
			return AggregatedTerminal{Key: key, Terminal: hc.Terminal{State: "idle", Argv: []string{"pi"}}}
		}, func() {})
	}, nsgotest.Size(390, 600))
	h.Advance(time.Second)
	h.Screenshot("delivery-preview")
	h.Find("id:chat-check-opt-1")
	if h.Exists("text:已送达") || h.Exists("text:已插队") || h.Exists("id:chat-steer-opt-1") {
		t.Fatal("unconfirmed preview offers success or steering")
	}
}

// A message queued behind a running Claude turn shows up in the transcript only when Claude takes it
// up. Zhang saw such a message marked 尚未确认送达 while the turn was still running: the wait for
// its echo must start when the turn is over.
func TestDeliveryQueuedWaitsForTheTurn(t *testing.T) {
	key := TermKey{InstanceID: "test", Addr: "t1"}
	be := &fakeTranscriptBackend{terms: map[TermKey]AggregatedTerminal{
		key: {Key: key, Terminal: hc.Terminal{Address: "t1", State: "working", Argv: []string{"claude"}}},
	}}
	c := NewChatSessionController(nil, key, be, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	id := c.beginChatSend("1 加 然后跑", string(chatQueue))
	c.confirmSubmission(id)
	c.optimistic[0].submittedAt = time.Now().Add(-3 * time.Minute)
	c.shouldPollWorking()
	if msg, _ := c.pendingDelivery(id); msg.unconfirmed {
		t.Fatal("a message queued behind a running turn was marked unconfirmed")
	}
	be.mu.Lock()
	be.terms[key] = AggregatedTerminal{Key: key, Terminal: hc.Terminal{Address: "t1", State: "idle", Argv: []string{"claude"}}}
	be.mu.Unlock()
	c.shouldPollWorking()
	if msg, _ := c.pendingDelivery(id); msg.unconfirmed {
		t.Fatal("unconfirmed the moment the turn ended, before Claude could record the message")
	}
	c.mu.Lock()
	c.optimistic[0].heldAt = time.Now().Add(-20 * time.Second)
	c.mu.Unlock()
	c.shouldPollWorking()
	if msg, _ := c.pendingDelivery(id); !msg.unconfirmed {
		t.Fatal("still waiting long after the turn ended with no echo")
	}
}
