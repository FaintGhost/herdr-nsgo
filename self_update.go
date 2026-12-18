package main

import (
	"context"
	"encoding/xml"
	"errors"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/updater"
)

// appBuildVersion is overridden at release build time via -ldflags "-X main.appBuildVersion=1.0.x".
var appBuildVersion = "1.0.0"

const (
	androidAppcastURL  = "https://github.com/FaintGhost/herdr-nsgo/releases/latest/download/appcast-android_arm64.xml"
	appUpdatePublicKey = "uVpT5oxc0ms2q3v2VWIl2l6GVKNcVyDGajrMsSVFn1U="
)

var reHTMLTag = regexp.MustCompile(`<[^>]+>`)

type sparkleRSS struct {
	Channel struct {
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			Version     string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle version"`
			ShortVer    string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle shortVersionString"`
			Enclosure   struct {
				URL         string `xml:"url,attr"`
				Length      int64  `xml:"length,attr"`
				Version     string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle version,attr"`
				ShortVer    string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle shortVersionString,attr"`
				SHA256      string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle sha256,attr"`
				EdSignature string `xml:"http://www.andymatuschak.org/xml-namespaces/sparkle edSignature,attr"`
			} `xml:"enclosure"`
		} `xml:"item"`
	} `xml:"channel"`
}

// appcastUpdate is the newest release the Android appcast lists, with what the app checks its
// package against before installing it: its size, SHA-256 and Ed25519 signature under Key.
type appcastUpdate struct {
	App, Current, Version, URL, Notes string
	Download, Signature, SHA256, Key  string
	Size                              int64
}

func parseAndroidAppcast(data []byte, currentVer string) (appcastUpdate, error) {
	var rss sparkleRSS
	if err := xml.Unmarshal(data, &rss); err != nil {
		return appcastUpdate{}, wrapError(tr().SettingsUpdateParseFailed(err.Error()), err)
	}
	if len(rss.Channel.Items) == 0 {
		return appcastUpdate{}, errors.New(tr().SettingsUpdateListEmpty())
	}
	it := rss.Channel.Items[0]
	ver := nonEmpty(strings.TrimSpace(it.Enclosure.ShortVer), nonEmpty(strings.TrimSpace(it.Enclosure.Version), nonEmpty(strings.TrimSpace(it.ShortVer), strings.TrimSpace(it.Version))))
	if ver == "" || strings.TrimSpace(it.Enclosure.URL) == "" {
		return appcastUpdate{}, errors.New(tr().SettingsUpdateListIncomplete())
	}
	notes := strings.TrimSpace(html.UnescapeString(reHTMLTag.ReplaceAllString(it.Description, "")))
	if r := []rune(notes); len(r) > 800 {
		notes = strings.TrimSpace(string(r[:800])) + "…"
	}
	return appcastUpdate{
		App:       "herdr-nsgo",
		Current:   currentVer,
		Version:   ver,
		URL:       nonEmpty(strings.TrimSpace(it.Link), "https://github.com/FaintGhost/herdr-nsgo/releases/latest"),
		Notes:     notes,
		Download:  strings.TrimSpace(it.Enclosure.URL),
		Signature: strings.TrimSpace(it.Enclosure.EdSignature),
		SHA256:    strings.TrimSpace(it.Enclosure.SHA256),
		Key:       appUpdatePublicKey,
		Size:      it.Enclosure.Length,
	}, nil
}

// compareSemVer compares dotted version strings like "1.0.4" and "1.0.0".
// Returns >0 if a > b, <0 if a < b, 0 if equal.
func compareSemVer(a, b string) int {
	pa := parseVerParts(a)
	pb := parseVerParts(b)
	n := max(len(pa), len(pb))
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return 0
}

func parseVerParts(v string) []int {
	s := strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return nil
	}
	raw := strings.Split(s, ".")
	out := make([]int, len(raw))
	for i, p := range raw {
		n, _ := strconv.Atoi(strings.TrimSpace(p))
		out[i] = n
	}
	return out
}

// CheckForAppUpdates checks for newer releases. On Android, it reads our signed GitHub Releases
// appcast directly and invokes core.InstallUpdateInBackground so third-party package installers
// (such as InstallerX Revived) are never misidentified as an app store.
func (a *App) CheckForAppUpdates(cx *core.Scope, background bool) {
	if cx == nil {
		return
	}
	if cx.Env().OS() != core.OSAndroid {
		if background {
			updater.CheckInBackground(cx)
		} else {
			updater.Check(cx)
		}
		return
	}
	if cx.UpdateActive() || a.selfUpdate.GetUntracked().Phase != updater.PhaseIdle {
		if !background {
			a.notifyToastWithKind(tr().SettingsUpdateBusy(), toastInfo)
		}
		return
	}
	if !background {
		a.notifyToastWithKind(tr().SettingsUpdateChecking(), toastInfo)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, androidAppcastURL, nil)
		if err != nil {
			if !background {
				a.notifyToastWithKind(tr().SettingsUpdateCheckFailed(err.Error()), toastError)
			}
			return
		}
		req.Header.Set("User-Agent", "herdr-nsgo/"+appBuildVersion)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			if !background {
				a.notifyToastWithKind(tr().SettingsUpdateCheckOffline(), toastError)
			}
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if !background {
				a.notifyToastWithKind(tr().SettingsUpdateCheckHTTP(resp.StatusCode), toastError)
			}
			return
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		if err != nil {
			if !background {
				a.notifyToastWithKind(tr().SettingsUpdateReadFailed(), toastError)
			}
			return
		}
		check, err := parseAndroidAppcast(body, appBuildVersion)
		if err != nil {
			if !background {
				a.notifyToastWithKind(err.Error(), toastError)
			}
			return
		}
		if compareSemVer(check.Version, appBuildVersion) <= 0 {
			if !background {
				a.notifyToastWithKind(tr().SettingsUpdateLatest(strings.TrimPrefix(appBuildVersion, "v")), toastInfo)
			}
			return
		}

		a.post(func() {
			msg := tr().SettingsUpdateFoundMessage(
				strings.TrimPrefix(check.Version, "v"),
				strings.TrimPrefix(appBuildVersion, "v"),
			)
			if check.Notes != "" {
				msg += "\n\n" + check.Notes
			}
			cx.ShowAlert(core.AlertConfig{
				Title:   tr().SettingsUpdateFoundTitle(),
				Message: msg,
				Actions: []core.AlertAction{
					{Label: tr().SettingsUpdateNow(), Role: core.AlertDefault},
					{Label: tr().SettingsUpdateLater(), Role: core.AlertCancel},
				},
				Cancelable: true,
			}, func(idx int) {
				if idx != 0 {
					return
				}
				a.startAndroidUpdateInstall(cx, check)
			})
		})
	}()
}

