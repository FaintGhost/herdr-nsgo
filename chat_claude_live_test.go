package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise Claude Code's real editor with no account or upstream model.
func TestLiveClaudeDelivery(t *testing.T) {
	if os.Getenv("HERDR_TEST_CLAUDE_DELIVERY") != "1" {
		t.Skip("requires local Claude Code and hc")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 24*time.Second)
	defer cancel()
	const prompt = "本地消息测试-731"
	received := make(chan int, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		count := 0
		for _, msg := range req.Messages {
			if msg.Role != "user" || !strings.Contains(string(msg.Content), prompt) {
				continue
			}
			var parts []struct{ Type, Text string }
			if err := json.Unmarshal(msg.Content, &parts); err != nil {
				t.Error(err)
				continue
			}
			// Claude also asks for a title with a text-only <session> summary.
			// The actual user turn contains the caption itself, not that wrapper.
			images, words := 0, 0
			for _, part := range parts {
				if part.Type == "image" {
					images++
				}
				if part.Type == "text" && strings.TrimSpace(reImagePlaceholder.ReplaceAllString(part.Text, "")) == prompt {
					words++
				}
			}
			if words > 0 {
				if images != 2 {
					t.Errorf("Claude received %d images, want two", images)
				}
				count += words
			}
		}
		if count > 0 {
			select {
			case received <- count:
			case <-ctx.Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `event: message_start
data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"reply-731"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}

event: message_stop
data: {"type":"message_stop"}

`)
	}))
	defer server.Close()
	config := fmt.Sprintf(`{"hasCompletedOnboarding":true,"theme":"dark","projects":{%q:{"hasTrustDialogAccepted":true}}}`, dir)
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	c, addr := isolatedEditor(t, ctx, dir, "CLAUDE_CONFIG_DIR="+dir, "ANTHROPIC_BASE_URL="+server.URL, "ANTHROPIC_AUTH_TOKEN=local-test", "ANTHROPIC_API_KEY=", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", bin, "--model", "claude-sonnet-4-6", "--tools", "", "--strict-mcp-config")
	screen := func() string { s, _ := c.Read(ctx, addr, 0); return s.Text }
	for deadline := time.Now().Add(7 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		v, err := c.Get(ctx, addr)
		if err != nil {
			t.Fatal(err)
		}
		if v.StateWord() == "idle" && strings.Contains(screen(), "❯") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(v.StateWord(), screen())
		}
	}
	paths := uploadTestPhotos(t, ctx, c, addr, true)
	if native, err := submitChatImages(ctx, c, addr, paths, prompt, "claude", chatNormal); err != nil || !native {
		t.Fatal(native, err, screen())
	}
	select {
	case n := <-received:
		if n != 1 {
			t.Fatal(n)
		}
	case <-time.After(6 * time.Second):
		t.Fatal(screen())
	}
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(80 * time.Millisecond) {
		if strings.Contains(screen(), "reply-731") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(screen())
		}
	}
}
