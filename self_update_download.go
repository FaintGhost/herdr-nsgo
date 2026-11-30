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
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

// downloadVerifiedUpdate fetches update's package into dir and returns its path once its size, SHA-256 and
// Ed25519 signature (made with the update signing key over the whole file) match the appcast. Nothing is
// written for a package that fails any of them. progress, when set, hears the bytes received and the expected total.
//
// The app does this itself on Android: NSGo 0.4 enables its own update download only inside its updater
// check, which the app skips so that third-party installers are not taken for an app store.
func downloadVerifiedUpdate(ctx context.Context, update core.UpdateCheck, dir string, progress func(loaded, total int64)) (string, error) {
	key, err := base64.StdEncoding.DecodeString(update.Key)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return "", errors.New("更新公钥无效")
	}
	sig, err := base64.StdEncoding.DecodeString(update.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return "", errors.New("更新包缺少有效签名")
	}
	u, err := url.Parse(update.Download)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("更新包地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, update.Download, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "herdr-nsgo/"+appBuildVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载失败（HTTP %d）", resp.StatusCode)
	}
	total := update.Size
	if total <= 0 {
		total = resp.ContentLength
	}

	var data []byte
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		data = append(data, buf[:n]...)
		if n > 0 && progress != nil {
			progress(int64(len(data)), total)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("下载中断：%w", rerr)
		}
	}

	if update.Size > 0 && int64(len(data)) != update.Size {
		return "", fmt.Errorf("更新包大小不符：%d，应为 %d", len(data), update.Size)
	}
	if update.SHA256 != "" && !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(data)), strings.TrimSpace(update.SHA256)) {
		return "", errors.New("更新包 SHA-256 校验失败")
	}
	if !ed25519.Verify(ed25519.PublicKey(key), data, sig) {
		return "", errors.New("更新包签名校验失败")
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
