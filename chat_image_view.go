package main

import (
	"container/list"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// hostImageCacheBytes bounds the pictures kept from the agent's machine, newest use last.
const hostImageCacheBytes = 40 << 20

// hostImageCache keeps the pictures read from an agent's machine, so a chat that scrolls back over
// one or opens it full screen does not fetch it again. Loads of the same picture share one read.
type hostImageCache struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	lru     *list.List // of *hostImageEntry, least recently used first
	bytes   int
}

type hostImageEntry struct {
	key  string
	data []byte
	err  error
	done chan struct{}
}

var hostImages = &hostImageCache{entries: map[string]*list.Element{}, lru: list.New()}

// get returns the picture under key, calling load once for every caller that asks while it runs.
// A failed read is forgotten, so the next view of the picture tries again.
func (h *hostImageCache) get(key string, load func() ([]byte, error)) ([]byte, error) {
	h.mu.Lock()
	if el, ok := h.entries[key]; ok {
		h.lru.MoveToBack(el)
		e := el.Value.(*hostImageEntry)
		h.mu.Unlock()
		<-e.done
		return e.data, e.err
	}
	e := &hostImageEntry{key: key, done: make(chan struct{})}
	h.entries[key] = h.lru.PushBack(e)
	h.mu.Unlock()

	e.data, e.err = load()
	close(e.done)

	h.mu.Lock()
	defer h.mu.Unlock()
	el, ok := h.entries[key]
	if !ok || el.Value.(*hostImageEntry) != e {
		return e.data, e.err
	}
	if e.err != nil {
		h.lru.Remove(el)
		delete(h.entries, key)
		return e.data, e.err
	}
	h.bytes += len(e.data)
	for h.bytes > hostImageCacheBytes && h.lru.Len() > 1 {
		front := h.lru.Front()
		old := front.Value.(*hostImageEntry)
		select {
		case <-old.done:
		default:
			// Still loading: its bytes are not counted yet.
			h.lru.MoveToBack(front)
			continue
		}
		h.lru.Remove(front)
		delete(h.entries, old.key)
		h.bytes -= len(old.data)
	}
	return e.data, e.err
}

// errImageTooBig is a picture larger than one read of the machine brings back.
var errImageTooBig = errors.New("image too large")

// LoadImage reads a picture file from the machine the conversation runs on.
func (c *ChatSessionController) LoadImage(ctx context.Context, path string) ([]byte, error) {
	if c == nil || c.backend == nil {
		return nil, errors.New("no machine")
	}
	if !strings.HasPrefix(path, "/") || !isImagePath(path) {
		return nil, fmt.Errorf("not an image path: %q", path)
	}
	c.mu.Lock()
	inst, on := c.key.InstanceID, c.onMachine
	c.mu.Unlock()
	return hostImages.get(inst+"\x00"+on+"\x00"+path, func() ([]byte, error) {
		res, err := c.backend.MachineExec(ctx, inst, hcExecCat(path, on))
		if err != nil {
			return nil, err
		}
		if res.Truncated {
			return nil, errImageTooBig
		}
		if res.Code == nil || *res.Code != 0 {
			msg, _ := base64.StdEncoding.DecodeString(res.Stderr)
			return nil, fmt.Errorf("reading %s: %s", path, strings.TrimSpace(string(msg)))
		}
		data, err := base64.StdEncoding.DecodeString(res.Stdout)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("reading %s: empty", path)
		}
		return data, nil
	})
}

// viewedImage is the picture open full screen.
type viewedImage struct {
	ID   string
	Data []byte
}

// imageViewer is the chat's full-screen picture, nil while none is open.
func (c *ChatSessionController) imageViewer() *core.Signal[*viewedImage] {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.viewed == nil && c.cx != nil {
		c.viewed = core.NewSignalFunc(c.cx, (*viewedImage)(nil), func(x, y *viewedImage) bool { return x == y })
	}
	return c.viewed
}

