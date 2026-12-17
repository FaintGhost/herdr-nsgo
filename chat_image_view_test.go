package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"sync/atomic"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// demoPNG is a small made-up picture: a blue-to-orange gradient.
func demoPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(40 + 200*x/w), uint8(90 + 60*y/h), uint8(220 - 180*x/w), 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// openImageChat opens a chat whose transcript holds a sent photo (named by its uploaded path) and a
// step that brought a screenshot back inline. The machine answers reads of the photo's file.
func openImageChat(t *testing.T) (*chatPane, *atomic.Int32) {
	t.Helper()
	photo := demoPNG(320, 240)
	var cats atomic.Int32
	p := &chatPane{}
	p.h = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, _ := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{
			terms: map[TermKey]AggregatedTerminal{},
			files: map[string][]string{},
			execHandler: func(_ string, ep hc.ExecParams) (hc.ExecResult, error) {
				code := int32(0)
				if len(ep.Argv) == 3 && ep.Argv[0] == "cat" && ep.Argv[2] == "/tmp/demo/uploads/photo.png" {
					cats.Add(1)
					return hc.ExecResult{Code: &code, Stdout: base64.StdEncoding.EncodeToString(photo)}, nil
				}
				code = 1
				return hc.ExecResult{Code: &code}, nil
			},
		})
		a.pool = NewCorePool(nil, nil)
		node, ctrl := rootWithController(cx, a)
		p.ui, p.app = ctrl, a
		return node
	}, nsgotest.Size(390, 844))
	p.h.Post(func() { p.ui.openSession(p.app.cx, TermKey{InstanceID: "mac", Addr: "t1"}) })
	p.h.Settle()
	const session = "/Users/dev/.claude/projects/-Users-dev-demo/s1.jsonl"
	shot := base64.StdEncoding.EncodeToString(demoPNG(200, 120))
	be := p.app.TranscriptBackend().(*fakeTranscriptBackend)
	be.mu.Lock()
	be.files["::"+session] = []string{
		`{"type":"user","uuid":"u0","message":{"role":"user","content":"does the header look right?\n\n请读取附图文件 \"/tmp/demo/uploads/photo.png\"。"}}`,
		`{"type":"assistant","uuid":"a1","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"toolu_shot","name":"Read","input":{"file_path":"/tmp/demo/shot.png"}}]}}`,
		`{"type":"user","uuid":"u1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_shot","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + shot + `"}}]}]}}`,
		`{"type":"assistant","uuid":"a2","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"The header is aligned; the logo sits 4px low."}]}}`,
	}
	be.mu.Unlock()
	chat := p.ui.activeChat.Get()
	chat.mu.Lock()
	chat.resolvedPath, chat.format, chat.lastLine = session, FormatClaude, 0
	chat.mu.Unlock()
	p.h.Post(chat.RefreshAsync)
	if !p.until(func() bool { return p.h.Exists("text:does the header look right?") }) {
		t.Fatal("the message never showed")
	}
	return p, &cats
}

func TestChatImagePreviewAndViewer(t *testing.T) {
	p, cats := openImageChat(t)
	if p.h.Exists("text:请读取附图文件") {
		t.Fatal("the upload line should not show in the bubble")
	}
	if !p.until(func() bool { return p.h.Exists("id:chat-user-images-u0-0") && cats.Load() > 0 }) {
		t.Fatal("no thumbnail for the sent photo")
	}
	p.h.Press("id:chat-user-images-u0-0")
	if !p.until(func() bool { return p.h.Exists("id:chat-image-viewer") }) {
		t.Fatal("tapping the thumbnail did not open it")
	}
	p.h.Press("id:chat-image-viewer-close")
	if !p.until(func() bool { return !p.h.Exists("id:chat-image-viewer") }) {
		t.Fatal("the viewer did not close")
	}
	if n := cats.Load(); n != 1 {
		t.Fatalf("read the photo %d times, want once", n)
	}
}
