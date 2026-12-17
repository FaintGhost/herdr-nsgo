package main

import (
	"context"
	"strings"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// ambiguousPane is a VPS pane whose folder holds two transcripts changed since
// it opened and no pid file, so its session cannot be identified.
func ambiguousPane() (*identityFixture, *TranscriptResolver) {
	f := newIdentityFixture()
	f.addSession("sess-a", paneCreatedSec+60, "a")
	f.addSession("sess-b", paneCreatedSec+300, "b")
	return f, f.resolver()
}

func TestNoTranscriptDoesNotParseTerminalText(t *testing.T) {
	f, r := ambiguousPane()
	ctrl := NewChatSessionController(nil, f.key, f.be, r, func() string { return "❯ fix the bug\n● Done, tests pass" })
	defer ctrl.Close()
	_ = ctrl.RefreshSync(context.Background())
	if ctrl.Source() != SourceVTFallback {
		t.Fatalf("source = %v, want vt-fallback (no transcript)", ctrl.Source())
	}
	if items := ctrl.Items(); len(items) != 0 {
		t.Fatalf("terminal text was turned into %d chat items: %+v", len(items), items)
	}
	reason := ctrl.NoTranscriptReason()
	if !strings.Contains(reason, "2 个") {
		t.Fatalf("reason %q does not say how many sessions it could be", reason)
	}
}

func TestNoTranscriptReasonNotStarted(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-old", paneCreatedSec-86400, "yesterday")
	ctrl := NewChatSessionController(nil, f.key, f.be, f.resolver(), func() string { return "" })
	defer ctrl.Close()
	_ = ctrl.RefreshSync(context.Background())
	if reason := ctrl.NoTranscriptReason(); !strings.Contains(reason, "还没") {
		t.Fatalf("reason %q, want it to say the session has not started", reason)
	}
}

func TestFallbackNeverPersisted(t *testing.T) {
	f, r := ambiguousPane()
	store := NewSnapshotStore(nil)
	ctrl := NewChatSessionController(nil, f.key, f.be, r, func() string { return "❯ hi\n● hello" })
	defer ctrl.Close()
	ctrl.SeedFromSnapshot(store, nil)
	_ = ctrl.RefreshSync(context.Background())
	ctrl.Close()
	if snap, ok := store.LoadChat(f.key); ok {
		t.Fatalf("a no-transcript state was saved as a chat snapshot: %+v", snap)
	}
}

func TestVTFallbackSnapshotDroppedOnLoad(t *testing.T) {
	store := NewSnapshotStore(nil)
	key := TermKey{InstanceID: "vps", Addr: "t9"}
	store.SaveChat(key, ChatSnapshot{Source: SourceVTFallback, Items: []ChatTurnItem{{ID: "vt-1", Role: RoleAssistant, Text: "❯ old plain text"}}})
	if _, ok := store.LoadChat(key); ok {
		t.Fatal("an old plain-text snapshot from the terminal fallback was loaded")
	}
	store.SaveChat(key, ChatSnapshot{Source: SourceJSONL, Items: []ChatTurnItem{{ID: "a1", Role: RoleAssistant, Text: "real"}}})
	if _, ok := store.LoadChat(key); !ok {
		t.Fatal("a real transcript snapshot must still load")
	}
}

func TestUIAmbiguousSessionShowsTerminalWithReason(t *testing.T) {
	f, _ := ambiguousPane()
	var appRef *App
	var uiRef *uiController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		appRef = a
		a.transcriptResolver.SetHome("vps", "", "/home/dev")
		a.SetTranscriptBackend(f.be)
		at, _ := f.be.FindTerminal(f.key)
		snaps := a.instances.Get()
		snaps = append(snaps, InstanceSnapshot{InstanceID: "vps", InstanceName: "vps", State: "connected", Online: true, Terminals: []hc.Terminal{at.Terminal}})
		a.SeedSnapshots(snaps)
		node, ctrl := rootWithController(cx, a)
		uiRef = ctrl
		return node
	}, nsgotest.Size(390, 844))

	uiRef.openSession(appRef.cx, f.key)
	h.Settle()
	_ = uiRef.activeChat.Get().RefreshSync(context.Background())
	h.Settle()
	if uiRef.sessionMode.Get() != "vt" {
		t.Fatalf("with no identifiable transcript the session must show the terminal, got %q", uiRef.sessionMode.Get())
	}
	if _, pinned := uiRef.sessionModes[f.key]; pinned {
		t.Fatal("the automatic switch must not pin the terminal as the user's choice")
	}
	if msg := appRef.toastMsg.Get(); !strings.Contains(msg, "2 个") {
		t.Fatalf("toast %q does not explain why the terminal is shown", msg)
	}

	// The pane's own session becomes identifiable (its pid file appears): back to chat.
	f.setPidFile("sess-b")
	appRef.transcriptResolver.Invalidate(f.key)
	_ = uiRef.activeChat.Get().RefreshSync(context.Background())
	h.Settle()
	if uiRef.sessionMode.Get() != "chat" {
		t.Fatalf("once the transcript is found the session returns to chat, got %q", uiRef.sessionMode.Get())
	}
}

func TestRouteSwitchKeepsAutomaticTerminalMode(t *testing.T) {
	var ui *uiController
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		node, ctrl := rootWithController(cx, a)
		ui = ctrl
		return node
	}, nsgotest.Size(390, 844))
	direct := TermKey{InstanceID: "macmini", Addr: "t1"}
	relayed := TermKey{InstanceID: "kr", Addr: "mac-mini/t1"}
	ui.autoTerminal[direct] = "认不出是哪个会话，先显示终端"
	ui.migrateActiveSession(direct, relayed, AggregatedTerminal{Key: relayed})
	if ui.autoTerminal[relayed] == "" {
		t.Fatal("after a direct -> relay switch the session forgot it shows the terminal only for want of a transcript")
	}
	if _, stale := ui.autoTerminal[direct]; stale {
		t.Fatal("the old route's entry stayed behind")
	}
}
