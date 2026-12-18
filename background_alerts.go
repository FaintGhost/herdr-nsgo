package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
)

// Background check: while the app is closed or suspended, the system wakes it every so often
// (15 minutes at the shortest, often later) to look at each machine once and notify about any
// session that started waiting on the person since they last saw it. Without it, a session that
// blocks on a permission while the phone is in a pocket says nothing until the app is opened.
//
// The live connections raise these alerts themselves while the app is in front or the keep-alive
// service holds them, so a check then does nothing (liveAlerts).

const (
	// bgSeenKey holds the waiting sessions already shown or notified, by session, with their machine.
	bgSeenKey = "herdr-nsgo.bg-alerts.v1"
	// bgLangKey is the language the app was last shown in, for words written without a view.
	bgLangKey = "herdr-nsgo.shown-lang"
	// bgCheckEvery is the interval asked of the system, which picks the times.
	bgCheckEvery = core.MinBackgroundRefreshInterval
	// bgDialTimeout bounds one machine's connect, hello and list.
	bgDialTimeout = 25 * time.Second
)

// liveAlerts is set while the running app's own connections raise alerts: its views are in front,
// or the keep-alive service holds the connections in the background.
var liveAlerts atomic.Bool

// bgSeenEntry is one waiting session: the state it waited in, and the machine whose list showed it.
type bgSeenEntry struct {
	Sig  string `json:"sig"`
	Host string `json:"host"`
}

// needsYouSignature names one wait: a session that answers and then waits again is news again.
func needsYouSignature(t hc.Terminal) string {
	kind, msg := "", ""
	if t.Status != nil {
		kind, msg = t.Status.Kind, strings.TrimSpace(t.Status.Msg)
	}
	var at uint64
	if t.StatusMS != nil {
		at = *t.StatusMS
	}
	return fmt.Sprintf("%s:%s:%d:%s", t.StateWord(), kind, at, msg)
}

// bgSessionID names a session across machines: by its own machine's core where the list says it.
func bgSessionID(coreID, hostID, addr string) string {
	if on, local := hc.SplitMachineAddr(addr); on != "" {
		return "m:" + on + "/" + local
	}
	if coreID != "" {
		return coreID + "::" + addr
	}
	return hostID + "::" + addr
}

func loadBgSeen(st core.Storage) map[string]bgSeenEntry {
	seen := map[string]bgSeenEntry{}
	if raw, ok := st.GetItem(bgSeenKey); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &seen)
	}
	return seen
}

func saveBgSeen(st core.Storage, seen map[string]bgSeenEntry) {
	if raw, err := json.Marshal(seen); err == nil {
		st.SetItem(bgSeenKey, string(raw))
	}
}

// bgCheckMu keeps a check and the app's own record of what the person has seen from interleaving.
var bgCheckMu sync.Mutex

// markSeenWaiting records every session waiting now as seen, so a later check notifies only what
// starts waiting after this: called as the app leaves the front, where the person saw them.
func (a *App) markSeenWaiting() {
	if a.cx == nil {
		return
	}
	bgCheckMu.Lock()
	defer bgCheckMu.Unlock()
	st := a.cx.Storage()
	seen := loadBgSeen(st)
	for _, it := range a.aggTerms.Get() {
		if !it.Terminal.NeedsYou() {
			continue
		}
		coreID := it.PeerCoreID
		if coreID == "" {
			coreID = it.CoreID
		}
		seen[bgSessionID(coreID, it.Key.InstanceID, it.Key.Addr)] = bgSeenEntry{Sig: needsYouSignature(it.Terminal), Host: it.Key.InstanceID}
	}
	saveBgSeen(st, seen)
}

// syncBackgroundChecks asks the system for background checks while alerts are on, and stops them
// when they are off.
func (a *App) syncBackgroundChecks() {
	if a.cx == nil || !a.cx.Env().CanBackgroundRefresh() {
		return
	}
	if a.notifyAlerts.Get() {
		_ = core.ScheduleBackgroundRefresh(bgCheckEvery)
	} else {
		_ = core.CancelBackgroundRefresh()
	}
}

// setInFront records whether the app's views are in front, on the UI thread.
func (a *App) setInFront(front bool) {
	a.inFront = front
	a.refreshAlertsLive()
}

// refreshAlertsLive records whether the app's own connections raise alerts now: its views are in
// front, or the keep-alive service holds the connections. As they stop, what waits now counts as
// seen, since the person had it in front of them.
func (a *App) refreshAlertsLive() {
	live := a.inFront || a.keepAlive.session != nil
	if !live && liveAlerts.Load() {
		a.markSeenWaiting()
	}
	liveAlerts.Store(live)
}

// bgDial opens a machine's transport in a background check; a test replaces it.
var bgDial = func(ctx context.Context, h hc.Host, tofu *hc.TOFUStore) (io.ReadWriteCloser, error) {
	if dialHostForTest != nil {
		return dialHostForTest(ctx, h)
	}
	return hc.DialWithTOFU(ctx, h, tofu)
}

