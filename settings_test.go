package main

import (
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/updater"
)

func openSettings(t *testing.T) (*nsgotest.App, *App) {
	t.Helper()
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(390, 844))
	h.Press("id:home-settings-btn")
	h.Find("id:screen-settings")
	return h, app
}

// The settings page reads top to bottom in the board's order, in plain words.
func TestSettingsHomeReadsInOrder(t *testing.T) {
	h, _ := openSettings(t)
	var lastY core.Points = -1
	for _, title := range []string{"appearance", "chat", "notifications", "snippets", "security", "updates", "about"} {
		v := h.Find("id:settings-section-" + title)
		h.ScrollIntoView("id:settings-section-" + title)
		y := v.WindowFrame().Origin.Y + h.Find("id:settings-scroll").Offset.Y
		if y <= lastY {
			t.Fatalf("section %q at %v comes before the one above it (%v)", title, y, lastY)
		}
		lastY = y
	}
	for _, jargon := range []string{"LRU", "TOFU", "authorized_keys", "观察模式", "帧缓存"} {
		if n := len(h.Query("text:/" + jargon + "/")); n != 0 {
			t.Errorf("the settings page still says %q", jargon)
		}
	}
	for _, id := range []string{"settings-open-theme", "settings-open-fonts", "settings-vt-dark", "font-dec-btn", "font-inc-btn",
		"settings-send-mode-queue", "settings-send-mode-steer", "settings-observe-default", "settings-notify",
		"settings-open-snippets", "settings-open-key", "settings-open-hosts", "settings-auto-update", "settings-check-update-btn", "settings-tokens-btn"} {
		h.Find("id:" + id)
	}
}

// One stepper sets the terminal's font size; segments set the theme mode and how a busy agent gets messages.
func TestSettingsStepperAndSegments(t *testing.T) {
	h, a := openSettings(t)
	before := a.vtFontSize.Get()
	h.Press("id:font-inc-btn")
	if a.vtFontSize.Get() != before+1 {
		t.Fatalf("font size %v after +, want %v", a.vtFontSize.Get(), before+1)
	}
	h.Find("text:/^13 px$/")
	h.Press("id:font-dec-btn")
	h.Press("id:theme-dark")
	if a.themeMode.Get() != ThemeDark {
		t.Fatal("the dark segment did not set the theme")
	}
	h.Press("id:settings-send-mode-steer")
	if a.DefaultSendMode() != chatSteer {
		t.Fatal("the steer segment did not set the send mode")
	}
}

// Keeping recent sessions' screens is not a choice any more: a stored "off" reads as on.
func TestFrameCacheAlwaysOn(t *testing.T) {
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.Storage().SetItem(prefsKey, `{"frame_cache_on":false,"vt_font_size":12}`)
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(390, 844))
	if !app.frameCacheOn.Get() {
		t.Fatal("a stored off turned the screen cache off")
	}
	h.Press("id:home-settings-btn")
	if n := len(h.Query("id:settings-frame-cache")); n != 0 {
		t.Fatal("the settings page still offers the screen cache switch")
	}
}

// Each of the three rows opens its page, and both its back button and the system's back return here.
func TestSettingsSubpagesBack(t *testing.T) {
	h, _ := openSettings(t)
	for _, p := range []string{"snippets", "key", "hosts"} {
		h.ScrollIntoView("id:settings-open-" + p)
		h.Press("id:settings-open-" + p)
		h.Find("id:screen-settings-" + p)
		h.Press("id:settings-" + p + "-back-btn")
		h.Find("id:screen-settings")

		h.ScrollIntoView("id:settings-open-" + p)
		h.Press("id:settings-open-" + p)
		h.Find("id:screen-settings-" + p)
		h.Back()
		h.Find("id:screen-settings")
	}
}

func findSnippet(a *App, label string) (Snippet, bool) {
	for _, s := range a.snippets.Get() {
		if s.Label == label {
			return s, true
		}
	}
	return Snippet{}, false
}

