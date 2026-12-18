package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// codexMock stands in for OpenAI's Responses API so that the real Codex runs with no account
// and no model. It is scripted the way claudeMock is: by a marker in the user's message.
type codexMock struct {
	server *httptest.Server

	mu       sync.Mutex
	scripts  map[string][]mockTurn
	requests []codexRequest
	names    map[string]string
	think    time.Duration
}

// codexThink is how long the stand-in model takes over an answer that sets no time of its own.
// A real model takes longer over an answer than over the thread's title, which Codex asks for
// at the same moment, and the stand-in keeps that order.
const codexThink = 1500 * time.Millisecond

type codexRequest struct {
	N      int
	Model  string
	Tools  []string
	Marker string
	Turn   int
	Items  []codexItem
}

// codexItem is one entry of a request's input: a message, a tool call or a tool's output.
type codexItem struct {
	Type   string
	Role   string
	Text   string // a message's words, or a tool's output
	Name   string
	CallID string
	Args   string
}

func newCodexMock() *codexMock {
	m := &codexMock{scripts: map[string][]mockTurn{}, names: map[string]string{}, think: codexThink}
	m.server = httptest.NewServer(http.HandlerFunc(m.serve))
	return m
}

func (m *codexMock) URL() string { return m.server.URL }

// Name sets the title the model gives a thread whose first message carries marker. Without it
// the thread is named after the marker, so that every thread of a test has its own name.
func (m *codexMock) Name(marker, title string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names[marker] = title
}

// Script sets what the model answers once a user message carries marker; see claudeMock.Script.
func (m *codexMock) Script(marker string, turns ...mockTurn) {
	if mockMarker.FindString(marker) != marker {
		panic("a mock marker looks like E2E:NAME-1, got " + marker)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scripts[marker] = turns
}

// Requests returns the main-loop requests that belonged to marker, oldest first.
func (m *codexMock) Requests(marker string) []codexRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []codexRequest
	for _, r := range m.requests {
		if r.Marker == marker {
			out = append(out, r)
		}
	}
	return out
}

// UserTexts returns the user-typed messages of marker's newest request, in order.
func (m *codexMock) UserTexts(marker string) []string {
	reqs := m.Requests(marker)
	if len(reqs) == 0 {
		return nil
	}
	var out []string
	for _, item := range reqs[len(reqs)-1].Items {
		if item.Type == "message" && item.Role == "user" && !codexClientText(item.Text) {
			out = append(out, item.Text)
		}
	}
	return out
}

// ToolOutput returns what Codex reported back for marker's newest call of the named tool.
func (m *codexMock) ToolOutput(marker, toolName string) (string, bool) {
	reqs := m.Requests(marker)
	prefix := "call_" + markerSlug(marker) + "_"
	for i := len(reqs) - 1; i >= 0; i-- {
		names := map[string]string{}
		for _, item := range reqs[i].Items {
			if item.Type == "function_call" {
				names[item.CallID] = item.Name
			}
		}
		items := reqs[i].Items
		for j := len(items) - 1; j >= 0; j-- {
			if items[j].Type == "function_call_output" && strings.HasPrefix(items[j].CallID, prefix) && names[items[j].CallID] == toolName {
				return items[j].Text, true
			}
		}
	}
	return "", false
}

func (m *codexMock) all() []codexRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]codexRequest(nil), m.requests...)
}

// codexClientText reports a user message Codex wrote itself, such as its environment note.
func codexClientText(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "<")
}

