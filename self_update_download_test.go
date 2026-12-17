package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

// signedUpdate serves apk and describes it the way the release appcast does, signed with a fresh key.
func signedUpdate(t *testing.T, apk []byte) (core.UpdateCheck, func(served []byte)) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := apk
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	return core.UpdateCheck{
		Version:   "1.0.16",
		Download:  srv.URL + "/herdr-nsgo-1.0.16-android-arm64.apk",
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, apk)),
		SHA256:    fmt.Sprintf("%x", sha256.Sum256(apk)),
		Key:       base64.StdEncoding.EncodeToString(pub),
		Size:      int64(len(apk)),
	}, func(served []byte) { body = served }
}

// Android builds can't use NSGo's own update download (NSGo 0.4 only enables it inside its updater check,
// which the app skips), so the app fetches and verifies the package itself before installing it.
func TestSelfUpdateDownloadVerifiesThePackage(t *testing.T) {
	apk := []byte(strings.Repeat("apk bytes ", 4096))
	upd, _ := signedUpdate(t, apk)
	var last [2]int64
	path, err := downloadVerifiedUpdate(t.Context(), upd, t.TempDir(), func(loaded, total int64) { last = [2]int64{loaded, total} })
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(apk) {
		t.Fatalf("staged package differs (err %v)", err)
	}
	if !strings.HasSuffix(path, ".apk") {
		t.Fatalf("staged package %q has no .apk name for the installer", path)
	}
	if last[0] != int64(len(apk)) || last[1] != int64(len(apk)) {
		t.Fatalf("last progress %v, want the whole package", last)
	}
}

func TestSelfUpdateDownloadRejectsATamperedPackage(t *testing.T) {
	apk := []byte(strings.Repeat("apk bytes ", 4096))
	for name, mutate := range map[string]func(*core.UpdateCheck, func([]byte)){
		"other bytes":  func(_ *core.UpdateCheck, serve func([]byte)) { serve([]byte(strings.Repeat("bad bytes ", 4096))) },
		"short":        func(_ *core.UpdateCheck, serve func([]byte)) { serve(apk[:100]) },
		"wrong digest": func(u *core.UpdateCheck, _ func([]byte)) { u.SHA256 = strings.Repeat("0", 64) },
		"other key": func(u *core.UpdateCheck, _ func([]byte)) {
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			u.Key = base64.StdEncoding.EncodeToString(pub)
		},
		"not signed": func(u *core.UpdateCheck, _ func([]byte)) { u.Signature = "" },
	} {
		t.Run(name, func(t *testing.T) {
			upd, serve := signedUpdate(t, apk)
			mutate(&upd, serve)
			dir := t.TempDir()
			if _, err := downloadVerifiedUpdate(t.Context(), upd, dir, nil); err == nil {
				t.Fatal("a package that fails verification was accepted")
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Fatalf("left %d files behind", len(left))
			}
		})
	}
}

// A server that sends more than the appcast says, or never stops, is cut off instead of filling memory.
func TestSelfUpdateDownloadStopsAtTheExpectedSize(t *testing.T) {
	apk := []byte(strings.Repeat("apk bytes ", 4096))
	upd, serve := signedUpdate(t, apk)
	serve(append(append([]byte(nil), apk...), make([]byte, 1<<20)...))
	if _, err := downloadVerifiedUpdate(t.Context(), upd, t.TempDir(), nil); err == nil || err.Error() != tr().SettingsUpdateTooLarge() {
		t.Fatalf("a package longer than the appcast says: err = %v", err)
	}

	// With no size in the appcast the cap applies.
	old := maxUpdateBytes
	maxUpdateBytes = 16 << 10
	t.Cleanup(func() { maxUpdateBytes = old })
	upd.Size = 0
	if _, err := downloadVerifiedUpdate(t.Context(), upd, t.TempDir(), nil); err == nil || err.Error() != tr().SettingsUpdateTooLarge() {
		t.Fatalf("a package over the cap: err = %v", err)
	}
}