// OpenImage shows a picture full screen.
func (c *ChatSessionController) OpenImage(id string, data []byte) {
	if s := c.imageViewer(); s != nil && len(data) > 0 {
		s.Set(&viewedImage{ID: id, Data: data})
	}
}

// chatImageState is one thumbnail's picture as it loads.
type chatImageState struct {
	data   []byte
	failed bool
}

// renderChatImageStrip shows a message's or a tool's pictures as thumbnails; tapping one opens it
// full screen. Pictures named only by a path are read from the machine when shown.
func renderChatImageStrip(cx *core.Scope, a *App, chatCtrl *ChatSessionController, testID string, images func() []ChatImage, align core.Align) core.Node {
	return core.Show{
		When: func() bool { return len(images()) > 0 },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: testID,
				Style:  core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: core.Points(6), JustifyContent: justifyFor(align)},
				Children: []core.Node{
					core.Each(func() []indexedImage {
						imgs := images()
						out := make([]indexedImage, len(imgs))
						for i, im := range imgs {
							out[i] = indexedImage{Key: fmt.Sprintf("%d|%s|%d", i, im.Path, len(im.Data)), Index: i, Image: im}
						}
						return out
					}, func(it indexedImage) string { return it.Key }, func(cx *core.Scope, itFn func() indexedImage, _ func() int) core.Node {
						it := itFn()
						return renderChatImageThumb(cx, a, chatCtrl, fmt.Sprintf("%s-%d", testID, it.Index), it.Image, len(images()))
					}),
				},
			}
		},
	}
}

type indexedImage struct {
	Key   string
	Index int
	Image ChatImage
}

func justifyFor(a core.Align) core.Justify {
	if a == core.AlignEnd {
		return core.JustifyEnd
	}
	return core.JustifyStart
}

func renderChatImageThumb(cx *core.Scope, a *App, chatCtrl *ChatSessionController, testID string, img ChatImage, count int) core.Node {
	loadable := len(img.Data) == 0 && img.Path != "" && chatCtrl != nil
	state := core.NewSignalFunc(cx, chatImageState{data: img.Data, failed: len(img.Data) == 0 && !loadable}, func(x, y chatImageState) bool {
		return x.failed == y.failed && len(x.data) == len(y.data) && (len(x.data) == 0 || &x.data[0] == &y.data[0])
	})
	if loadable {
		ctx, cancel := context.WithTimeout(cx.Context(), 45*time.Second)
		cx.Cleanup(cancel)
		go func() {
			data, err := chatCtrl.LoadImage(ctx, img.Path)
			cx.Post(func() {
				if err != nil {
					state.Set(chatImageState{failed: true})
					return
				}
				state.Set(chatImageState{data: data})
			})
		}()
	}
	// One picture shows large; several share the row as squares.
	w, h := core.Pt(96), core.Pt(96)
	if count == 1 {
		w, h = core.Pt(220), core.Pt(160)
	}
	scale := newPressScale(cx)
	return core.View{
		TestID:      testID,
		Role:        core.RoleButton,
		Label:       tr().SessionImageOpen(),
		OnPressDown: func(core.PressEvent) { pressSpringTo(cx, scale, 0.96) },
		OnPressUp:   func(core.PressEvent) { pressSpringTo(cx, scale, 1.0) },
		OnPress: func(core.PressEvent) {
			pressSpringTo(cx, scale, 1.0)
			if s := state.Get(); len(s.data) > 0 {
				playSelectionHaptic(cx)
				chatCtrl.OpenImage(testID, s.data)
			}
		},
		StyleFunc: func() core.Style {
			pal := a.paletteOf(cx)
			return core.Style{
				Width:          w,
				Height:         h,
				CornerRadius:   12,
				Overflow:       core.Hidden,
				Background:     pal.Surface,
				BorderWidth:    1,
				BorderColor:    pal.Border,
				AlignItems:     core.AlignCenter,
				JustifyContent: core.JustifyCenter,
				Animated:       pressAnimStyle(scale),
			}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				s := state.Get()
				switch {
				case len(s.data) > 0:
					return core.Image{
						Source:     core.ImageSource{Data: s.data},
						ResizeMode: core.Cover,
						MaxPixels:  480,
						Style:      core.Style{Width: core.Pct(100), Height: core.Pct(100)},
					}
				case s.failed:
					return core.View{
						Accessible: true,
						Label:      tr().SessionImageFailed(),
						Style:      core.Style{AlignItems: core.AlignCenter, Gap: core.Points(4), Padding: core.All(core.Points(8))},
						Children: []core.Node{
							ui.Icon(lucide.Image, 18, func() core.Color { return a.paletteOf(cx).TextMuted }),
							core.Text{
								Content:  tr().SessionImageFailed(),
								MaxLines: 2,
								StyleFunc: func() core.Style {
									return core.Style{Color: a.paletteOf(cx).TextMuted, FontSize: core.Points(11), TextAlign: core.TextAlignCenter}
								},
							},
						},
					}
				default:
					return ui.Spinner{Size: 16, Variant: ui.SpinnerSpokes, Tint: func() core.Color { return a.paletteOf(cx).TextMuted }}
				}
			}),
		},
	}
}