func (m *codexMock) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if !strings.HasSuffix(r.URL.Path, "/responses") {
		http.NotFound(w, r)
		return
	}
	var raw struct {
		Model string
		Tools []struct{ Type, Name string }
		Input []struct {
			Type    string
			Role    string
			Name    string
			CallID  string `json:"call_id"`
			Args    string `json:"arguments"`
			Output  json.RawMessage
			Content json.RawMessage
		}
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req := codexRequest{Model: raw.Model}
	for _, t := range raw.Tools {
		name := t.Name
		if name == "" {
			name = t.Type
		}
		req.Tools = append(req.Tools, name)
	}
	for _, in := range raw.Input {
		item := codexItem{Type: in.Type, Role: in.Role, Name: in.Name, CallID: in.CallID, Args: in.Args}
		if item.Type == "" && item.Role != "" {
			item.Type = "message"
		}
		item.Text = codexText(in.Content) + codexText(in.Output)
		req.Items = append(req.Items, item)
	}

	// Codex also asks the model for a thread title: that request carries no tools, and the
	// user's first message is quoted in it.
	title := "E2E"
	if len(req.Tools) == 0 {
		for _, item := range req.Items {
			if found := mockMarker.FindString(item.Text); found != "" {
				title = "线程 " + strings.TrimPrefix(found, "E2E:")
				m.mu.Lock()
				if name, ok := m.names[found]; ok {
					title = name
				}
				m.mu.Unlock()
				break
			}
		}
	}
	named, _ := json.Marshal(map[string]string{"title": title})
	turn := say(string(named))
	if len(req.Tools) > 0 {
		turn = say("好的。")
		at := -1
		for i, item := range req.Items {
			if item.Type != "message" || item.Role != "user" || codexClientText(item.Text) {
				continue
			}
			if found := mockMarker.FindAllString(item.Text, -1); len(found) > 0 {
				req.Marker, at = found[len(found)-1], i
			}
		}
		if at >= 0 {
			// Every call the mock hands out is named after its turn, so the turn to answer
			// next is one past the newest call Codex reports back.
			prefix := "call_" + markerSlug(req.Marker) + "_"
			for _, item := range req.Items[at+1:] {
				rest, ok := strings.CutPrefix(item.CallID, prefix)
				if !ok || item.Type != "function_call" {
					continue
				}
				n, _, _ := strings.Cut(rest, "_")
				if turn, err := strconv.Atoi(n); err == nil && turn+1 > req.Turn {
					req.Turn = turn + 1
				}
			}
		}
	}
	m.mu.Lock()
	req.N = len(m.requests) + 1
	if req.Marker != "" {
		turns, scripted := m.scripts[req.Marker]
		switch {
		case scripted && req.Turn < len(turns):
			turn = turns[req.Turn]
		case scripted:
			turn = say("E2E-DONE " + req.Marker)
		default:
			turn = say("收到 " + req.Marker)
		}
	}
	m.requests = append(m.requests, req)
	if turn.Delay == 0 && len(req.Tools) > 0 {
		turn.Delay = m.think
	}
	m.mu.Unlock()

	if turn.Delay > 0 {
		select {
		case <-time.After(turn.Delay):
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	type obj = map[string]any
	event := func(name string, data obj) {
		data["type"] = name
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	id := fmt.Sprintf("resp_e2e_%d", req.N)
	event("response.created", obj{"response": obj{"id": id}})
	for i, b := range turn.Blocks {
		if b.Tool == "" {
			event("response.output_item.done", obj{"item": obj{
				"type": "message", "id": fmt.Sprintf("msg_%d_%d", req.N, i), "role": "assistant",
				"content": []obj{{"type": "output_text", "text": b.Text}},
			}})
			continue
		}
		args, _ := json.Marshal(b.Input)
		event("response.output_item.done", obj{"item": obj{
			"type": "function_call", "id": fmt.Sprintf("fc_%d_%d", req.N, i),
			"call_id": fmt.Sprintf("call_%s_%d_%d", markerSlug(req.Marker), req.Turn, i),
			"name":    b.Tool, "arguments": string(args),
		}})
	}
	event("response.completed", obj{"response": obj{"id": id, "status": "completed", "output": []any{}, "usage": obj{
		"input_tokens": 64, "input_tokens_details": obj{"cached_tokens": 0},
		"output_tokens": 12, "output_tokens_details": obj{"reasoning_tokens": 0}, "total_tokens": 76,
	}}})
}

// codexText flattens a message's content or a tool's output, each a string or a list of parts.
func codexText(content json.RawMessage) string {
	if len(content) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var parts []struct{ Text string }
	if json.Unmarshal(content, &parts) != nil {
		return string(content)
	}
	var out []string
	for _, p := range parts {
		if p.Text != "" {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, "\n")
}

// writeCodexConfig points Codex at the stand-in model and trusts the rig's work folder, so
// that Codex starts on its prompt. extra lines go on top of the file.
func (r *e2eRig) writeCodexConfig(extra []string) error {
	config := strings.Join(extra, "\n") + fmt.Sprintf(`
model_provider = "localtest"
model = "gpt-5.4"
check_for_update_on_startup = false
[model_providers.localtest]
name = "localtest"
base_url = %q
wire_api = "responses"
[projects.%q]
trust_level = "trusted"
`, r.codex.URL()+"/v1", filepath.Join(r.home, "work"))
	return os.WriteFile(filepath.Join(r.home, ".codex", "config.toml"), []byte(config), 0o600)
}
