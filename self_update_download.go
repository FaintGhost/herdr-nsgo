package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

// maxUpdateBytes is the largest update package the app downloads; a release is a tenth of it.
var maxUpdateBytes int64 = 512 << 20

// downloadVerifiedUpdate fetches update's package into dir and returns its path once its size, SHA-256 and
// Ed25519 signature (made with the update signing key over the whole file) match the appcast. Nothing is
// written for a package that fails any of them. progress, when set, hears the bytes received and the expected total.
//
// The app does this itself on Android: NSGo 0.4 enables its own update download only inside its updater
// check, which the app skips so that third-party installers are not taken for an app store.
func downloadVerifiedUpdate(ctx context.Context, update core.UpdateCheck, dir string, progress func(loaded, total int64)) (string, error) {
	key, err := base64.StdEncoding.DecodeString(update.Key)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return "", errors.New(tr().SettingsUpdateBadKey())
	}
	sig, err := base64.StdEncoding.DecodeString(update.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return "", errors.New(tr().SettingsUpdateNoSignature())
	}
	u, err := url.Parse(update.Download)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New(tr().SettingsUpdateBadURL())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, update.Download, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "herdr-nsgo/"+appBuildVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", wrapError(tr().SettingsUpdateDownloadFailed(err.Error()), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(tr().SettingsUpdateDownloadHTTP(resp.StatusCode))
	}
	total := update.Size
	if total <= 0 {
		total = resp.ContentLength
	}
	// The package is held in memory until it is verified: stop at the size the appcast gives, or
	// at the cap when it gives none, so a server that never stops sending cannot fill it.
	limit := update.Size
	if limit <= 0 {
		limit = maxUpdateBytes
	}
	if limit > maxUpdateBytes || resp.ContentLength > limit {
		return "", errors.New(tr().SettingsUpdateTooLarge())
	}

	var data []byte
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		data = append(data, buf[:n]...)
		if int64(len(data)) > limit {
			return "", errors.New(tr().SettingsUpdateTooLarge())
		}
		if n > 0 && progress != nil {
			progress(int64(len(data)), total)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", wrapError(tr().SettingsUpdateDownloadInterrupted(rerr.Error()), rerr)
		}
	}

	if update.Size > 0 && int64(len(data)) != update.Size {
		return "", errors.New(tr().SettingsUpdateSizeMismatch(strconv.Itoa(len(data)), strconv.FormatInt(update.Size, 10)))
	}
	if update.SHA256 != "" && !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(data)), strings.TrimSpace(update.SHA256)) {
		return "", errors.New(tr().SettingsUpdateHashFailed())
	}
	if !ed25519.Verify(ed25519.PublicKey(key), data, sig) {
		return "", errors.New(tr().SettingsUpdateSignatureFailed())
	}
	name := filepath.Base(u.Path)
	if name == "" || name == "." || name == "/" {
		name = "herdr-nsgo-" + update.Version + ".apk"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name)
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		os.Remove(dst)
		return "", err
	}
	return dst, nil
}

// wrappedError says msg, a message for the user, and unwraps to the error it was made from.
type wrappedError struct {
	msg string
	err error
}

func (e *wrappedError) Error() string { return e.msg }
func (e *wrappedError) Unwrap() error { return e.err }

// wrapError is an error that says msg and wraps err, as fmt.Errorf's %w would.
func wrapError(msg string, err error) error { return &wrappedError{msg: msg, err: err} }
