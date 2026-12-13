package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every test gets its own hc terminal. Keep the control connection separate
// from the one a reconnect test drops, so cleanup works even on failure.
func localTestClient(t *testing.T, ctx context.Context) *Client {
	t.Helper()
	rw, err := dialLocal()
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(rw)
	t.Cleanup(func() { c.Close() })
	if _, err = c.HelloFramed(ctx); err != nil {
		t.Fatal(err)
	}
	return c
}
func isolatedEditor(t *testing.T, ctx context.Context, dir string, argv ...string) (*Client, string) {
	t.Helper()
	c := localTestClient(t, ctx)
	args := []string{"/usr/bin/env", "PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	term, err := c.Run(ctx, RunParams{Argv: append(args, argv...), Cwd: dir, NoNotify: true, Size: &InitialSize{Cols: 110, Rows: 35}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = c.Kill(cleanup, term.Address)
		if err := c.Rm(cleanup, term.Address); err != nil {
			t.Error(err)
		}
	})
	return c, term.Address
}

// The local Responses endpoint inspects the image and can request a single
// harmless file creation inside the test's private working directory.
func TestLiveCodexDelivery(t *testing.T) {
	if os.Getenv("HERDR_TEST_CODEX_DELIVERY") != "1" {
		t.Skip("requires local Codex and hc")
	}
	for _, action := range []string{"allow", "deny"} {
		t.Run(action, func(t *testing.T) { exerciseCodex(t, action == "allow") })
	}
}
func exerciseCodex(t *testing.T, allow bool) {
	dir := t.TempDir()
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	requests := make(chan []byte, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		select {
		case requests <- b:
		case <-ctx.Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_test\"}}\n\n")
		if bytes.Contains(b, []byte("核对附件-731")) && !bytes.Contains(b, []byte("call_probe")) {
			fmt.Fprint(w, `event: response.output_item.done
data: {"type":"response.output_item.done","item":{"type":"custom_tool_call","id":"ct_test","call_id":"call_probe","name":"apply_patch","input":"*** Begin Patch\n*** Add File: receipt.txt\n+test-only\n*** End Patch\n"}}

`)
		}
		fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[]}}\n\n")
	}))
	defer server.Close()
	config := fmt.Sprintf(`model_provider = "localtest"
model = "gpt-5.4"
check_for_update_on_startup = false
[model_providers.localtest]
name = "localtest"
base_url = %q
wire_api = "responses"
[projects.%q]
trust_level = "trusted"
`, server.URL+"/v1", dir)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	c, addr := isolatedEditor(t, ctx, dir, "CODEX_HOME="+dir, bin, "--no-alt-screen", "-s", "read-only", "-a", "on-request")
	screen := func() string { v, _ := c.Read(ctx, addr, 0); return v.Text }
	for deadline := time.Now().Add(12 * time.Second); ; time.Sleep(80 * time.Millisecond) {
		v, err := c.Get(ctx, addr)
		if err == nil && v.StateWord() == "idle" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(screen())
		}
	}
	picker := remotePicker{client: c, addr: addr, kind: "codex"}
	page, err := picker.open(ctx, false)
	if err != nil || len(page.rows) < 2 {
		t.Fatal(err, screen())
	}
	target := page.rows[0]
	effort, err := picker.apply(ctx, page, target)
	if err != nil || !effort.effort {
		t.Fatal(err, screen())
	}
	t.Logf("model %q, efforts %v", target, effort.rows)
	if _, err = picker.apply(ctx, effort, "High"); err != nil {
		t.Fatal(err, screen())
	}
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for i := range 32 {
		for j := range 32 {
			img.Set(i, j, color.RGBA{224, 16, 32, 255})
		}
	}
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	put, err := c.PutFile(ctx, addr, "probe.png", data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	const prompt = "核对附件-731"
	native, err := c.submitChatImage(ctx, addr, put.Path, prompt, "codex", chatNormal)
	if err != nil || !native {
		t.Errorf("attachment %t %v\n%s", native, err, screen())
	}
	select {
	case body := <-requests:
		var req struct {
			Model     string
			Reasoning struct{ Effort string }
			Input     []struct {
				Role    string
				Content []struct {
					Type, Text string
					URL        string `json:"image_url"`
				}
			}
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		t.Logf("request model %s effort %s", req.Model, req.Reasoning.Effort)
		if req.Reasoning.Effort != "high" || !strings.EqualFold(req.Model, target) {
			t.Error("selection did not take effect")
		}
		images, words := 0, 0
		for _, msg := range req.Input {
			if msg.Role != "user" {
				continue
			}
			for _, part := range msg.Content {
				if part.Type == "input_image" {
					images++
					_, payload, _ := strings.Cut(part.URL, ",")
					raw, err := base64.StdEncoding.DecodeString(payload)
					if err != nil {
						t.Fatal(err)
					}
					decoded, _, err := image.Decode(bytes.NewReader(raw))
					if err != nil {
						t.Fatal(err)
					}
					r, g, b, _ := decoded.At(10, 10).RGBA()
					if r < 50000 || g > 10000 || b > 12000 {
						t.Fatal("wrong image")
					}
				}
				words += strings.Count(part.Text, prompt)
			}
		}
		if images != 1 || words != 1 {
			t.Fatalf("got %d images and %d prompts", images, words)
		}
	case <-time.After(6 * time.Second):
		t.Fatal(screen())
	}
	var promptCard InteractivePrompt
	for deadline := time.Now().Add(6 * time.Second); ; time.Sleep(80 * time.Millisecond) {
		v, err := c.Get(ctx, addr)
		if err != nil {
			t.Fatal(err)
		}
		if CanInlineApprove(v) {
			p, ok := ParseInteractivePrompt(screen(), "codex", "permission")
			if ok && strings.Contains(p.Detail, "receipt.txt") {
				promptCard = p
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("missing approval", screen())
		}
	}
	req, err := inlineApprovalRequest(promptCard, allow)
	if err != nil {
		t.Fatal(err)
	}
	if err := DriveInteractivePrompt(ctx, c, addr, req); err != nil {
		t.Fatal(err, screen())
	}
	for deadline := time.Now().Add(6 * time.Second); ; time.Sleep(80 * time.Millisecond) {
		v, err := c.Get(ctx, addr)
		if err != nil {
			t.Fatal(err)
		}
		if v.StateWord() == "done" || v.StateWord() == "idle" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approval was not processed", screen())
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, "receipt.txt"))
	if allow && (err != nil || string(got) != "test-only\n") || !allow && !os.IsNotExist(err) {
		t.Fatalf("allow=%t file=%q err=%v", allow, got, err)
	}
	t.Logf("one image, one prompt, approval confirmed by filesystem (allow=%t)", allow)
}
