package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func testPhoto(t *testing.T, name string, c color.RGBA) core.PickedFile {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for x := range 32 {
		for y := range 32 {
			img.SetRGBA(x, y, c)
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return core.PickedFile{Name: name, MIME: "image/png", Data: data.Bytes()}
}

func TestComposerAddsSeveralPhotos(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(360, 784))
	h.Press("id:session-row-mac::t1")
	h.Type("id:session-composer", "对比这两张图")
	red := testPhoto(t, "第一张.png", color.RGBA{200, 40, 50, 255})
	blue := testPhoto(t, "第二张.png", color.RGBA{40, 90, 200, 255})
	pick := func(files ...core.PickedFile) {
		h.PickImages = func(req nsgotest.ImagePick) []core.PickedFile {
			if req.Limit < len(files) {
				t.Errorf("picker allows only %d images", req.Limit)
			}
			return files
		}
		h.Press("id:session-upload-btn")
		h.Press("id:attachment-photo")
		h.Settle()
	}
	pick(red)
	pick(blue)
	h.Screenshot("photos-added")
	if len(h.Query("text:第一张.png")) != 1 || len(h.Query("text:第二张.png")) != 1 {
		t.Fatal("adding another photo must keep both attachments")
	}
	h.Press("label:移除附件 1 第一张.png")
	h.Find("text:第二张.png")
	h.Press("label:移除附件")
	pick(red, blue)
	h.Find("text:第一张.png")
	h.Find("text:第二张.png")
	h.Press("id:session-send-btn")
	h.Find("text:第一张.png")
	h.Find("text:第二张.png")
	if got := h.Find("id:session-composer").Text; got != "对比这两张图" {
		t.Fatalf("lost draft after offline send: %q", got)
	}
}

func TestComposerShowsLastPhoto(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node { _, root := testSeededApp(cx); return root }, nsgotest.Size(320, 740))
	h.Press("id:session-row-mac::t1")
	photos := []core.PickedFile{
		testPhoto(t, "Screenshot_20261214_121113.png", color.RGBA{201, 40, 51, 255}),
		testPhoto(t, "Screenshot_20261214_121114.png", color.RGBA{40, 92, 201, 255}),
		testPhoto(t, "Screenshot_20261214_121115.png", color.RGBA{41, 139, 92, 255})}
	h.PickImages = func(nsgotest.ImagePick) []core.PickedFile { return photos }
	h.Press("id:session-upload-btn")
	h.Press("id:attachment-photo")
	h.Advance(time.Second)
	h.Screenshot("photos-long")
	strip := h.Find("id:chat-image-attachment")
	last := h.Find("label:移除附件 3 " + photos[2].Name).Bounds()
	if last.Origin.X+last.Size.Width > 320 || strip.Content.Width <= strip.Frame.Size.Width || strip.Offset.X < 1 {
		t.Fatalf("last attachment outside viewport: %+v, width %v, offset %v", last, strip.Content.Width, strip.Offset)
	}
	h.Press("label:移除附件 3 " + photos[2].Name)
	h.Find("text:" + photos[1].Name)
}

func TestComposerMultiPaste(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node { _, root := testSeededApp(cx); return root }, nsgotest.Size(320, 740))
	h.Press("id:session-row-mac::t1")
	h.Paste("id:session-composer", core.PasteEvent{Files: []core.PastedFile{{Name: "clipboard.png", MIME: "image/png", Data: []byte("first")}, {Name: "clipboard.png", MIME: "image/png", Data: []byte("second")}}})
	if n := len(h.Query("text:clipboard.png")); n != 2 {
		t.Fatalf("got %d photos, want 2", n)
	}
	h.Press("label:移除附件 2 clipboard.png")
	h.Find("label:移除附件")
}