// Snippets are added and edited in one sheet; deleting lives in that sheet, never on the list.
func TestSnippetsAddEditDelete(t *testing.T) {
	h, a := openSettings(t)
	h.ScrollIntoView("id:settings-open-snippets")
	h.Press("id:settings-open-snippets")
	h.Find("id:screen-settings-snippets")
	if n := len(h.Query("text:删除")); n != 0 {
		t.Fatal("the snippets list shows delete buttons")
	}
	count := len(a.snippets.Get())

	h.Press("id:snippets-add-btn")
	h.Find("id:snippet-sheet")
	if n := len(h.Query("id:snippet-delete-btn")); n != 0 {
		t.Fatal("a new snippet offers to delete itself")
	}
	h.Type("id:snippet-label-input", "只有名称")
	h.Press("id:snippet-save-btn")
	if len(a.snippets.Get()) != count {
		t.Fatal("a snippet with nothing to send was saved")
	}
	h.Type("id:snippet-text-input", "make deploy")
	h.Press("id:snippet-binding")
	h.Press("id:snippet-save-btn")
	if len(a.snippets.Get()) != count || len(h.Query("id:snippet-sheet")) != 1 {
		t.Fatal("text that is no key combination was saved to send as keys")
	}
	h.Press("id:snippet-binding")
	h.Press("id:snippet-save-btn")
	if n := len(h.Query("id:snippet-sheet")); n != 0 {
		t.Fatal("saving left the sheet open")
	}
	sn, ok := findSnippet(a, "只有名称")
	if !ok || sn.Text != "make deploy" || sn.Binding || len(a.snippets.Get()) != count+1 {
		t.Fatalf("saved %+v (ok=%v), %d snippets", sn, ok, len(a.snippets.Get()))
	}

	h.Press("id:snippet-row-" + sn.ID)
	h.Find("id:snippet-sheet")
	h.Clear("id:snippet-label-input")
	h.Type("id:snippet-label-input", "部署")
	h.Clear("id:snippet-text-input")
	h.Type("id:snippet-text-input", "C-b d")
	h.Press("id:snippet-binding")
	h.Press("id:snippet-save-btn")
	if got, ok := findSnippet(a, "部署"); !ok || got.ID != sn.ID || !got.Binding || got.Text != "C-b d" || len(a.snippets.Get()) != count+1 {
		t.Fatalf("editing made %+v (ok=%v), %d snippets", got, ok, len(a.snippets.Get()))
	}

	h.Press("id:snippet-row-" + sn.ID)
	h.Press("id:snippet-delete-btn")
	if _, ok := findSnippet(a, "部署"); ok || len(a.snippets.Get()) != count {
		t.Fatal("deleting from the sheet left the snippet")
	}
}

func openSettingsPage(t *testing.T, page string) (*nsgotest.App, *App) {
	t.Helper()
	h, a := openSettings(t)
	h.ScrollIntoView("id:settings-open-" + page)
	h.Press("id:settings-open-" + page)
	h.Find("id:screen-settings-" + page)
	return h, a
}

// The key page has one thing to do: copy the command that authorizes this phone on another machine.
func TestKeyPageCopiesAuthorizationCommand(t *testing.T) {
	h, a := openSettingsPage(t, "key")
	h.Find("text:让其他机器信任这台手机")
	h.Press("id:key-copy-btn")
	if want := hc.AuthorizedKeysCommand(a.localPubKey.Get()); h.Clipboard != want {
		t.Fatalf("copied %q, want %q", h.Clipboard, want)
	}
	if n := len(h.Query("id:key-public-text")); n != 0 {
		t.Fatal("the public key shows before it is asked for")
	}
	h.Press("id:key-show-public")
	h.Find("id:key-public-text")
	h.Press("id:key-copy-public-btn")
	if h.Clipboard != a.localPubKey.Get() {
		t.Fatalf("copied %q, want the public key", h.Clipboard)
	}
}

// Making a new key is behind the ⋯ menu and a confirmation that says every machine must authorize it again.
func TestKeyRegenerateAsksFirst(t *testing.T) {
	h, a := openSettingsPage(t, "key")
	before := a.localPubKey.Get()
	if n := len(h.Query("id:key-regenerate")); n != 0 {
		t.Fatal("regenerating is on the page, not in the menu")
	}
	h.Press("id:key-more-btn")
	h.Press("id:key-regenerate")
	h.Find("id:key-regenerate-dialog")
	h.Find("text:/旧密钥会作废，所有机器都要重新授权/")
	h.Press("id:key-regenerate-cancel")
	if n := len(h.Query("id:key-regenerate-dialog")); n != 0 || a.localPubKey.Get() != before {
		t.Fatal("cancelling left the dialog or changed the key")
	}
	h.Press("id:key-more-btn")
	h.Press("id:key-regenerate")
	h.Press("id:key-regenerate-confirm")
	h.Settle()
	if a.localPubKey.Get() == before || a.localPubKey.Get() == "" {
		t.Fatal("confirming did not make a new key")
	}
}

