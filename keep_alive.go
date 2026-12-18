package main

import (
	"errors"
	"runtime"

	"github.com/nsgo-dev/nsgo/mobile"
)

// Background keep-alive (Android): a foreground service that keeps the process, and with it the
// SSH links and the notifications they raise, running after the person leaves the app. It is
// opt-in: it holds an ongoing notification and costs battery.
//
// What it does not do: Android 15 and later give the service about six hours in a day, counted
// again once the app is opened, and a phone in deep sleep still cuts the network, so a
// notification can arrive late. It asks for no wake lock.

// keepAliveProblem is why the keep-alive service is not running although it is switched on.
type keepAliveProblem uint8

const (
	keepAliveFine       keepAliveProblem = iota
	keepAliveTimedOut                    // the system's daily time for it ran out
	keepAliveNotAllowed                  // the system refused the start (the app was not in front)
	keepAliveFailed                      // any other failure
)

// keepAliveSession is the running service, as far as this file needs it.
type keepAliveSession interface {
	Stop()
	Ended() <-chan struct{}
	Err() error
}

// keepAliveAvailable reports whether this build has the service at all.
var keepAliveAvailable = func() bool { return runtime.GOOS == "android" }

// startKeepAliveService starts the service; a test replaces it.
var startKeepAliveService = func(title, body string) (keepAliveSession, error) {
	return mobile.StartDataSync(mobile.DataSyncOptions{
		Notification: mobile.DataSyncNotification{Title: title, Body: body},
	})
}

// keepAlive is the service's state. Every field belongs to the UI thread.
type keepAlive struct {
	session  keepAliveSession
	starting bool
	// waitResume holds a start that just failed or ran out of time until the app is next opened:
	// the system allows a start only from the foreground, and opening the app renews its time.
	waitResume bool
}

func keepAliveProblemOf(err error) keepAliveProblem {
	switch {
	case err == nil:
		return keepAliveFine
	case errors.Is(err, mobile.ErrDataSyncTimedOut):
		return keepAliveTimedOut
	case errors.Is(err, mobile.ErrDataSyncNotAllowed):
		return keepAliveNotAllowed
	}
	return keepAliveFailed
}

// BackgroundKeepAlive reports whether the person has switched the keep-alive on.
func (a *App) BackgroundKeepAlive() bool {
	return a.keepAliveOn != nil && a.keepAliveOn.Get()
}

// SetBackgroundKeepAlive switches the keep-alive on or off and starts or stops the service to match.
func (a *App) SetBackgroundKeepAlive(on bool) {
	a.keepAliveOn.Set(on)
	a.savePrefs()
	a.keepAlive.waitResume = false
	a.syncKeepAlive()
}

// keepAliveWanted reports whether the service should run now: switched on, on a build that has
// it, with at least one machine to stay connected to.
func (a *App) keepAliveWanted() bool {
	if !keepAliveAvailable() || !a.BackgroundKeepAlive() || a.pool == nil {
		return false
	}
	return len(a.pool.Snapshots()) > 0
}

// resumeKeepAlive runs when the app comes back to the front: a start the system refused, or a
// service whose time ran out, gets another try.
func (a *App) resumeKeepAlive() {
	a.keepAlive.waitResume = false
	a.syncKeepAlive()
}

// syncKeepAlive starts or stops the service to match keepAliveWanted. UI thread only.
func (a *App) syncKeepAlive() {
	k := &a.keepAlive
	if !a.keepAliveWanted() {
		if k.session != nil {
			s := k.session
			k.session = nil
			s.Stop()
			a.refreshAlertsLive()
		}
		if !a.BackgroundKeepAlive() {
			a.keepAliveProblem.Set(keepAliveFine)
		}
		return
	}
	if k.session != nil || k.starting || k.waitResume {
		return
	}
	k.starting = true
	title, body := tr().KeepAliveTitle(), tr().KeepAliveBody()
	go func() {
		s, err := startKeepAliveService(title, body)
		a.post(func() {
			k.starting = false
			if err != nil {
				k.waitResume = true
				a.keepAliveProblem.Set(keepAliveProblemOf(err))
				return
			}
			if !a.keepAliveWanted() {
				s.Stop()
				return
			}
			k.session = s
			a.keepAliveProblem.Set(keepAliveFine)
			a.refreshAlertsLive()
			go func() {
				<-s.Ended()
				a.post(func() {
					if k.session != s {
						return // stopped by syncKeepAlive
					}
					k.session = nil
					k.waitResume = true
					a.refreshAlertsLive()
					if p := keepAliveProblemOf(s.Err()); p != keepAliveFine {
						a.keepAliveProblem.Set(p)
					} else {
						a.keepAliveProblem.Set(keepAliveFailed)
					}
				})
			}()
		})
	}()
}

// keepAliveHint is the line under the keep-alive switch: what it does, or why it is not running.
func (a *App) keepAliveHint() string {
	if a.BackgroundKeepAlive() {
		switch a.keepAliveProblem.Get() {
		case keepAliveTimedOut:
			return tr().SettingsKeepAliveTimedOut()
		case keepAliveNotAllowed, keepAliveFailed:
			return tr().SettingsKeepAliveNotRunning()
		}
	}
	return tr().SettingsKeepAliveHint()
}
