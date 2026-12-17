package main

import (
	"sync/atomic"
	"time"
)

// Away mode: what the app stops doing while nobody is looking at it, so the background
// keep-alive costs little more than the one link per machine that carries notifications.
//
// Each request wakes the phone's radio, and a cellular radio stays at full power for some
// seconds after the last packet (about ten on LTE), so a request every few seconds keeps it
// awake all the time. In the front the app probes every route every 5 s, keeps spare links
// to a machine's other addresses, polls an open chat every 1.5 s while its agent works and
// streams an open terminal's screen. Away, it keeps only the main links, each asked for one
// byte every awayPingEvery so a link that a phone network dropped is noticed and redialed.
// hc pushes what notifications need (events) over those links on its own.

const (
	// awayAfter is how long the app stays in the background before going away, so a quick
	// switch to another app keeps everything as it was.
	awayAfter = 30 * time.Second
	// awayPingEvery is how often, while away, each main link is asked for a byte.
	awayPingEvery = 60 * time.Second
)

// appAway reports whether the app is away: in the background for awayAfter or longer.
var appAway atomic.Bool

func isAway() bool { return appAway.Load() }

// goAway runs once the app has sat in the background for awayAfter: from then on the route pool
// only pings the main links now and then, spare links close, chats stop polling and the open
// terminal stops streaming.
func (u *uiController) goAway() {
	if appAway.Swap(true) {
		return
	}
	if st := u.activeTerm.GetUntracked(); st != nil {
		st.Detach()
	}
}

// comeBack undoes goAway when the app is in front again. The usual resume path then refreshes
// everything that may have gone stale.
func (u *uiController) comeBack(fontSize float32) {
	if !appAway.Swap(false) {
		return
	}
	if st := u.activeTerm.GetUntracked(); st != nil {
		st.ReattachIfDetached(fontSize)
	}
}
