package main

import (
	"strings"
	"testing"
)

// Real transcript lines (image data shortened) from sending an image natively: the user's bubble shows
// the image once as [图片附件] and the words, without the harness's own "[Image #1]" or <image> markup.
func TestNativeImageEchoReadsClean(t *testing.T) {
	const want = "[图片附件]\n这张图片是什么颜色？只用一个中文词回答，不要调用任何工具。"
	for name, items := range map[string][]ChatTurnItem{
		"claude": ParseClaudeJSONL([]string{"{\"type\": \"user\", \"uuid\": \"u1\", \"message\": {\"role\": \"user\", \"content\": [{\"type\": \"text\", \"text\": \"[Image #1]这张图片是什么颜色？只用一个中文词回答，不要调用任何工具。\"}, {\"type\": \"image\", \"source\": {\"type\": \"base64\", \"media_type\": \"image/png\", \"data\": \"AAAA\"}}]}}"}),
		"codex":  ParseCodexJSONL([]string{"{\"timestamp\": \"2026-11-30T09:59:50.784Z\", \"ordinal\": 7, \"type\": \"response_item\", \"payload\": {\"type\": \"message\", \"id\": \"msg_01a22be5-80ff-71e0-8c1f-e42e1a51ee93\", \"role\": \"user\", \"content\": [{\"type\": \"input_text\", \"text\": \"<image name=[Image #1] path=\\\"/Users/zhangyaowei/.local/state/herdr-core/default/files/t52/red-probe.png\\\">\"}, {\"type\": \"input_image\", \"image_url\": \"data:image/png;base64,AAAA\", \"detail\": \"high\"}, {\"type\": \"input_text\", \"text\": \"</image>\"}, {\"type\": \"input_text\", \"text\": \"[Image #1] 这张图片是什么颜色？只用一个中文词回答，不要调用任何工具。\"}], \"internal_chat_message_metadata_passthrough\": {\"turn_id\": \"01a22be5-7314-7f23-a689-8cdcaea29e62\", \"create_time\": 1796032790.783419, \"content_item_kinds\": [\"user.text\", \"user.image\", \"user.text\", \"user.text\"], \"content_item_metadata\": [{\"provenance\": {\"type\": \"user\"}}, {\"provenance\": {\"type\": \"user\"}}, {\"provenance\": {\"type\": \"user\"}}, {\"provenance\": {\"type\": \"user\"}}]}}, \"metadata\": {\"history_sequence\": 3, \"sampled_through_sequence\": 0, \"retained_source\": {\"id\": {\"message_id\": \"msg_01a22be5-80ff-71e0-8c1f-e42e1a51ee93\", \"turn_id\": \"01a22be5-7314-7f23-a689-8cdcaea29e62\", \"role\": \"user\"}, \"revision\": \"retained_01a22be5-8100-7831-ba0a-785af5675745\", \"complete\": false}, \"client_authored\": false, \"user_input_order\": 0, \"mcp_attribution\": {\"status\": \"none\"}, \"model_search_state\": \"unused\"}}"}),
	} {
		var user string
		for _, it := range items {
			if it.Role == RoleUser {
				user = strings.TrimSpace(it.Text)
			}
		}
		if user != want {
			t.Errorf("%s user bubble = %q, want %q", name, user, want)
		}
	}
}

// After an image message Claude Code records a separate meta line naming the file; it is not something the
// user said and shows no bubble.
func TestClaudeImageSourceNoteShowsNoBubble(t *testing.T) {
	items := ParseClaudeJSONL([]string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":[{"type":"text","text":"[Image #1]看看这个"},{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"AAAA"}}]}}`,
		`{"type":"user","uuid":"u2","isMeta":true,"message":{"role":"user","content":[{"type":"text","text":"[Image: source: /Users/me/.local/state/herdr-core/default/files/t1d/6160-2.jpg]"}]}}`,
	})
	var users []string
	for _, it := range items {
		if it.Role == RoleUser {
			users = append(users, it.Text)
		}
	}
	if len(users) != 1 || users[0] != "[图片附件]\n看看这个" {
		t.Fatalf("user bubbles = %q, want only the message itself", users)
	}
}
