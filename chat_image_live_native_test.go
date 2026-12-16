package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// TestLiveNativeImageE2E sends a solid red image to real agents through the app's own path (upload beside
// the terminal, native paste, submit) and waits for the model to name the colour. It spends a few model
// calls, so it only runs with HERDR_TEST_NATIVE_IMAGE=1. HERDR_TEST_NATIVE_IMAGE_KINDS picks agents.
func TestLiveNativeImageE2E(t *testing.T) {
	if os.Getenv("HERDR_TEST_NATIVE_IMAGE") != "1" {
		t.Skip("set HERDR_TEST_NATIVE_IMAGE=1 to send real image messages to local agents")
	}
	rw, err := hc.DialLocal()
	if err != nil {
		t.Fatal(err)
	}
	c := hc.NewClient(rw)
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	if _, err := c.HelloFramed(ctx); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 128, 128))
	for y := range 128 {
		for x := range 128 {
			img.Set(x, y, color.RGBA{220, 20, 20, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)

	repo, _ := os.Getwd()
	scratch := t.TempDir()
	agents := map[string][]string{
		"claude":      {"claude"},
		"antigravity": {"agy"},
		// Trust the scratch folder for this run only (-c is not saved).
		"codex": {"codex", "-c", fmt.Sprintf("projects.%q.trust_level=\"trusted\"", scratch)},
	}
	dirs := map[string]string{"claude": repo, "antigravity": repo, "codex": scratch}
	kinds := strings.Fields(os.Getenv("HERDR_TEST_NATIVE_IMAGE_KINDS"))
	if len(kinds) == 0 {
		kinds = []string{"claude", "codex", "antigravity"}
	}
	const prompt = "这张图片是什么颜色？只用一个中文词回答，不要调用任何工具。"
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			argv := agents[kind]
			bin, err := exec.LookPath(argv[0])
			if err != nil {
				t.Skip(argv[0] + " not installed")
			}
			run, err := c.Run(ctx, hc.RunParams{Argv: append([]string{bin}, argv[1:]...), Cwd: dirs[kind], NoNotify: true, Size: &hc.InitialSize{Cols: 110, Rows: 36}})
			if err != nil {
				t.Fatal(err)
			}
			addr := run.Address
			defer func() { _, _ = c.Kill(ctx, addr); _ = c.Rm(ctx, addr) }()
			screen := func() string { r, _ := c.Read(ctx, addr, 0); return r.Text }
			// Wait for the prompt, stepping past session-only dialogs (Codex hooks review: Esc skips them).
			ready, last, stable := false, "", 0
			for i := 0; i < 60 && !ready; i++ {
				time.Sleep(700 * time.Millisecond)
				s := screen()
				if s == last {
					stable++
				} else {
					last, stable = s, 0
				}
				if strings.Contains(s, "esc skip") {
					_, _ = c.Keys(ctx, addr, "esc")
					continue
				}
				if strings.Contains(s, "esc close") || strings.Contains(s, "esc back") || strings.Contains(s, "Trust this folder") {
					continue // still behind a dialog
				}
				term, _ := c.Get(ctx, addr)
				ready = stable >= 2 && DetectHarnessKind(term) == kind && (term.StateWord() == "idle" || term.StateWord() == "live")
			}
			if !ready {
				t.Fatalf("%s never became ready:\n%s", kind, screen())
			}
			// A fresh Codex asks about untrusted hooks on its first keystroke: raise and skip that first.
			_, _ = c.Keys(ctx, addr, "space")
			time.Sleep(2 * time.Second)
			if strings.Contains(screen(), "esc skip") {
				_, _ = c.Keys(ctx, addr, "esc")
				time.Sleep(2 * time.Second)
			}
			_, _ = c.Keys(ctx, addr, "backspace")
			time.Sleep(500 * time.Millisecond)
			if os.Getenv("HERDR_TEST_NATIVE_IMAGE_DEBUG") == "1" {
				t.Logf("%s ready screen:\n%s", kind, tail(screen(), 12))
			}
			put, err := c.PutFile(ctx, addr, "red-probe.png", buf.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			native, err := submitChatImage(ctx, c, addr, put.Path, prompt, kind, chatNormal)
			if err != nil {
				t.Fatal(err)
			}
			if !native {
				t.Errorf("%s did not show the pasted image as an attachment", kind)
			}
			for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(2 * time.Second) {
				if s := screen(); strings.Contains(s, "红") {
					t.Logf("%s answered:\n%s", kind, tail(s, 14))
					return
				}
			}
			t.Fatalf("%s never named the colour:\n%s", kind, tail(screen(), 20))
		})
	}
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n "), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
