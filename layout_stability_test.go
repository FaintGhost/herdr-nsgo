package main

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestUIHomeSyncDoesNotShiftList(t *testing.T) {
	var appRef *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, node := testSeededApp(cx)
		appRef = a
		return node
	}, nsgotest.Size(390, 844))
	before := h.Find("id:session-row-mac::t1").Bounds()
	title := h.Find("text:/^herdr$/").Bounds()
	appRef.post(func() { appRef.resuming.Set(true) })
	h.Settle()
	banner := h.Find("id:sync-status-banner").Bounds()
	if after := h.Find("id:session-row-mac::t1").Bounds(); after != before {
		t.Fatalf("the sync banner moved the session list: %+v -> %+v", before, after)
	}
	if got := h.Find("text:/^herdr$/").Bounds(); got != title {
		t.Fatalf("the sync indicator squeezed the title: %+v -> %+v", title, got)
	}
	// Nor may it cover what can be tapped: the machine filter chips sit right under the header.
	chip := h.Find("text:/^全部/").Bounds()
	overlapX := banner.Origin.X < chip.Origin.X+chip.Size.Width && chip.Origin.X < banner.Origin.X+banner.Size.Width
	overlapY := banner.Origin.Y < chip.Origin.Y+chip.Size.Height && chip.Origin.Y < banner.Origin.Y+banner.Size.Height
	if overlapX && overlapY {
		t.Fatalf("the sync banner %+v covers the machine filter %+v", banner, chip)
	}
}

// blockingTailBackend serves a Claude transcript and can hold the next file read open.
type blockingTailBackend struct {
	*fakeTranscriptBackend
	mu   sync.Mutex
	hold chan struct{}
}

func (b *blockingTailBackend) FileRead(ctx context.Context, id string, p hc.FileReadParams) (hc.FileReadResult, error) {
	b.mu.Lock()
	hold := b.hold
	b.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return hc.FileReadResult{}, ctx.Err()
		}
	}
	return b.fakeTranscriptBackend.FileRead(ctx, id, p)
}

func TestUIChatSyncDoesNotShiftContent(t *testing.T) {
	f := newIdentityFixture()
	f.addSession("sess-mine", paneCreatedSec+60, "mine")
	f.setPidFile("sess-mine")
	be := &blockingTailBackend{fakeTranscriptBackend: f.be}
	var ctrl *ChatSessionController
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a := NewApp(cx)
		r := NewTranscriptResolver()
		r.SetHome("vps", "", "/home/dev")
		ctrl = NewChatSessionController(cx, f.key, be, r, nil)
		at, _ := f.be.FindTerminal(f.key)
		return RenderChatSession(cx, a, ctrl, func() AggregatedTerminal { return at }, nil)
	}, nsgotest.Size(390, 844))
	if err := ctrl.RefreshSync(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.Settle()
	pill := h.Find("id:chat-source-pill").Bounds()
	msg := h.Find("text:mine").Bounds()

	be.mu.Lock()
	be.hold = make(chan struct{})
	be.mu.Unlock()
	h.Press("id:chat-source-pill") // manual refresh stays in flight
	h.Advance(200 * time.Millisecond)
	if !ctrl.IsActivelySyncing() {
		t.Fatal("expected a refresh in flight")
	}
	if got := h.Find("id:chat-source-pill").Bounds(); got != pill {
		t.Fatalf("the refresh control changed size while syncing: %+v -> %+v", pill, got)
	}
	if got := h.Find("text:mine").Bounds(); got != msg {
		t.Fatalf("syncing moved the conversation: %+v -> %+v", msg, got)
	}
	close(be.hold)
}

func TestUIChatLoadEarlierKeepsReadingAnchor(t *testing.T) {
	h, ctrl := followingChat(t, nsgotest.Size(390, 600))
	h.Scroll("id:chat-transcript-scroll", -400)
	h.Advance(time.Second)
	anchor := h.Find("text:turn-20").Bounds()
	// Older history arrives above what the reader is looking at.
	ctrl.mu.Lock()
	older := make([]ChatTurnItem, 0, 10)
	for i := range 10 {
		id := fmt.Sprintf("older-%d", i)
		older = append(older, ChatTurnItem{ID: id, Role: RoleUser, Text: id})
	}
	ctrl.parsedItems = append(older, ctrl.parsedItems...)
	ctrl.rebuildMergedLocked()
	ctrl.mu.Unlock()
	ctrl.bumpRev(false)
	h.Advance(time.Second)
	if got := h.Find("text:turn-20").Bounds(); got.Origin.Y != anchor.Origin.Y {
		t.Fatalf("loading earlier history moved the reader: turn-20 y=%v -> %v", anchor.Origin.Y, got.Origin.Y)
	}
}