func openHostsPage(t *testing.T, recs ...hc.TOFURecord) (*nsgotest.App, *App) {
	t.Helper()
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		for _, r := range a.tofu.List() {
			a.tofu.Revoke(r.HostID)
		}
		for _, r := range recs {
			a.tofu.Pin(r)
		}
		a.tofuRecords.Set(a.tofu.List())
		app = a
		return root
	}, nsgotest.Size(390, 844))
	h.Press("id:home-settings-btn")
	h.ScrollIntoView("id:settings-open-hosts")
	h.Press("id:settings-open-hosts")
	h.Find("id:screen-settings-hosts")
	return h, app
}

// Each trusted host shows where it is and when it was first seen; its sheet shows the whole
// fingerprint and is the only place trust is revoked.
func TestHostsRevokeFromSheet(t *testing.T) {
	first := time.Date(time.Now().Year(), 11, 23, 12, 0, 0, 0, time.Local).UnixMilli()
	fp := "SHA256:Hk2v9QmXo4Lw0bJ1sE7tYc3uNfR8aZpG5dKiV6xWq0M"
	h, a := openHostsPage(t,
		hc.TOFURecord{HostID: "kr", Address: "100.97.151.80:22", Fingerprint: fp, FirstSeenMS: first},
		hc.TOFURecord{HostID: "mac", Address: "100.64.0.10:22", Fingerprint: "SHA256:other", FirstSeenMS: first},
	)
	h.Find("text:kr-prod")
	h.Find("text:/100\\.97\\.151\\.80:22 · 首次连接 11 月 23 日/")
	if n := len(h.Query("text:撤销信任")); n != 0 {
		t.Fatal("the list offers to revoke trust")
	}
	h.Press("id:host-row-kr")
	h.Find("id:host-sheet")
	h.Find("text:" + fp)
	// Revoking never brings a question back: the next connection trusts whichever key answers.
	h.Find("id:host-revoke-note")
	if n := len(h.Query("text:/重新询问/")); n != 0 {
		t.Fatal("the page promises a trust question the app never asks")
	}
	h.Press("id:host-revoke-btn")
	h.Settle()
	if _, ok := a.tofu.Get("kr"); ok {
		t.Fatal("revoking left the host trusted")
	}
	if n := len(h.Query("id:host-sheet")); n != 0 {
		t.Fatal("revoking left the sheet open")
	}
	if n := len(h.Query("id:host-row-kr")); n != 0 {
		t.Fatal("a revoked host is still listed")
	}
	h.Find("id:host-row-mac")
}

// With no trusted hosts the page says so.
func TestHostsEmptyState(t *testing.T) {
	h, _ := openHostsPage(t)
	h.Find("text:还没有信任过任何主机")
}

// Commands, keys, fingerprints and what a snippet sends read in the app's own monospace font,
// which is bundled; the platform's generic monospace is not one on every Android phone.
func TestSettingsCodeReadsInAppMono(t *testing.T) {
	mono := func(t *testing.T, h *nsgotest.App, a *App, sel string, oneLine bool) {
		t.Helper()
		v := h.Find(sel)
		if v.TextStyle.Font.Family != a.MonoFontFamily() {
			t.Errorf("%s is in %q, want the app's mono %q", sel, v.TextStyle.Font.Family, a.MonoFontFamily())
		}
		if oneLine && v.MaxLines != 1 {
			t.Errorf("%s takes %d lines, want one", sel, v.MaxLines)
		}
	}
	h, a := openSettingsPage(t, "key")
	mono(t, h, a, "text:/^echo \"ssh-ed25519 /", false)
	h.Press("id:key-show-public")
	mono(t, h, a, "text:/^ssh-ed25519 /", false)

	h, a = openSettingsPage(t, "snippets")
	mono(t, h, a, "text:git status --short", true)

	h, a = openHostsPage(t, hc.TOFURecord{HostID: "kr", Address: "100.97.151.80:22", Fingerprint: "SHA256:abc", FirstSeenMS: 1})
	h.Press("id:host-row-kr")
	mono(t, h, a, "text:SHA256:abc", false)
}

