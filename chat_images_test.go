package main

import (
	"bytes"
	"container/list"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

// onePixelPNG is a 1×1 picture, as a transcript would carry it.
const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

func TestChatImagesFromTranscripts(t *testing.T) {
	t.Run("Claude message with a pasted picture", func(t *testing.T) {
		items := ParseTranscriptLines(FormatClaude, []string{
			`{"type":"user","uuid":"u1","message":{"role":"user","content":[{"type":"text","text":"what is in this picture?"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + onePixelPNG + `"}}]}}`,
		})
		u := firstUser(t, items)
		if len(u.Images) != 1 || u.Images[0].MIME != "image/png" || !bytes.HasPrefix(u.Images[0].Data, []byte("\x89PNG")) {
			t.Fatalf("images = %+v", u.Images)
		}
		if got := userBubbleText(u); got != "what is in this picture?" {
			t.Fatalf("bubble text = %q", got)
		}
	})

	t.Run("app upload line names the file", func(t *testing.T) {
		items := ParseTranscriptLines(FormatClaude, []string{
			`{"type":"user","uuid":"u2","message":{"role":"user","content":"compare these\n\n请读取附图文件 \"/tmp/demo/one.png\"。\n\n请读取附图文件 \"/tmp/demo/two.jpg\"。"}}`,
		})
		u := firstUser(t, items)
		if len(u.Images) != 2 || u.Images[0].Path != "/tmp/demo/one.png" || u.Images[1].Path != "/tmp/demo/two.jpg" {
			t.Fatalf("images = %+v", u.Images)
		}
		if got := userBubbleText(u); got != "compare these" {
			t.Fatalf("bubble text = %q", got)
		}
		if !userBubbleVisible(u) {
			t.Fatal("a message with words keeps its bubble")
		}
	})

	t.Run("a message that was only a picture has no bubble", func(t *testing.T) {
		u := ChatTurnItem{Role: RoleUser, Text: "Please read the attached image file \"/tmp/demo/a.png\".", Images: []ChatImage{{Path: "/tmp/demo/a.png"}}}
		if userBubbleText(u) != "" || userBubbleVisible(u) {
			t.Fatalf("text %q visible %v", userBubbleText(u), userBubbleVisible(u))
		}
	})

	t.Run("Codex input_image", func(t *testing.T) {
		items := ParseTranscriptLines(FormatCodex, []string{
			`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"look at this"},{"type":"input_image","image_url":"data:image/png;base64,` + onePixelPNG + `"}]}}`,
		})
		u := firstUser(t, items)
		if len(u.Images) != 1 || u.Images[0].MIME != "image/png" || len(u.Images[0].Data) == 0 {
			t.Fatalf("images = %+v", u.Images)
		}
	})

	t.Run("a tool's result carries a screenshot", func(t *testing.T) {
		items := ParseTranscriptLines(FormatClaude, []string{
			`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/tmp/demo/shot.png"}}]}}`,
			`{"type":"user","uuid":"u3","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + onePixelPNG + `"}}]}]}}`,
		})
		var tc *ChatToolCall
		for i := range items {
			for j := range items[i].Tools {
				if items[i].Tools[j].Name == "Read" {
					tc = &items[i].Tools[j]
				}
			}
		}
		if tc == nil {
			t.Fatalf("no Read step in %+v", items)
		}
		imgs := toolImages(*tc)
		if len(imgs) != 1 || len(imgs[0].Data) == 0 || imgs[0].Path != "/tmp/demo/shot.png" {
			t.Fatalf("tool images = %+v", imgs)
		}
	})

	t.Run("a read of a picture file with no bytes points at the file", func(t *testing.T) {
		tc := ChatToolCall{Name: "Read", Target: "chart.webp", RawInput: `{"file_path":"/tmp/demo/chart.webp"}`, HasResult: true}
		if imgs := toolImages(tc); len(imgs) != 1 || imgs[0].Path != "/tmp/demo/chart.webp" {
			t.Fatalf("tool images = %+v", imgs)
		}
		if imgs := toolImages(ChatToolCall{Name: "Read", Target: "/tmp/demo/notes.txt", HasResult: true}); imgs != nil {
			t.Fatalf("a text file is no picture: %+v", imgs)
		}
		if imgs := toolImages(ChatToolCall{Name: "Read", Target: "/tmp/demo/chart.webp", HasResult: true, IsError: true}); imgs != nil {
			t.Fatalf("a failed read shows nothing: %+v", imgs)
		}
	})
}

func TestMergeImages(t *testing.T) {
	inline := []ChatImage{{MIME: "image/png", Data: []byte{1}}}
	got := mergeImages(inline, []string{"/tmp/a.png", "/tmp/a.png", "/tmp/notes.md", "/tmp/b.jpg"})
	if len(got) != 2 || got[0].Path != "/tmp/a.png" || len(got[0].Data) != 1 || got[1].Path != "/tmp/b.jpg" || got[1].Data != nil {
		t.Fatalf("merge = %+v", got)
	}
	if mergeImages(nil, nil) != nil {
		t.Fatal("nothing merges to nil")
	}
}

func TestHostImageCache(t *testing.T) {
	h := &hostImageCache{entries: map[string]*list.Element{}, lru: list.New()}
	var reads atomic.Int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := h.get("pic", func() ([]byte, error) {
				reads.Add(1)
				<-gate
				return []byte("png"), nil
			})
			if err != nil || string(data) != "png" {
				t.Errorf("got %q, %v", data, err)
			}
		}()
	}
	for h.lenEntries() == 0 {
		runtime.Gosched()
	}
	close(gate)
	wg.Wait()
	if n := reads.Load(); n != 1 {
		t.Fatalf("read %d times, want once", n)
	}

	// A failed read is not kept: the next view tries again.
	fails := 0
	load := func() ([]byte, error) { fails++; return nil, errors.New("offline") }
	if _, err := h.get("gone", load); err == nil {
		t.Fatal("want the error")
	}
	if _, err := h.get("gone", load); err == nil || fails != 2 {
		t.Fatalf("fails = %d, want 2", fails)
	}

	// Past the size cap the least recently used pictures go.
	big := make([]byte, hostImageCacheBytes/2+1)
	for _, k := range []string{"a", "b", "c"} {
		if _, err := h.get(k, func() ([]byte, error) { return big, nil }); err != nil {
			t.Fatal(err)
		}
	}
	if h.has("a") || !h.has("c") || h.bytes > hostImageCacheBytes {
		t.Fatalf("a kept %v, c kept %v, bytes %d", h.has("a"), h.has("c"), h.bytes)
	}
}

func (h *hostImageCache) lenEntries() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.entries)
}

func (h *hostImageCache) has(k string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.entries[k]
	return ok
}

func firstUser(t *testing.T, items []ChatTurnItem) ChatTurnItem {
	t.Helper()
	for _, it := range items {
		if it.Role == RoleUser {
			return it
		}
	}
	t.Fatalf("no user message in %+v", items)
	return ChatTurnItem{}
}
