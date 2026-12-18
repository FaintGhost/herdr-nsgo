package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"time"
)

// claudeMock stands in for Anthropic's Messages API so that the real Claude Code runs with no
// account and no model. A test writes a marker such as "E2E:ASK-7" into the message it sends
// and scripts what the model answers to it, turn by turn; the mock keeps every request, so the
// test can check what Claude Code really sent back (a tool's result, a chosen answer).
type claudeMock struct {
	server *httptest.Server

	mu       sync.Mutex
	scripts  map[string][]mockTurn
	requests []claudeRequest
	toolName map[string]string // tool_use id -> tool name
}

// mockTurn is one answer of the model: some text, some tool calls, or both.
type mockTurn struct {
	Blocks []mockBlock
	// Delay holds the answer back, which keeps the agent working that long.
	Delay time.Duration
}

type mockBlock struct {
	Text  string
	Tool  string
	Input any
}

// say is a turn of plain text, which ends the agent's turn.
func say(text string) mockTurn { return mockTurn{Blocks: []mockBlock{{Text: text}}} }

// call is a turn that calls tools; an Input is anything that marshals to the tool's arguments.
func call(blocks ...mockBlock) mockTurn { return mockTurn{Blocks: blocks} }

func tool(name string, input any) mockBlock { return mockBlock{Tool: name, Input: input} }

func (t mockTurn) after(d time.Duration) mockTurn { t.Delay = d; return t }

type claudeRequest struct {
	N        int
	Model    string
	Tools    []string
	Marker   string // the script this request belongs to, "" when none
	Turn     int    // how many answers that script had given before this request
	Messages []claudeMessage
}

type claudeMessage struct {
	Role   string
	Blocks []claudeBlock
}

type claudeBlock struct {
	Type      string
	Text      string // a text block's words, or a tool result's
	Name      string // tool_use: the tool
	ToolUseID string
	Input     json.RawMessage
	IsError   bool
}

var mockMarker = regexp.MustCompile(`E2E:[A-Z0-9-]+`)

func newClaudeMock() *claudeMock {
	m := &claudeMock{scripts: map[string][]mockTurn{}, toolName: map[string]string{}}
	m.server = httptest.NewServer(http.HandlerFunc(m.serve))
	return m
}

func (m *claudeMock) URL() string { return m.server.URL }

// Script sets what the model answers once a user message carries marker: turns[0] to that
// message, turns[1] after the first tool results, and so on. Past the last turn the model says
// "E2E-DONE <marker>" and stops.
func (m *claudeMock) Script(marker string, turns ...mockTurn) {
	if mockMarker.FindString(marker) != marker {
		panic("a mock marker looks like E2E:NAME-1, got " + marker)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scripts[marker] = turns
}

// Requests returns the main-loop requests that belonged to marker, oldest first.
func (m *claudeMock) Requests(marker string) []claudeRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []claudeRequest
	for _, r := range m.requests {
		if r.Marker == marker {
			out = append(out, r)
		}
	}
	return out
}

// UserTexts returns each distinct user-typed text Claude Code has sent for marker's script so
// far (reminders the client adds are left out), in order.
func (m *claudeMock) UserTexts(marker string) []string {
	reqs := m.Requests(marker)
	if len(reqs) == 0 {
		return nil
	}
	var out []string
	for _, msg := range reqs[len(reqs)-1].Messages {
		if msg.Role != "user" {
			continue
		}
		for _, b := range msg.Blocks {
			if b.Type == "text" && !strings.HasPrefix(strings.TrimSpace(b.Text), "<system-reminder>") {
				out = append(out, b.Text)
			}
		}
	}
	return out
}

// ToolResult returns what Claude Code reported back for marker's call of the named tool: the
// newest one, and whether there is one yet.
func (m *claudeMock) ToolResult(marker, toolName string) (claudeBlock, bool) {
	reqs := m.Requests(marker)
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(reqs) - 1; i >= 0; i-- {
		msgs := reqs[i].Messages
		for j := len(msgs) - 1; j >= 0; j-- {
			for _, b := range msgs[j].Blocks {
				if b.Type == "tool_result" && m.toolName[b.ToolUseID] == toolName && strings.Contains(b.ToolUseID, markerSlug(marker)) {
					return b, true
				}
			}
		}
	}
	return claudeBlock{}, false
}

func markerSlug(marker string) string {
	return strings.NewReplacer(":", "_", "-", "_").Replace(marker)
}

