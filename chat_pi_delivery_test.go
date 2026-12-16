package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// The real Pi editor must consume the submission, not just paint the paste. A loopback
// provider keeps the first turn busy and records what reaches the next model request.
func TestLivePiBusyDelivery(t *testing.T) {
	if os.Getenv("HERDR_TEST_PI_DELIVERY") != "1" {
		t.Skip("opt in to a disposable local hc terminal with Pi and a loopback model")
	}
	for _, mode := range []string{"follow-up", "steer", "promote", "reconnect"} {
		t.Run(mode, func(t *testing.T) { exercisePiDelivery(t, mode) })
	}
}

func exercisePiDelivery(t *testing.T, mode string) {
	pi, err := exec.LookPath("pi")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	requests := make(chan string, 8)
	finish := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		select {
		case requests <- string(body):
		case <-ctx.Done():
			return
		}
		select {
		case <-finish:
		case <-ctx.Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"test\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	defer cancel()
	dir := t.TempDir()
	config := fmt.Sprintf(`{"providers":{"localtest":{"baseUrl":%q,"api":"openai-completions","apiKey":"test","models":[{"id":"probe","name":"Probe","contextWindow":64000,"maxTokens":1024}]}}}`, server.URL+"/v1")
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	client, addr := isolatedEditor(t, ctx, dir, pi,
		"--agent-dir", dir, "--session-dir", dir, "--offline", "--no-tools", "--no-extensions",
		"--no-skills", "--no-context-files", "--no-mcp", "--no-approve",
		"--provider", "localtest", "--model", "probe", "begin-probe")
	if mode == "reconnect" {
		client = localTestClient(t, ctx)
	}
	next := func() string {
		t.Helper()
		select {
		case body := <-requests:
			return body
		case <-time.After(10 * time.Second):
			screen, _ := client.Read(ctx, addr, 0)
			t.Fatalf("no model request, disposable editor screen: %s", screen.Text)
			return ""
		}
	}
	if !strings.Contains(next(), "begin-probe") {
		t.Fatal("first prompt missing")
	}
	const follow = "检查构建进度-731"
	submit := chatQueue
	if mode == "steer" {
		submit = chatSteer
	}
	live, err := client.Get(ctx, addr)
	if err != nil || live.StateWord() != "working" {
		t.Fatalf("expected busy Pi, got %q (%v)", live.StateWord(), err)
	}
	// Use the app's own parser on the editor's real session file, before and after the model turn.
	receipts := func() int {
		t.Helper()
		files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		if err != nil || len(files) != 1 {
			t.Fatalf("expected one Pi session file, got %d (%v)", len(files), err)
		}
		data, err := client.FileRead(ctx, hc.FileReadParams{Path: files[0], Offset: 1, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, it := range ParseTranscriptLinesAt(FormatPi, strings.Split(data.Text, "\n"), data.First) {
			if it.Role == RoleUser && it.Text == follow {
				n++
			}
		}
		return n
	}
	if err := submitChat(ctx, client, addr, follow, "pi", submit); err != nil {
		t.Fatal(err)
	}
	// A byte reader would miss a paste sitting unsubmitted in the editor.
	select {
	case <-requests:
		t.Fatal("follow-up ran before the busy turn finished")
	case <-time.After(450 * time.Millisecond):
	}
	if mode == "promote" {
		if err := steerQueuedChat(ctx, client, addr, follow); err != nil {
			t.Fatal(err)
		}
	}
	want := "Follow-up: " + follow
	if mode == "promote" || mode == "steer" {
		want = "Steering: " + follow
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		screen, err := client.Read(ctx, addr, 0)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(screen.Text, "Operation aborted") {
			t.Fatal("steering aborted the active turn")
		}
		if strings.Contains(screen.Text, want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing %q in Pi: %s", want, screen.Text)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if got := receipts(); got != 0 {
		t.Fatalf("a queued message already has %d user echoes", got)
	}
	if mode == "reconnect" {
		client.Close()
	}
	close(finish)
	if mode == "reconnect" {
		client = localTestClient(t, ctx)
		after, err := client.Get(ctx, addr)
		if err != nil || after.CreatedMS != live.CreatedMS {
			t.Fatal("wrong terminal after reconnect", err)
		}
	}
	var req struct {
		Messages []struct {
			Role    string
			Content any
		}
	}
	if err := json.Unmarshal([]byte(next()), &req); err != nil {
		t.Fatal(err)
	}
	var count int
	for _, msg := range req.Messages {
		if msg.Role == "user" {
			count += strings.Count(fmt.Sprint(msg.Content), follow)
		}
	}
	if count != 1 {
		t.Fatalf("follow-up reached the next request %d times", count)
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		n := receipts()
		if n == 1 {
			break
		}
		if n > 1 || time.Now().After(deadline) {
			t.Fatalf("Pi transcript shows %d user echoes", n)
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Log("busy turn preserved, next request and transcript each contain one follow-up")
}