// selfUpdateState is the Android update the app downloads and installs itself (downloadVerifiedUpdate).
type selfUpdateState struct {
	Phase         updater.Phase
	Loaded, Total int64
}

// updateProgress is the update download or install under way, the app's own on Android, NSGo's elsewhere,
// with the fraction downloaded (0 when unknown).
func (a *App) updateProgress(cx *core.Scope) (updater.Phase, float64) {
	if own := a.selfUpdate.Get(); own.Phase != updater.PhaseIdle {
		if own.Total > 0 {
			return own.Phase, float64(own.Loaded) / float64(own.Total)
		}
		return own.Phase, 0
	}
	st := updater.Status(cx)
	return st.Phase, st.Fraction()
}

func (a *App) startAndroidUpdateInstall(cx *core.Scope, check appcastUpdate) {
	if cx == nil {
		return
	}
	if a.cx != nil {
		cx = a.cx // the download outlives the screen that started it
	}
	dir := cx.CacheDir()
	if dir == "" {
		dir = os.TempDir()
	}
	staging := filepath.Join(dir, "nsgo.updater")
	_ = os.RemoveAll(staging)

	a.notifyToastWithKind(tr().SettingsUpdateDownloadingVersion(strings.TrimPrefix(check.Version, "v")), toastInfo)
	a.selfUpdate.Set(selfUpdateState{Phase: updater.PhaseDownloading, Total: check.Size})
	failed := func(err error) {
		a.selfUpdate.Set(selfUpdateState{})
		cx.ShowAlert(core.AlertConfig{
			Title:   tr().SettingsUpdateFailedTitle(),
			Message: tr().SettingsUpdateFailedMessage(err.Error()),
			Actions: []core.AlertAction{
				{Label: tr().SettingsUpdateOpenRelease(), Role: core.AlertDefault},
				{Label: tr().CommonCancel(), Role: core.AlertCancel},
			},
			Cancelable: true,
		}, func(i int) {
			if i == 0 {
				cx.OpenURL(check.URL, nil)
			}
		})
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var reported int64
		path, err := downloadVerifiedUpdate(ctx, check, staging, func(loaded, total int64) {
			if loaded-reported < 256<<10 && loaded != total {
				return // a few hundred progress updates, not one per read
			}
			reported = loaded
			a.post(func() {
				a.selfUpdate.Set(selfUpdateState{Phase: updater.PhaseDownloading, Loaded: loaded, Total: total})
			})
		})
		a.post(func() {
			if err != nil {
				failed(err)
				return
			}
			a.selfUpdate.Set(selfUpdateState{Phase: updater.PhaseInstalling})
			core.InstallUpdate(cx, path, func(err error) {
				if err != nil {
					failed(err)
					return
				}
				a.selfUpdate.Set(selfUpdateState{})
				a.notifyToastWithKind(tr().SettingsUpdateVerified(), toastSuccess)
			})
		})
	}()
}

// androidUpdateCheckEvery is how often the Android build looks for a new version by itself.
const androidUpdateCheckEvery = 24 * time.Hour

// androidUpdateCheckDue reports whether a release build with 自动检查更新 on should look for a new
// version now, last being the Unix second of its last look. A development build (version 1.0.0)
// never does, and a last look in the future means the clock was set back, so it looks again.
func androidUpdateCheckDue(on bool, version string, last int64, now time.Time) bool {
	if !on || strings.TrimPrefix(version, "v") == "1.0.0" {
		return false
	}
	if last <= 0 {
		return true
	}
	since := now.Sub(time.Unix(last, 0))
	return since < 0 || since >= androidUpdateCheckEvery
}

// scheduleAndroidUpdateCheck looks for a new version a few seconds after launch, at most once a day,
// when 自动检查更新 is on. Other platforms leave this to NSGo's own updater.
func (a *App) scheduleAndroidUpdateCheck(cx *core.Scope) {
	if cx == nil || cx.Env().OS() != core.OSAndroid {
		return
	}
	if !androidUpdateCheckDue(a.autoUpdate.GetUntracked(), appBuildVersion, a.lastUpdateCheck, cx.WallTime()) {
		return
	}
	cx.AfterFunc(3*time.Second, func() {
		a.lastUpdateCheck = cx.WallTime().Unix()
		a.savePrefs()
		a.CheckForAppUpdates(cx, true)
	})
}