func (m *claudeMock) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	switch {
	case strings.HasSuffix(r.URL.Path, "/v1/messages/count_tokens"):
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"input_tokens":64}`)
		return
	case !strings.HasSuffix(r.URL.Path, "/v1/messages"):
		http.NotFound(w, r)
		return
	}
	var raw struct {
		Model    string
		Tools    []struct{ Name string }
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req := claudeRequest{Model: raw.Model}
	for _, t := range raw.Tools {
		req.Tools = append(req.Tools, t.Name)
	}
	for _, msg := range raw.Messages {
		req.Messages = append(req.Messages, claudeMessage{Role: msg.Role, Blocks: parseClaudeBlocks(msg.Content)})
	}

	turn := say("好的。")
	// Claude Code also asks the model for a session title and the like: those requests carry no
	// tools, and must not set a script off.
	if len(req.Tools) > 0 {
		at := -1
		for i, msg := range req.Messages {
			if msg.Role != "user" {
				continue
			}
			for _, b := range msg.Blocks {
				if b.Type != "text" || strings.HasPrefix(strings.TrimSpace(b.Text), "<system-reminder>") {
					continue
				}
				if found := mockMarker.FindAllString(b.Text, -1); len(found) > 0 {
					req.Marker, at = found[len(found)-1], i
				}
			}
		}
		if at >= 0 {
			for _, msg := range req.Messages[at+1:] {
				if msg.Role == "assistant" {
					req.Turn++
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
	type sent struct {
		id, name string
		input    []byte
	}
	var tools []sent
	for i, b := range turn.Blocks {
		if b.Tool == "" {
			continue
		}
		id := fmt.Sprintf("toolu_%s_%d_%d", markerSlug(req.Marker), req.Turn, i)
		input, _ := json.Marshal(b.Input)
		m.toolName[id] = b.Tool
		tools = append(tools, sent{id, b.Tool, input})
	}
	m.requests = append(m.requests, req)
	m.mu.Unlock()

	if turn.Delay > 0 {
		select {
		case <-time.After(turn.Delay):
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(name string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	type obj = map[string]any
	event("message_start", obj{"type": "message_start", "message": obj{
		"id": fmt.Sprintf("msg_e2e_%d", req.N), "type": "message", "role": "assistant", "model": req.Model,
		"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": obj{"input_tokens": 64, "output_tokens": 1},
	}})
	index, stop, nextTool := 0, "end_turn", 0
	for _, b := range turn.Blocks {
		if b.Tool == "" {
			event("content_block_start", obj{"type": "content_block_start", "index": index, "content_block": obj{"type": "text", "text": ""}})
			event("content_block_delta", obj{"type": "content_block_delta", "index": index, "delta": obj{"type": "text_delta", "text": b.Text}})
		} else {
			t := tools[nextTool]
			nextTool++
			stop = "tool_use"
			event("content_block_start", obj{"type": "content_block_start", "index": index, "content_block": obj{"type": "tool_use", "id": t.id, "name": t.name, "input": obj{}}})
			event("content_block_delta", obj{"type": "content_block_delta", "index": index, "delta": obj{"type": "input_json_delta", "partial_json": string(t.input)}})
		}
		event("content_block_stop", obj{"type": "content_block_stop", "index": index})
		index++
	}
	event("message_delta", obj{"type": "message_delta", "delta": obj{"stop_reason": stop, "stop_sequence": nil}, "usage": obj{"output_tokens": 12}})
	event("message_stop", obj{"type": "message_stop"})
}

// parseClaudeBlocks reads a message's content, which is a string or a list of blocks; a tool
// result's own content is flattened to its text.
func parseClaudeBlocks(content json.RawMessage) []claudeBlock {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return []claudeBlock{{Type: "text", Text: text}}
	}
	var raw []struct {
		Type      string
		Text      string
		Name      string
		ID        string
		ToolUseID string `json:"tool_use_id"`
		Input     json.RawMessage
		Content   json.RawMessage
		IsError   bool `json:"is_error"`
	}
	if json.Unmarshal(content, &raw) != nil {
		return nil
	}
	var out []claudeBlock
	for _, b := range raw {
		block := claudeBlock{Type: b.Type, Text: b.Text, Name: b.Name, ToolUseID: b.ToolUseID, Input: b.Input, IsError: b.IsError}
		if b.Type == "tool_use" {
			block.ToolUseID = b.ID
		}
		if b.Type == "tool_result" {
			var parts []string
			for _, inner := range parseClaudeBlocks(b.Content) {
				if inner.Text != "" {
					parts = append(parts, inner.Text)
				}
			}
			block.Text = strings.Join(parts, "\n")
		}
		out = append(out, block)
	}
	return out
}

// all returns every request so far, for the evidence a failed test leaves behind.
func (m *claudeMock) all() []claudeRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]claudeRequest(nil), m.requests...)
}
