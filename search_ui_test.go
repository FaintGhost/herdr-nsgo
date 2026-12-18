package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func searchFixture(cx *core.Scope) core.Node {
	a, node := testSeededApp(cx)
	snaps := a.instances.Get()
	snaps[1].Terminals = append(snaps[1].Terminals,
		hc.Terminal{Address: "t2", Name: "archive-build", State: "finished"},
		hc.Terminal{Address: "t3", Name: "docs-preview", State: "idle"},
	)
	a.SeedSnapshots(snaps)
	a.snapshots = NewSnapshotStore(nil)
	a.snapshots.SaveChat(TermKey{InstanceID: "mac", Addr: "t1"}, ChatSnapshot{
		Source: SourceJSONL, Items: []ChatTurnItem{
			{ID: "u1", Role: RoleUser, Text: "检查构建进度"},
			{ID: "u2", Role: RoleUser, Text: "测试结果"},
		},
	})
	return node
}

func TestHomeSearchDismiss(t *testing.T) {
	h := nsgotest.Start(t, searchFixture, nsgotest.Size(360, 720))
	h.Press("id:pill-inst-mac")
	h.Press("id:home-search-btn")
	h.Type("id:home-search", "missing")
	h.Advance(time.Second)
	h.Screenshot("search-empty")
	if len(h.Query("id:session-row-mac::t1")) != 0 {
		t.Fatal("unmatched session visible")
	}
	h.Press("id:home-search-btn")
	h.Advance(time.Second)
	h.Screenshot("search-dismissed")
	if len(h.Query("id:home-search")) != 0 || len(h.Query("id:session-row-mac::t1")) == 0 || len(h.Query("id:attention-card-kr::t7")) != 0 {
		t.Fatal("closing search should restore the selected instance's sessions")
	}
}

func TestHomeSearchResults(t *testing.T) {
	h := nsgotest.Start(t, searchFixture, nsgotest.Size(960, 720))
	h.Press("id:pill-inst-mac")
	h.Press("id:home-idle-toggle")
	h.Press("id:home-search-btn")
	h.Type("id:home-search", "ARCHIVE")
	h.Advance(time.Second)
	h.Screenshot("search-finished")
	if len(h.Query("id:session-row-mac::t2")) == 0 || len(h.Query("id:home-empty-new-btn")) != 0 {
		t.Fatal("a matching finished session should be visible without a misleading empty card")
	}
	h.Clear("id:home-search")
	h.Type("id:home-search", "docs")
	h.Find("id:session-row-mac::t3")
	h.Type("id:home-search", "-unknown")
	h.Press("id:home-search-reset")
	h.Find("id:session-row-mac::t1")
	if len(h.Query("id:session-row-mac::t3"))+len(h.Query("id:session-row-mac::t2")) != 0 {
		t.Fatal("resetting search lost the original collapsed sections")
	}
}

func TestHomeSearchNavigation(t *testing.T) {
	h := nsgotest.Start(t, searchFixture, nsgotest.Size(390, 844))
	h.Press("id:home-search-btn")
	h.Type("id:home-search", "herdr")
	h.Press("id:session-row-mac::t1")
	h.Press("id:session-back-btn")
	if len(h.Query("id:home-search")) == 0 || len(h.Query("id:attention-card-kr::t7")) > 0 {
		t.Fatal("returning to filtered results must show the active search")
	}
	h.Press("id:home-search-close")
	h.Find("id:attention-card-kr::t7")
}

func TestSessionSearchDismiss(t *testing.T) {
	h := nsgotest.Start(t, searchFixture, nsgotest.Size(360, 720))
	h.Press("id:session-row-mac::t1")
	h.Find("id:chat-user-u1")
	h.Press("id:session-tools-btn")
	h.Press("id:session-search-btn")
	h.Type("id:session-search-input", "missing")
	h.Advance(time.Second)
	h.Screenshot("search-chat-empty")
	if len(h.Query("id:chat-empty-switch-vt")) != 0 || len(h.Query("id:chat-search-reset")) == 0 {
		t.Error("a search miss should offer clearing search, not switching to VT")
	}
	h.Press("id:session-tools-btn")
	h.Press("id:session-search-btn")
	if len(h.Query("id:session-search-input")) != 0 || len(h.Query("id:chat-user-u1")) == 0 {
		t.Fatal("tools dismissal left chat filtered")
	}
}

func TestSessionSearchReopen(t *testing.T) {
	h := nsgotest.Start(t, searchFixture, nsgotest.Size(390, 844))
	h.Press("id:session-row-mac::t1")
	h.Find("id:chat-user-u1")
	h.Press("id:session-tools-btn")
	h.Press("id:session-search-btn")
	h.Type("id:session-search-input", "测试")
	if len(h.Query("id:chat-user-u1")) != 0 {
		t.Fatal("chat did not filter")
	}
	h.Press("id:session-back-btn")
	h.Press("id:session-row-mac::t1")
	if len(h.Query("id:chat-user-u1")) == 0 {
		t.Fatal("cached chat reopened with a hidden filter")
	}
}

