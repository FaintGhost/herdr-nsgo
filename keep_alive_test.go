package main

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/mobile"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// fakeKeepAlive stands in for the Android service.
type fakeKeepAlive struct {
	mu      sync.Mutex
	starts  int
	live    []*fakeKeepAliveSession
	failing error
}

type fakeKeepAliveSession struct {
	once    sync.Once
	ended   chan struct{}
	mu      sync.Mutex
	err     error
	stopped bool
}

func (s *fakeKeepAliveSession) Stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.once.Do(func() { close(s.ended) })
}
func (s *fakeKeepAliveSession) Ended() <-chan struct{} { return s.ended }
func (s *fakeKeepAliveSession) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// end is the system ending the service by itself.
func (s *fakeKeepAliveSession) end(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
	s.once.Do(func() { close(s.ended) })
}
func (s *fakeKeepAliveSession) wasStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (f *fakeKeepAlive) start(string, string) (keepAliveSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	if f.failing != nil {
		return nil, f.failing
	}
	s := &fakeKeepAliveSession{ended: make(chan struct{})}
	f.live = append(f.live, s)
	return s, nil
}
func (f *fakeKeepAlive) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}
func (f *fakeKeepAlive) last() *fakeKeepAliveSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.live) == 0 {
		return nil
	}
	return f.live[len(f.live)-1]
}

// keepAliveApp is the app on a phone that has the service, with one machine that never answers.
func keepAliveApp(t *testing.T) (*nsgotest.App, *App, *fakeKeepAlive) {
	t.Helper()
	fake := &fakeKeepAlive{}
	oldAvail, oldStart := keepAliveAvailable, startKeepAliveService
	keepAliveAvailable = func() bool { return true }
	startKeepAliveService = fake.start
	dialHostForTest = func(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t.Cleanup(func() {
		keepAliveAvailable, startKeepAliveService = oldAvail, oldStart
		dialHostForTest = nil
	})
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(390, 844))
	app.pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr-prod", Target: "100.97.151.80:22", User: "root", Password: "p"}})
	return h, app, fake
}

// The keep-alive is off until switched on, runs while there is a machine to stay connected to,
// and stops when switched off.
func TestKeepAliveFollowsItsSwitch(t *testing.T) {
	h, app, fake := keepAliveApp(t)
	h.Settle()
	if fake.count() != 0 {
		t.Fatal("the keep-alive started without being switched on")
	}
	app.SetBackgroundKeepAlive(true)
	h.WaitUntil(3*time.Second, func() bool { return app.keepAlive.session != nil })
	if fake.count() != 1 {
		t.Fatalf("started %d times", fake.count())
	}
	// More pool changes do not start it again.
	app.syncKeepAlive()
	app.syncKeepAlive()
	h.Settle()
	if fake.count() != 1 {
		t.Fatalf("started %d times for one switch", fake.count())
	}
	s := fake.last()
	app.SetBackgroundKeepAlive(false)
	if !s.wasStopped() || app.keepAlive.session != nil {
		t.Fatal("switching it off left the service running")
	}
	if loadPrefs(app.cx).KeepAlive {
		t.Fatal("the switch was not saved off")
	}
}

// With no machine to stay connected to there is nothing to keep alive.
func TestKeepAliveNeedsAMachine(t *testing.T) {
	h, app, fake := keepAliveApp(t)
	app.pool.SetHosts(nil)
	app.SetBackgroundKeepAlive(true)
	h.Settle()
	time.Sleep(50 * time.Millisecond)
	h.Settle()
	if fake.count() != 0 {
		t.Fatal("the keep-alive started with no machine saved")
	}
}

// When the system ends the service (its daily time ran out), the app says so and waits for the
// next time it is opened instead of starting it over and over.
func TestKeepAliveWaitsForTheAppAfterATimeout(t *testing.T) {
	h, app, fake := keepAliveApp(t)
	app.SetBackgroundKeepAlive(true)
	h.WaitUntil(3*time.Second, func() bool { return app.keepAlive.session != nil })
	fake.last().end(mobile.ErrDataSyncTimedOut)
	h.WaitUntil(3*time.Second, func() bool { return app.keepAlive.session == nil })
	if got := app.keepAliveProblem.Get(); got != keepAliveTimedOut {
		t.Fatalf("problem = %v, want timed out", got)
	}
	if got := app.keepAliveHint(); got != tr().SettingsKeepAliveTimedOut() {
		t.Fatalf("hint = %q", got)
	}
	app.syncKeepAlive()
	h.Settle()
	if fake.count() != 1 {
		t.Fatal("started again before the app was opened")
	}
	app.resumeKeepAlive()
	h.WaitUntil(3*time.Second, func() bool { return app.keepAlive.session != nil })
	if fake.count() != 2 || app.keepAliveProblem.Get() != keepAliveFine {
		t.Fatalf("after opening the app: starts %d, problem %v", fake.count(), app.keepAliveProblem.Get())
	}
}

// A start the system refuses is said under the switch, and tried again when the app is opened.
func TestKeepAliveSaysWhenItCouldNotStart(t *testing.T) {
	h, app, fake := keepAliveApp(t)
	fake.failing = errors.Join(mobile.ErrDataSyncNotAllowed)
	app.SetBackgroundKeepAlive(true)
	h.WaitUntil(3*time.Second, func() bool { return app.keepAliveProblem.Get() == keepAliveNotAllowed })
	if got := app.keepAliveHint(); got != tr().SettingsKeepAliveNotRunning() {
		t.Fatalf("hint = %q", got)
	}
	app.syncKeepAlive()
	h.Settle()
	if fake.count() != 1 {
		t.Fatal("retried before the app was opened")
	}
}

// The switch sits under notifications on a phone that has the service, and nowhere else.
func TestKeepAliveSwitchOnlyWhereItWorks(t *testing.T) {
	h, _ := openSettings(t)
	if h.Exists("id:settings-keep-alive") {
		t.Fatal("the keep-alive switch shows on a build without the service")
	}
	h2, app, _ := keepAliveApp(t)
	h2.Press("id:home-settings-btn")
	h2.Find("id:screen-settings")
	h2.ScrollIntoView("id:settings-keep-alive")
	h2.Press("id:settings-keep-alive")
	if !app.BackgroundKeepAlive() {
		t.Fatal("pressing the switch did not turn the keep-alive on")
	}
}