// bgWaiting is one session found waiting by a check.
type bgWaiting struct {
	id     string
	host   hc.Host
	coreID string
	term   hc.Terminal
}

// backgroundCheck is the handler core.OnBackgroundRefresh runs.
func backgroundCheck(r *core.BackgroundRefresh) error {
	if liveAlerts.Load() {
		return nil
	}
	st := r.Storage()
	prefs := defaultPrefs()
	if raw, ok := st.GetItem(prefsKey); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &prefs)
	}
	if !prefs.NotifyAlerts {
		return nil
	}
	var hosts []hc.Host
	if raw, ok := st.GetItem(hostsKey); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &hosts)
	}
	if len(hosts) == 0 {
		return nil
	}
	if l, _ := shownLang.Load().(string); l == "" {
		if l, ok := st.GetItem(bgLangKey); ok {
			setShownLang(l)
		}
	}
	// A machine whose key nobody has confirmed stays unreached: only the app's views can ask.
	var pins []hc.TOFURecord
	if raw, ok := st.GetItem(tofuStorageKey); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &pins)
	}
	tofu := hc.NewSavedTOFUStore(pins, nil)
	secrets := backgroundSecrets(r.Secrets())

	ctx := r.Context()
	var mu sync.Mutex
	var found []bgWaiting
	answered := map[string]bool{}
	var wg sync.WaitGroup
	for _, h := range hosts {
		if !h.IsEnabled() {
			continue
		}
		wg.Add(1)
		go func(h hc.Host) {
			defer wg.Done()
			coreID, terms, err := bgList(ctx, resolveHostCredentials(secrets, h), tofu)
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			answered[h.EffectiveID()] = true
			for _, t := range terms {
				if t.NeedsYou() {
					found = append(found, bgWaiting{id: bgSessionID(coreID, h.EffectiveID(), t.Address), host: h, coreID: coreID, term: t})
				}
			}
		}(h)
	}
	wg.Wait()

	bgCheckMu.Lock()
	defer bgCheckMu.Unlock()
	if liveAlerts.Load() {
		// The app came to the front during the check: it shows these itself.
		return nil
	}
	seen := loadBgSeen(st)
	now := map[string]bool{}
	for _, w := range found {
		if now[w.id] {
			continue // the same session through two machines' lists
		}
		now[w.id] = true
		sig := needsYouSignature(w.term)
		if seen[w.id].Sig == sig {
			continue
		}
		if _, err := r.Notify(waitingNotification(w.host, w.term)); err != nil && ctx.Err() != nil {
			break
		}
		seen[w.id] = bgSeenEntry{Sig: sig, Host: w.host.EffectiveID()}
	}
	// A session no longer waiting on a machine that answered is forgotten, so its next wait is news.
	for id, e := range seen {
		if answered[e.Host] && !now[id] {
			delete(seen, id)
		}
	}
	saveBgSeen(st, seen)
	return nil
}

// bgList connects to one machine and lists its sessions.
func bgList(ctx context.Context, h hc.Host, tofu *hc.TOFUStore) (string, []hc.Terminal, error) {
	ctx, cancel := context.WithTimeout(ctx, bgDialTimeout)
	defer cancel()
	rw, err := bgDial(ctx, h, tofu)
	if err != nil {
		return "", nil, err
	}
	c := hc.NewClient(rw)
	defer c.Close()
	hello, err := c.HelloFramed(ctx)
	if err != nil {
		return "", nil, err
	}
	list, err := c.List(ctx, false)
	if err != nil {
		return "", nil, err
	}
	return hello.Core.ID, list.Terminals, nil
}

// waitingNotification is the notification for a session waiting on the person, as the live
// connections word it; pressing it opens the session.
func waitingNotification(h hc.Host, t hc.Terminal) core.Notification {
	body := firstLine(t.Status, t)
	if strings.TrimSpace(body) == "" {
		body = tr().AppNotifyTapToView()
	}
	label := h.Label
	if label == "" {
		label = h.EffectiveID()
	}
	return core.Notification{
		ID:    TermKey{InstanceID: h.EffectiveID(), Addr: t.Address}.String(),
		Title: fmt.Sprintf("%s · %s", t.Label(), attentionWhy(t)),
		Body:  fmt.Sprintf("[%s] %s", label, body),
	}
}

// backgroundSecrets is the app's secret store as a check reads it, without a view.
func backgroundSecrets(native core.Secrets) SecretBackend {
	var fb SecretBackend
	if dir, err := os.UserConfigDir(); err == nil {
		if f, err := NewFileSecretStore(filepath.Join(dir, "herdr-nsgo", "secrets.enc")); err == nil {
			fb = f
		}
	}
	if fb == nil {
		fb = newMemSecretStore()
	}
	return newNsgoSecretStore(native, fb)
}