// renderChatImageViewer is the full-screen picture: pinch or double-tap to zoom, tap the cross or
// go back to close.
func renderChatImageViewer(cx *core.Scope, a *App, chatCtrl *ChatSessionController) core.Node {
	viewer := chatCtrl.imageViewer()
	if viewer == nil {
		return nil
	}
	return core.Presence{
		When: func() bool { return viewer.Get() != nil },
		Then: func(cx *core.Scope) core.Node {
			v := viewer.Get()
			if v == nil {
				return nil
			}
			closeIt := func() { viewer.Set(nil) }
			win := cx.Env().Window()
			return core.Modal{
				Animation:      core.ModalFade,
				Presentation:   core.ModalFullScreen,
				StatusBar:      core.StatusBarSetting{Foreground: core.StatusBarLight},
				OnRequestClose: func(string) { closeIt() },
				Style:          core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: core.RGBA(0x000000, 1)},
				Children: []core.Node{
					core.Scroll{
						TestID:        "chat-image-viewer",
						MinZoomScale:  1,
						MaxZoomScale:  5,
						CenterContent: true,
						Style:         core.Style{Width: core.Pct(100), Height: core.Pct(100)},
						Children: []core.Node{
							core.Image{
								Source:     core.ImageSource{Data: v.Data},
								ResizeMode: core.Contain,
								OnPress:    func(core.PressEvent) { closeIt() },
								Style:      core.Style{Width: core.Pt(win.Width), Height: core.Pt(win.Height)},
							},
						},
					},
					core.View{
						StyleFunc: func() core.Style {
							return core.Style{Position: core.Absolute, Top: core.Pt(cx.Env().SafeArea().Top + 8), Right: core.Pt(12)}
						},
						Children: []core.Node{
							core.View{
								TestID: "chat-image-viewer-close",
								Role:   core.RoleButton,
								Label:  tr().SessionImageClose(),
								OnPress: func(core.PressEvent) {
									playSelectionHaptic(cx)
									closeIt()
								},
								Style: core.Style{
									Width:          core.Pt(40),
									Height:         core.Pt(40),
									CornerRadius:   20,
									Background:     core.RGBA(0xffffff, 0.16),
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifyCenter,
								},
								Children: []core.Node{
									ui.Icon(lucide.X, 20, func() core.Color { return core.RGBA(0xffffff, 1) }),
								},
							},
						},
					},
				},
			}
		},
	}
}

func hcExecCat(path, on string) hc.ExecParams {
	return hc.ExecParams{Argv: []string{"cat", "--", path}, On: on, Timeout: 40}
}
