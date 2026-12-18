package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// bgMachine is a machine a background check reaches: its list is whatever the test sets.
type bgMachine struct {
	mu    sync.Mutex
	terms []hc.Terminal
	dials int
}

func (m *bgMachine) set(terms ...hc.Terminal) {
	m.mu.Lock()
	m.terms = terms
	m.mu.Unlock()
}

func (m *bgMachine) dial(t *testing.T) func(context.Context, hc.Host) (io.ReadWriteCloser, error) {
	return func(_ context.Context, _ hc.Host) (io.ReadWriteCloser, error) {
		m.mu.Lock()
		m.dials++
		m.mu.Unlock()
		cli, srv := net.Pipe()
		hcServer(t, srv, func(method string) (any, error) {
			if method == "terminal.list" {
				m.mu.Lock()
				defer m.mu.Unlock()
				return hc.ListResult{Terminals: append([]hc.Terminal(nil), m.terms...)}, nil
			}
			return hcAnswer(method)
		})
		return cli, nil
	}
}

// bgApp starts an app that keeps one machine, with background checks as the system runs them.
func bgApp(t *testing.T, alertsOn bool) (*nsgotest.App, *bgMachine) {
	t.Helper()
	m := &bgMachine{}
	dialHostForTest = m.dial(t)
	core.OnBackgroundRefresh(backgroundCheck)
	liveAlerts.Store(false)
	t.Cleanup(func() {
		dialHostForTest = nil
		core.OnBackgroundRefresh(nil)
		liveAlerts.Store(false)
	})
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		core.Untracked(cx, func() struct{} {
			prefs := defaultPrefs()
			prefs.NotifyAlerts = alertsOn
			raw, _ := json.Marshal(prefs)
			cx.Storage().SetItem(prefsKey, string(raw))
			hosts, _ := json.Marshal([]hc.Host{{ID: "lab", Label: "lab-box", Target: "203.0.113.10:22", User: "dev", Password: "pw"}})
			cx.Storage().SetItem(hostsKey, string(hosts))
			return struct{}{}
		})
		return core.View{}
	}, nsgotest.BackgroundRefresh())
	h.NotificationPermission = core.NotificationsGranted
	h.Settle()
	return h, m
}

func waitingOn(addr, msg string, at uint64) hc.Terminal {
	return hc.Terminal{Address: addr, State: "blocked", Status: &hc.Status{Kind: "permission", Msg: msg}, StatusMS: &at}
}

// A check notifies a session that started waiting, once: the same wait is not news on the next
// check, a new wait of the same session is, and a session that stopped waiting is forgotten.
func TestBackgroundCheckNotifiesNewWaitsOnce(t *testing.T) {
	h, m := bgApp(t, true)
	m.set(hc.Terminal{Address: "t1", State: "working"}, waitingOn("t2", "Allow Bash: make test", 1000))

	if err := h.RunBackgroundRefresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(h.Notifications) != 1 {
		t.Fatalf("notifications after the first check: %+v", h.Notifications)
	}
	n := h.Notifications[0]
	if !strings.Contains(n.Body, "lab-box") || n.ID != (TermKey{InstanceID: "lab", Addr: "t2"}).String() {
		t.Errorf("notification %+v: want it to name the machine and open the session", n)
	}

	h.Notifications = nil
	if err := h.RunBackgroundRefresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(h.Notifications) != 0 {
		t.Fatalf("the same wait was notified again: %+v", h.Notifications)
	}

	// Answered, then waiting again: news again.
	m.set(hc.Terminal{Address: "t2", State: "working"})
	_ = h.RunBackgroundRefresh(t.Context())
	m.set(waitingOn("t2", "Allow Edit: main.go", 2000))
	_ = h.RunBackgroundRefresh(t.Context())
	if len(h.Notifications) != 1 {
		t.Fatalf("a new wait of the same session: %+v", h.Notifications)
	}
}

// With alerts off, or while the app's own connections raise them, a check reaches no machine.
func TestBackgroundCheckStaysQuietWhenAlertsAreElsewhere(t *testing.T) {
	t.Run("alerts off", func(t *testing.T) {
		h, m := bgApp(t, false)
		m.set(waitingOn("t2", "Allow Bash: ls", 1000))
		if err := h.RunBackgroundRefresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(h.Notifications) != 0 || m.dials != 0 {
			t.Fatalf("notified %d, dialed %d", len(h.Notifications), m.dials)
		}
	})
	t.Run("live", func(t *testing.T) {
		h, m := bgApp(t, true)
		liveAlerts.Store(true)
		m.set(waitingOn("t2", "Allow Bash: ls", 1000))
		if err := h.RunBackgroundRefresh(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(h.Notifications) != 0 || m.dials != 0 {
			t.Fatalf("notified %d, dialed %d", len(h.Notifications), m.dials)
		}
	})
}

// The app asks the system for checks while alerts are on, at the shortest interval it allows,
// and stops asking when they are switched off.
func TestBackgroundChecksFollowTheAlertsSwitch(t *testing.T) {
	core.OnBackgroundRefresh(backgroundCheck)
	t.Cleanup(func() { core.OnBackgroundRefresh(nil) })
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		app = NewApp(cx)
		return core.View{}
	}, nsgotest.BackgroundRefresh())
	h.Settle()
	if got := h.BackgroundRefreshInterval(); got != core.MinBackgroundRefreshInterval {
		t.Fatalf("with alerts on the app asked for %v, want %v", got, core.MinBackgroundRefreshInterval)
	}
	app.SetNotifyAlerts(false)
	h.Settle()
	if got := h.BackgroundRefreshInterval(); got != 0 {
		t.Fatalf("with alerts off the checks still run every %v", got)
	}
}