// The version row says where an update is: the version and "check", downloading (with its share
// when known), installing.
func TestSettingsUpdateRowStates(t *testing.T) {
	h, a := openSettings(t)
	h.ScrollIntoView("id:settings-check-update-btn")
	h.Find("text:/^v.* · 检查更新$/")
	h.Post(func() { a.selfUpdate.Set(selfUpdateState{Phase: updater.PhaseDownloading, Loaded: 40, Total: 100}) })
	h.Settle()
	h.Find("text:下载中 · 40%")
	h.Post(func() { a.selfUpdate.Set(selfUpdateState{Phase: updater.PhaseDownloading}) })
	h.Settle()
	h.Find("text:下载中…")
	h.Post(func() { a.selfUpdate.Set(selfUpdateState{Phase: updater.PhaseInstalling}) })
	h.Settle()
	h.Find("text:安装中…")
	h.Post(func() { a.selfUpdate.Set(selfUpdateState{}) })
	h.Settle()
	h.Find("text:/^v.* · 检查更新$/")
}

// A sheet with fields rises above the software keyboard, so what is typed and its Save stay in sight.
func TestSheetRisesAboveKeyboard(t *testing.T) {
	h, _ := openSettingsPage(t, "snippets")
	h.Press("id:snippets-add-btn")
	h.Find("id:snippet-sheet")
	h.SetEnvironment(core.Environment{KeyboardHeight: 300})
	h.Settle()
	for _, id := range []string{"snippet-text-input", "snippet-save-btn"} {
		f := h.Find("id:" + id).WindowFrame()
		if bottom := f.Origin.Y + f.Size.Height; bottom > 844-300 {
			t.Errorf("%s ends at %v, under the keyboard that starts at %v", id, bottom, 844-300)
		}
	}
}

// The snippet sheet's fields sit in no scroll: on Android a focused field inside the sheet's
// scroll was scrolled out of sight as the keyboard rose. Each field is a labelled, touch-tall box,
// what it sends in monospace, and deleting is a quiet red link, as snip-a draws it.
func TestSnippetSheetFieldsAsDrawn(t *testing.T) {
	h, a := openSettingsPage(t, "snippets")
	h.Press("id:snippet-row-" + a.snippets.Get()[0].ID)
	sheet := h.Find("id:snippet-sheet")
	for _, id := range []string{"snippet-label-input", "snippet-text-input"} {
		v := h.Find("id:" + id)
		for p := v.Parent; p != nil && p != sheet; p = p.Parent {
			if p.Kind == nsgotest.KindScroll {
				t.Errorf("%s is inside the sheet's scroll", id)
				break
			}
		}
		if f := v.WindowFrame(); f.Size.Height < 24 {
			t.Errorf("%s is %v tall", id, f.Size.Height)
		}
	}
	h.Find("text:名称")
	h.Find("text:/^发送的内容/")
	if fam := h.Find("id:snippet-text-input").Input.Style.Font.Family; fam != a.MonoFontFamily() {
		t.Errorf("what a snippet sends is typed in %q, want the app's mono", fam)
	}
	h.Find("id:snippet-delete-btn")
	h.Find("id:snippet-text-field")
}

// The key page opens with the key tile above its one sentence, as key-b draws it, and previews the
// command short: the line that adds the key, the key cut in its middle.
func TestKeyPageAsDrawn(t *testing.T) {
	h, a := openSettingsPage(t, "key")
	h.Find("id:key-icon")
	pub := a.localPubKey.Get()
	v := h.Find("text:/^echo \"ssh-ed25519 .*…/")
	if !strings.HasSuffix(v.Text, ">> ~/.ssh/authorized_keys") || len(v.Text) >= len(hc.AuthorizedKeysCommand(pub)) {
		t.Fatalf("the preview %q is no shorter than the command", v.Text)
	}
}