func TestSessionSearchBothModes(t *testing.T) {
	h := nsgotest.Start(t, searchFixture, nsgotest.Size(360, 720))
	h.Press("id:session-row-mac::t1")
	h.Press("id:session-tools-btn")
	h.Press("id:session-search-btn")
	h.Type("id:session-search-input", "missing")
	h.Press("id:chat-search-reset")
	h.Find("id:chat-user-u1")
	h.Type("id:session-search-input", "测试")
	h.Find("id:chat-user-u2")
	h.Press("id:session-mode-vt")
	h.Type("id:session-search-input", "build")
	h.Advance(time.Second)
	h.Screenshot("search-vt")
	h.Press("id:session-search-close")
	h.Press("id:session-mode-chat")
	h.Find("id:chat-user-u1")
	h.Press("id:session-mode-vt")
	h.Press("id:session-tools-btn")
	h.Press("id:session-search-btn")
	if h.Exists("text:无匹配") || h.Exists("id:search-next-btn") {
		t.Fatal("terminal search was still active")
	}
}

func openSearchSession(t *testing.T) (*nsgotest.App, *uiController) {
	t.Helper()
	var u *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		node, ctrl := rootWithController(cx, a)
		u = ctrl
		return node
	}, nsgotest.Size(390, 844))
	h.Press("id:session-row-mac::t1")
	return h, u
}

func TestSessionSearchSubagent(t *testing.T) {
	h, u := openSearchSession(t)
	h.Post(func() {
		parent := u.activeChat.Get()
		parent.AddOptimisticUser("parent result")
		child := NewSubagentChatController(u.app.cx, parent.Key(), nil, "/tmp/child.jsonl", "")
		child.AddOptimisticUser("first result")
		child.AddOptimisticUser("second result")
		u.subagentChat.Set(&subagentChat{ctrl: child, title: "Audit"})
	})
	h.Settle()
	h.Find("text:first result")
	h.Press("id:session-tools-btn")
	h.Press("id:session-search-btn")
	h.Type("id:session-search-input", "second")
	h.Find("text:second result")
	if h.Exists("text:first result") {
		t.Fatal("search must filter only the visible subagent chat")
	}
	h.Press("id:subagent-chat-back")
	h.Find("text:parent result")
	h.Press("id:session-search-close")
}

func TestSessionSearchLiveTerminal(t *testing.T) {
	h, u := openSearchSession(t)
	h.Press("id:session-mode-vt")
	h.Press("id:session-tools-btn")
	h.Press("id:session-search-btn")
	h.Type("id:session-search-input", "build")
	if h.Exists("id:search-next-btn") || h.Exists("id:search-prev-btn") {
		t.Error("a search without matches offered navigation")
	}
	h.Post(func() {
		st := u.activeTerm.Get()
		st.Screen().Write([]byte("BUILD started\r\nbuild done"))
		st.bumpRevImmediate()

	})
	h.Settle()
	h.Find("text:1/2")
	h.Press("id:search-next-btn")
	h.Find("text:2/2")
	h.Press("id:search-prev-btn")
	h.Find("text:1/2")
	h.Press("id:session-search-close")
	var matches int
	h.Post(func() { matches = len(u.activeTerm.Get().SearchMatches()) })
	h.Settle()
	if matches != 0 {
		t.Fatal("terminal highlights survived dismissal")
	}
}

func TestChatSearchWindow(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 600))
	h.Post(func() {
		for i := range 20 {
			ctrl.AddOptimisticUser(fmt.Sprintf("turn-extra-%d", i))
		}
		ctrl.searchQuery.Set("turn-")

	})
	h.Settle()
	if len(h.Query("id:chat-user-turn-0")) != 0 || len(h.Query("id:chat-load-older-btn")) != 0 {
		t.Fatal("a broad search built every match, or hid matches behind a button")
	}
	// Scrolling up reaches the earliest match.
	for range 20 {
		if h.Exists("id:chat-user-turn-0") {
			break
		}
		h.Scroll("id:chat-transcript-scroll", -2000)
		h.Advance(100 * time.Millisecond)
	}
	h.Find("id:chat-user-turn-0")
	h.Post(func() { ctrl.searchQuery.Set("turn-0") })
	h.Settle()
	h.Find("id:chat-user-turn-0")
	h.Post(func() { ctrl.searchQuery.Set("") })
	h.Settle()
	if len(h.Query("id:chat-user-turn-0")) != 0 {
		t.Fatal("clearing the search left the chat at its first turn instead of its latest")
	}
}