func TestImageReceiptNeedsBothPhotos(t *testing.T) {
	c := NewChatSessionController(nil, TermKey{}, nil, nil, nil)
	defer c.Close()
	c.source = SourceJSONL
	c.recordAttachment(c.sendBoundary(), "比较", 2, "")
	c.parsedItems = []ChatTurnItem{{ID: "u1", Role: RoleUser, SourceLine: 1, Text: "[图片附件]\n比较"}}
	c.rebuildMergedLocked()
	if len(c.optimistic) != 1 {
		t.Fatal("one photo confirmed a pair")
	}
	c.parsedItems = append(c.parsedItems, ChatTurnItem{ID: "u2", Role: RoleUser, SourceLine: 2, Text: "[Image #1] [Image #2]比较\n[图片附件]\n[图片附件]"})
	c.rebuildMergedLocked()
	if len(c.optimistic) != 0 {
		t.Fatal("two-photo echo left a duplicate")
	}
}

func TestSubmitChatImagesMissingSecond(t *testing.T) {
	prev := nativeImageWait
	nativeImageWait = 250 * time.Millisecond
	t.Cleanup(func() { nativeImageWait = prev })
	c, typed := fakeImageCore(t, "[Image #1]")
	if _, err := submitChatImages(t.Context(), c, "t1", []string{"/tmp/1.png", "/tmp/2.png"}, "对比", "claude", chatNormal); err == nil {
		t.Fatal("missing second image must prevent submission")
	}
	got := waitTyped(t, typed, 2)
	if len(got) != 2 || strings.ContainsAny(strings.Join(got, ""), "\r\n") {
		t.Fatalf("unexpected submit %q", got)
	}
}

func TestComposerRetrySecondUpload(t *testing.T) {
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(360, 740))
	h.Press("id:session-row-mac::t1")
	key := TermKey{InstanceID: "mac", Addr: "t1"}
	cli, srv := net.Pipe()
	var mu sync.Mutex
	var uploads, sent []string
	var current struct {
		Name  string
		Bytes int
	}
	hc.FakeFramedServer(t, srv, func(method string, params json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "terminal.put_begin":
			if err := json.Unmarshal(params, &current); err != nil {
				return nil, err
			}
			uploads = append(uploads, current.Name)
			if len(uploads) == 2 {
				return nil, errors.New("upload interrupted")
			}
		case "terminal.put_finish":
			return hc.PutResult{Path: "/tmp/" + current.Name, Bytes: current.Bytes}, nil
		case "terminal.send":
			var msg struct{ Text string }
			if err := json.Unmarshal(params, &msg); err != nil {
				return nil, err
			}
			sent = append(sent, msg.Text)
		}
		return struct{}{}, nil
	}, nil)
	client := hc.NewClient(cli)
	defer client.Close()
	if _, err := client.HelloFramed(t.Context()); err != nil {
		t.Fatal(err)
	}
	app.pool.mu.Lock()
	app.pool.workers["mac"] = &coreWorker{client: client, cancel: func() {}}
	app.pool.mu.Unlock()
	app.attachChatImage(key, "one.png", "image/png", []byte("1"))
	app.attachChatImage(key, "two.png", "image/png", []byte("22"))
	h.Type("id:session-composer", "对比")
	send := func() {
		app.sendChatImage(key, app.Compose(key.String()), "pi", chatNormal, func(string, int) {})
		waitUntil(t, 2*time.Second, "attachment RPC", func() bool { h.Settle(); return !app.chatSendInFlight(key) })
	}
	send()
	draft := app.chatImages.Get()[key]
	if draft.sending || len(draft.files) != 2 || draft.files[0].remotePath != "/tmp/one.png" || draft.files[1].remotePath != "" || app.Compose(key.String()) != "对比" {
		t.Fatalf("incomplete draft after interruption: %+v", draft)
	}
	mu.Lock()
	submitted := len(sent)
	mu.Unlock()
	if submitted != 0 {
		t.Fatal("partial message was submitted")
	}
	send()
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(uploads, []string{"one.png", "two.png", "two.png"}) || len(sent) != 1 || sent[0] != "对比\n\n请读取附图文件 \"/tmp/one.png\"。\n\n请读取附图文件 \"/tmp/two.png\"。" || len(app.chatImages.Get()[key].files) != 0 {
		t.Fatalf("uploads=%v, sent=%q", uploads, sent)
	}
}
