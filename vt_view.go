package main

import (
	"bytes"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
)

const maxRawCacheBytes = 128 * 1024

// SessionTerminal unifies NSGo's native Ghostty terminal (on iOS/macOS/Linux/Windows)
// with the pure-Go VTScreen + Canvas renderer (on Android and headless tests).
// It enforces the observe-by-default PTY resize policy: entering a session never
// alters the remote desktop PTY size until the user explicitly fits width or sends input.
type SessionTerminal struct {
	// pickText opens text a long press on the terminal picked for selecting (text_pick.go);
	// the session screen sets it on the UI thread.
	pickText   func(text string)
	key        TermKey
	frameCache *FrameCache

	observe atomic.Bool

	mu                sync.Mutex
	stream            *hc.AttachStream
	screen            *VTScreen
	ghostty           *terminal.Terminal
	ghosttyIO         *sessionGhosttyBridge
	reattachFn        func(observe bool, cols, rows int)
	loadMoreFn        func()
	pendingInput      [][]byte
	closed            bool
	rawRing           bytes.Buffer
	dirtyCache        bool
	plaintextFallback bool
	revScheduled      atomic.Bool

	// UI signals (updated via cx.Post when cx != nil, or directly in tests).
	cx              *core.Scope
	rev             *core.Signal[uint64]
	observeSig      *core.Signal[bool]
	rightClickArmed *core.Signal[bool]
	scrolledUp      *core.Signal[bool]
	searchQuery     *core.Signal[string]
	searchIdx       *core.Signal[int]
	diag            *core.Signal[string]
	historyHint     *core.Signal[string]
	scrollRef       core.Ref
	nativeRef       terminal.Ref
	viewportW       float32
	viewportH       float32
}

// NewSessionTerminal creates a SessionTerminal for key, pre-seeding it from cache if available.
// If enableGhostty is true and the runtime OS supports libghostty-vt (not android),
// it also attaches a native base/terminal.Terminal.
func NewSessionTerminal(cx *core.Scope, key TermKey, initialCols, initialRows int, observeDefault bool, cache *FrameCache, enableGhostty bool) *SessionTerminal {
	if initialCols <= 0 {
		initialCols = 80
	}
	if initialRows <= 0 {
		initialRows = 24
	}
	st := &SessionTerminal{
		key:        key,
		frameCache: cache,
		screen:     NewVTScreen(initialCols, initialRows),
		cx:         cx,
	}
	st.observe.Store(observeDefault)
	if cx != nil {
		st.rev = core.NewSignal[uint64](cx, 0)
		st.observeSig = core.NewSignal[bool](cx, observeDefault)
		st.rightClickArmed = core.NewSignal[bool](cx, false)
		st.scrolledUp = core.NewSignal[bool](cx, false)
		st.searchQuery = core.NewSignal[string](cx, "")
		st.searchIdx = core.NewSignal[int](cx, 0)
		st.diag = core.NewSignal[string](cx, tr().SessionVtConnectingStream())
		st.historyHint = core.NewSignal[string](cx, tr().SessionVtLoadOlder())
	}

	// Pre-seed immediately from LRU FrameCache for 0ms visual feedback before live attach arrives.
	if cache != nil {
		if cached, ok := cache.Get(key); ok && len(cached) > 0 {
			st.screen.Write(cached)
			st.appendRawLocked(cached)
		}
	}

	// On iOS/macOS/Linux/Windows (never Android where libghostty-vt is unavailable),
	// attempt to create a native Ghostty terminal backed by our observe-aware bridge.
	if enableGhostty && runtime.GOOS != "android" {
		bridge := newSessionGhosttyBridge(st)
		gt, err := terminal.New(terminal.Options{
			Conn:         bridge,
			ResizeByConn: true,
		})
		if err == nil {
			gt.Resize(initialCols, initialRows)
			if st.rawRing.Len() > 0 {
				gt.Feed(st.rawRing.Bytes())
			}
			st.ghostty = gt
			st.ghosttyIO = bridge
		} else {
			bridge.Close()
		}
	}

	st.bumpRevImmediate()
	return st
}

// ToggleRightClickArmed arms/disarms one-shot SGR mouse right-click on the VT canvas (Moshi's armRightClick).
func (st *SessionTerminal) ToggleRightClickArmed() bool {
	if st == nil || st.rightClickArmed == nil {
		return false
	}
	next := !st.rightClickArmed.Get()
	st.rightClickArmed.Set(next)
	return next
}

// RightClickArmed reports whether the next tap on the VT canvas sends an SGR right-click.
func (st *SessionTerminal) RightClickArmed() bool {
	if st == nil || st.rightClickArmed == nil {
		return false
	}
	return st.rightClickArmed.Get()
}

// SetDiag updates the subtle loading/diagnostic status shown while the VT screen has no bytes yet.
func (st *SessionTerminal) SetDiag(msg string) {
	if st.diag == nil {
		return
	}
	st.post(func() { st.diag.Set(msg) })
}

// SetLoadMore registers a callback to pull deeper scrollback history when user taps top loader.
func (st *SessionTerminal) SetLoadMore(fn func()) {
	st.mu.Lock()
	st.loadMoreFn = fn
	st.mu.Unlock()
}

// SetHistoryHint updates the top history loader button text ("" hides it).
func (st *SessionTerminal) SetHistoryHint(msg string) {
	if st.historyHint == nil {
		return
	}
	st.post(func() { st.historyHint.Set(msg) })
}

// LoadMoreHistory triggers the registered deeper-history fetch callback.
func (st *SessionTerminal) LoadMoreHistory() {
	st.mu.Lock()
	fn := st.loadMoreFn
	st.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// SetReattach registers a callback invoked when observe/active mode transitions require
// re-attaching with the updated observe flag.
func (st *SessionTerminal) SetReattach(fn func(observe bool, cols, rows int)) {
	st.mu.Lock()
	st.reattachFn = fn
	st.mu.Unlock()
}

// HasReceivedBytes reports whether any VT bytes have been fed into this session.
func (st *SessionTerminal) HasReceivedBytes() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.rawRing.Len() > 0
}

// Attached reports whether a live framed AttachStream is currently bound.
func (st *SessionTerminal) Attached() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.stream != nil
}

// Key returns the terminal key currently bound to this SessionTerminal (safe on any goroutine).
func (st *SessionTerminal) Key() TermKey {
	if st == nil {
		return TermKey{}
	}
	st.mu.Lock()
	k := st.key
	st.mu.Unlock()
	return k
}

// RebindKey updates the bound TermKey in place when a session transparently migrates
// between direct and relayed routes, preserving the live rendered VT screen buffer.
func (st *SessionTerminal) RebindKey(next TermKey) {
	if st == nil || next == (TermKey{}) {
		return
	}
	st.mu.Lock()
	st.key = next
	st.mu.Unlock()
}

// ForceReattach closes any existing stream (e.g. a relayed or stale socket) without clearing
// the rendered VT screen and opens a fresh live ANSI attach on the currently bound route.
func (st *SessionTerminal) ForceReattach(fontSize float32) bool {
	if st == nil {
		return false
	}
	st.mu.Lock()
	if st.closed || st.reattachFn == nil {
		st.mu.Unlock()
		return false
	}
	prev := st.stream
	st.stream = nil
	obs := st.observe.Load()
	vpW, vpH := st.viewportW, st.viewportH
	reattach := st.reattachFn
	st.mu.Unlock()

	if prev != nil {
		_ = prev.Close()
	}
	cols, rows := fitGridForViewport(vpW, vpH, fontSize)
	if obs {
		cols, rows = 100, 32
	}
	reattach(obs, cols, rows)
	return true
}

// ReattachIfDetached triggers a fresh live ANSI attach when no framed AttachStream is currently active.
func (st *SessionTerminal) ReattachIfDetached(fontSize float32) bool {
	if st == nil {
		return false
	}
	st.mu.Lock()
	if st.closed || st.stream != nil || st.reattachFn == nil {
		st.mu.Unlock()
		return false
	}
	obs := st.observe.Load()
	vpW, vpH := st.viewportW, st.viewportH
	reattach := st.reattachFn
	st.mu.Unlock()

	cols, rows := fitGridForViewport(vpW, vpH, fontSize)
	if obs {
		cols, rows = 100, 32
	}
	reattach(obs, cols, rows)
	return true
}

// FeedPlaintextFallback renders a temporary plain-text terminal.read snapshot without locking out
// a subsequent live ANSI stream (which cleanly resets the screen when its first live bytes arrive).
func (st *SessionTerminal) FeedPlaintextFallback(data []byte) {
	if len(data) == 0 {
		return
	}
	st.mu.Lock()
	if st.closed || (st.rawRing.Len() > 0 && !st.plaintextFallback) {
		st.mu.Unlock()
		return
	}
	st.plaintextFallback = true
	st.screen.Write(data)
	gt := st.ghostty
	st.mu.Unlock()
	if gt != nil {
		gt.Feed(data)
	}
	st.SetDiag("")
	st.bumpRevImmediate()
}

// Attach binds a live framed *AttachStream to this SessionTerminal and starts reading VT bytes.
func (st *SessionTerminal) Attach(stream *hc.AttachStream, cols, rows int) {
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		if stream != nil {
			_ = stream.Close()
		}
		return
	}
	prev := st.stream
	st.stream = stream
	gt := st.ghostty
	if cols > 0 && rows > 0 {
		st.screen.Resize(cols, rows)
	}
	queued := st.pendingInput
	st.pendingInput = nil
	st.mu.Unlock()

	// Call Ghostty Resize outside st.mu to prevent ABBA/self-deadlock with bridge.Resize!
	if gt != nil && cols > 0 && rows > 0 {
		gt.Resize(cols, rows)
	}

	if prev != nil {
		_ = prev.Close()
	}
	if stream == nil {
		return
	}

	// Flush any input typed while transitioning from observe -> active attach.
	for _, buf := range queued {
		_, _ = stream.Write(buf)
	}

	stream.OnResize(func(c, r int) {
		st.mu.Lock()
		st.screen.Resize(c, r)
		g := st.ghostty
		st.mu.Unlock()
		if g != nil {
			g.Resize(c, r)
		}
		st.bumpRev()
	})

	// Grant initial flow-control credit so credit-gated cores begin streaming immediately.
	_ = stream.SendCredit(65536)

	go st.readLoop(stream)
}

func (st *SessionTerminal) readLoop(stream *hc.AttachStream) {
	buf := make([]byte, 16*1024)
	first := true
	for {
		n, err := stream.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			st.Feed(chunk)
			_ = stream.SendCredit(uint32(n))
			if first {
				// This stream is live: whatever it was connecting to is connected, even when the
				// screen already held bytes (a re-attach, or a screen kept from before) and Feed
				// saw no first frame.
				first = false
				st.SetDiag("")
			}
		}
		if err != nil {
			st.mu.Lock()
			if st.stream == stream {
				st.stream = nil
			}
			st.mu.Unlock()
			return
		}
	}
}

// Feed writes VT bytes into both VTScreen and (if active) Ghostty, coalescing UI redraws & cache writes.
func (st *SessionTerminal) Feed(data []byte) {
	if len(data) == 0 {
		return
	}
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return
	}
	if st.plaintextFallback {
		st.plaintextFallback = false
		st.screen.Reset()
		st.rawRing.Reset()
	}
	firstFrame := st.rawRing.Len() == 0
	clip := st.screen.writeFrame(data)
	st.appendRawLocked(data)
	st.dirtyCache = true
	gt := st.ghostty
	st.mu.Unlock()

	if clip != nil && st.cx != nil {
		st.cx.Post(func() {
			st.mu.Lock()
			closed := st.closed
			st.mu.Unlock()
			if !closed {
				st.cx.SetClipboard(*clip)
			}
		})
	}
	if gt != nil {
		gt.Feed(data)
	}
	if firstFrame {
		st.SetDiag("")
		st.bumpRevImmediate()
	} else {
		st.bumpRev()
	}
}

func (st *SessionTerminal) appendRawLocked(data []byte) {
	if len(data) >= maxRawCacheBytes {
		st.rawRing.Reset()
		st.rawRing.Write(data[len(data)-maxRawCacheBytes:])
		return
	}
	if st.rawRing.Len()+len(data) > maxRawCacheBytes {
		keep := maxRawCacheBytes - len(data)
		existing := st.rawRing.Bytes()
		tail := append([]byte(nil), existing[len(existing)-keep:]...)
		st.rawRing.Reset()
		st.rawRing.Write(tail)
	}
	st.rawRing.Write(data)
}

// Observe reports whether the session is currently in non-intrusive observe mode (lock-free).
func (st *SessionTerminal) Observe() bool {
	return st.observe.Load()
}

// SetObserve switches between observe mode (no PTY resize) and active fit-width mode.
// When a reattach handler is wired, re-attaches cleanly with the updated observe flag;
// otherwise falls back to sending RESIZE on the current stream.
func (st *SessionTerminal) SetObserve(observe bool, fontSize float32) {
	st.observe.Store(observe)
	st.mu.Lock()
	stream := st.stream
	vpW, vpH := st.viewportW, st.viewportH
	reattach := st.reattachFn
	st.mu.Unlock()

	st.post(func() {
		if st.observeSig != nil {
			st.observeSig.Set(observe)
		}
	})

	cols, rows := fitGridForViewport(vpW, vpH, fontSize)
	if reattach != nil {
		if !observe {
			st.resizeLocal(cols, rows)
		}
		reattach(observe, cols, rows)
		return
	}
	if !observe {
		st.resizeRemote(stream, cols, rows)
	}
}

// SendInput sends bytes to the remote PTY. If currently in observe mode, promotes to active mode
// (re-attaching when wired and queueing the input so no keystroke is lost).
func (st *SessionTerminal) SendInput(data []byte, fontSize float32) error {
	if len(data) == 0 {
		return nil
	}
	wasObserve := st.observe.Swap(false)

	st.mu.Lock()
	stream := st.stream
	vpW, vpH := st.viewportW, st.viewportH
	reattach := st.reattachFn
	if wasObserve && reattach != nil {
		cp := append([]byte(nil), data...)
		st.pendingInput = append(st.pendingInput, cp)
		st.mu.Unlock()
		st.post(func() {
			if st.observeSig != nil {
				st.observeSig.Set(false)
			}
		})
		cols, rows := fitGridForViewport(vpW, vpH, fontSize)
		st.resizeLocal(cols, rows)
		reattach(false, cols, rows)
		return nil
	}
	st.mu.Unlock()

	if wasObserve {
		st.post(func() {
			if st.observeSig != nil {
				st.observeSig.Set(false)
			}
		})
		cols, rows := fitGridForViewport(vpW, vpH, fontSize)
		st.resizeRemote(stream, cols, rows)
	}

	if stream == nil {
		return io.ErrClosedPipe
	}
	_, err := stream.Write(data)
	return err
}

func (st *SessionTerminal) resizeLocal(cols, rows int) {
	if cols < 20 {
		cols = 58
	}
	if rows < 8 {
		rows = 24
	}
	st.mu.Lock()
	st.screen.Resize(cols, rows)
	gt := st.ghostty
	st.mu.Unlock()
	if gt != nil {
		gt.Resize(cols, rows)
	}
	st.bumpRevImmediate()
}

func (st *SessionTerminal) resizeRemote(stream *hc.AttachStream, cols, rows int) {
	if cols < 20 {
		cols = 58
	}
	if rows < 8 {
		rows = 24
	}
	if stream != nil {
		_ = stream.Resize(cols, rows)
	}
	st.resizeLocal(cols, rows)
}

func fitGridForViewport(vpW, vpH, fontSize float32) (cols, rows int) {
	if fontSize <= 0 {
		fontSize = float32(Tokens.FontVTDefault)
	}
	if vpW <= 0 {
		return 58, 24
	}
	cellW := fontSize * 0.62
	cellH := fontSize * 1.38
	cols = int((vpW - 16) / cellW)
	rows = int((vpH - 12) / cellH)
	cols = clampInt(cols, 32, 200)
	rows = clampInt(rows, 10, 80)
	return cols, rows
}

// Screen returns the underlying pure-Go VTScreen (always non-nil).
func (st *SessionTerminal) Screen() *VTScreen {
	return st.screen
}

// Ghostty returns the native Ghostty terminal when active on supported platforms, or nil.
func (st *SessionTerminal) Ghostty() *terminal.Terminal {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.ghostty
}

// SetSearch updates the active in-session search query.
func (st *SessionTerminal) SetSearch(q string) {
	if st.searchQuery != nil {
		st.searchQuery.Set(q)
	}
	if st.searchIdx != nil {
		st.searchIdx.Set(0)
	}
	if gt := st.Ghostty(); gt != nil {
		if strings.TrimSpace(q) == "" {
			gt.EndSearch()
		} else {
			gt.Search(q)
		}
	}
	st.scrollToActiveMatch()
	st.bumpRevImmediate()
}

// SearchMatches returns current search matches across scrollback + screen.
func (st *SessionTerminal) SearchMatches() []VTMatch {
	if st.searchQuery == nil {
		return nil
	}
	return st.screen.Search(st.searchQuery.Get())
}

// NextSearchMatch cycles forward through search matches and scrolls Canvas to the match.
func (st *SessionTerminal) NextSearchMatch() {
	m := st.SearchMatches()
	if len(m) == 0 || st.searchIdx == nil {
		return
	}
	st.searchIdx.Set((st.searchIdx.Get() + 1) % len(m))
	if gt := st.Ghostty(); gt != nil {
		gt.SearchNext()
	}
	st.scrollToActiveMatch()
	st.bumpRevImmediate()
}

// PrevSearchMatch cycles backward through search matches and scrolls Canvas to the match.
func (st *SessionTerminal) PrevSearchMatch() {
	m := st.SearchMatches()
	if len(m) == 0 || st.searchIdx == nil {
		return
	}
	idx := st.searchIdx.Get() - 1
	if idx < 0 {
		idx = len(m) - 1
	}
	st.searchIdx.Set(idx)
	if gt := st.Ghostty(); gt != nil {
		gt.SearchPrevious()
	}
	st.scrollToActiveMatch()
	st.bumpRevImmediate()
}

func (st *SessionTerminal) scrollToActiveMatch() {
	m := st.SearchMatches()
	if len(m) == 0 || st.searchIdx == nil {
		return
	}
	idx := st.searchIdx.Get()
	if idx < 0 || idx >= len(m) {
		return
	}
	y := float32(m[idx].Line)*float32(Tokens.FontVTDefault)*1.40 - 40
	if y < 0 {
		y = 0
	}
	st.scrollRef.ScrollTo(core.Point{X: 0, Y: core.Points(y)}, true)
}

// ScrollToBottom scrolls the VT scroll view back to the newest line.
func (st *SessionTerminal) ScrollToBottom() {
	if st.Ghostty() != nil {
		st.nativeRef.ScrollToBottom()
	} else {
		st.scrollRef.ScrollToEnd(true)
	}
	if st.scrolledUp != nil {
		st.scrolledUp.Set(false)
	}
}

// Detach closes the live stream and keeps the screen as it is, so nothing streams while nobody
// looks; ReattachIfDetached brings the stream back.
func (st *SessionTerminal) Detach() {
	if st == nil {
		return
	}
	st.mu.Lock()
	stream := st.stream
	st.stream = nil
	st.mu.Unlock()
	if stream != nil {
		_ = stream.Close()
	}
}

// Close releases the framed attach channel and native terminal, saving the latest frame to cache.
func (st *SessionTerminal) Close() {
	st.mu.Lock()
	if st.closed {
		st.mu.Unlock()
		return
	}
	st.closed = true
	stream := st.stream
	st.stream = nil
	gt := st.ghostty
	st.ghostty = nil
	bridge := st.ghosttyIO
	st.ghosttyIO = nil
	cache := st.frameCache
	key := st.key
	var snapshot []byte
	if cache != nil && st.rawRing.Len() > 0 {
		snapshot = append([]byte(nil), st.rawRing.Bytes()...)
	}
	st.mu.Unlock()

	if cache != nil && len(snapshot) > 0 {
		cache.Put(key, snapshot)
	}
	if stream != nil {
		_ = stream.Close()
	}
	if bridge != nil {
		_ = bridge.Close()
	}
	if gt != nil {
		_ = gt.Close()
	}
}

func (st *SessionTerminal) bumpRev() {
	if !st.revScheduled.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(20*time.Millisecond, func() {
		st.revScheduled.Store(false)
		st.flushCacheSnapshot()
		st.bumpRevImmediate()
	})
}

func (st *SessionTerminal) flushCacheSnapshot() {
	st.mu.Lock()
	if st.closed || !st.dirtyCache || st.frameCache == nil {
		st.mu.Unlock()
		return
	}
	st.dirtyCache = false
	cache := st.frameCache
	key := st.key
	snapshot := append([]byte(nil), st.rawRing.Bytes()...)
	st.mu.Unlock()
	if len(snapshot) > 0 {
		cache.Put(key, snapshot)
	}
}

func (st *SessionTerminal) bumpRevImmediate() {
	if st.rev == nil {
		return
	}
	next := st.screen.Seq()
	st.post(func() {
		st.rev.Set(next)
	})
}

func (st *SessionTerminal) post(fn func()) {
	if st.cx != nil {
		st.cx.Post(fn)
		return
	}
	fn()
}

// sessionGhosttyBridge connects base/terminal.Terminal input back to SessionTerminal.SendInput
// while strictly blocking resize callbacks in observe mode (lock-free via atomic.Bool).
type sessionGhosttyBridge struct {
	st   *SessionTerminal
	done chan struct{}
	once sync.Once
}

func newSessionGhosttyBridge(st *SessionTerminal) *sessionGhosttyBridge {
	return &sessionGhosttyBridge{st: st, done: make(chan struct{})}
}

func (b *sessionGhosttyBridge) Read(p []byte) (int, error) {
	<-b.done
	return 0, io.EOF
}

func (b *sessionGhosttyBridge) Write(p []byte) (int, error) {
	if err := b.st.SendInput(p, float32(Tokens.FontVTDefault)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (b *sessionGhosttyBridge) Resize(cols, rows int) error {
	// Strictly respect observe mode without acquiring st.mu (prevents ABBA deadlock).
	if b.st.Observe() {
		return nil
	}
	b.st.mu.Lock()
	stream := b.st.stream
	b.st.mu.Unlock()
	if stream != nil {
		return stream.Resize(cols, rows)
	}
	return nil
}

func (b *sessionGhosttyBridge) Close() error {
	b.once.Do(func() { close(b.done) })
	return nil
}

// RenderSessionTerminal renders the VT terminal surface reactively (native Ghostty on iOS/macOS/desktop,
// high-speed pure-Go VTScreen + core.Canvas on Android and headless tests).
func RenderSessionTerminal(
	cx *core.Scope,
	st *SessionTerminal,
	palFn func() Palette,
	vtPalFn func() VTPalette,
	fontSizeFn func() float32,
) core.Node {
	return RenderSessionTerminalVisible(cx, st, palFn, vtPalFn, fontSizeFn, nil)
}

const maxVTCanvasRenderLines = 300

// RenderSessionTerminalVisible renders the VT surface and pauses Canvas draw commits while visibleFn() is false,
// eliminating background pipe traffic while keeping the native View mounted for <1ms visibility switching.
func RenderSessionTerminalVisible(
	cx *core.Scope,
	st *SessionTerminal,
	palFn func() Palette,
	vtPalFn func() VTPalette,
	fontSizeFn func() float32,
	visibleFn func() bool,
) core.Node {
	return RenderSessionTerminalConfigured(cx, st, palFn, vtPalFn, fontSizeFn, nil, visibleFn)
}

// RenderSessionTerminalConfigured renders the VT surface with dynamic font family, size, color scheme, and visibility pause.
func RenderSessionTerminalConfigured(
	cx *core.Scope,
	st *SessionTerminal,
	palFn func() Palette,
	vtPalFn func() VTPalette,
	fontSizeFn func() float32,
	fontFamilyFn func() string,
	visibleFn func() bool,
) core.Node {
	isVisible := func() bool {
		return visibleFn == nil || visibleFn()
	}
	getFontSize := func() float32 {
		fs := fontSizeFn()
		if fs <= 0 {
			return float32(Tokens.FontVTDefault)
		}
		return fs
	}
	getFontFamily := func() string {
		if fontFamilyFn != nil {
			if fam := fontFamilyFn(); fam != "" {
				return fam
			}
		}
		return vtFontFamily
	}

	if st == nil {
		return core.View{
			StyleFunc: func() core.Style {
				return core.Style{
					FlexGrow:   1,
					Background: vtPalFn().Bg,
					Padding:    core.All(Tokens.Space3),
				}
			},
			Children: []core.Node{
				core.Text{
					Content: tr().SessionVtConnecting(),
					StyleFunc: func() core.Style {
						return core.Style{
							Color:    vtPalFn().Muted,
							FontSize: core.Points(getFontSize()),
						}
					},
				},
			},
		}
	}

	diag := core.Show{When: func() bool { return st.diag != nil && st.diag.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: st.diag.Get, Role: core.RoleStatus, Style: core.Style{Padding: core.Symmetric(Tokens.Space2, Tokens.Space3), FontSize: Tokens.FontCaption, FontFamily: core.FontMonospace}, StyleFunc: func() core.Style { return core.Style{Color: vtPalFn().Muted} }}
	}}

	// Native Ghostty surface on platforms that support it (iOS/macOS/Linux/Windows).
	if gt := st.Ghostty(); gt != nil {
		return core.View{
			TestID: "vt-surface",
			StyleFunc: func() core.Style {
				return core.Style{
					FlexGrow:   1,
					Background: vtPalFn().Bg,
				}
			},
			OnLayout: func(b core.Bounds) {
				st.mu.Lock()
				st.viewportW = float32(b.Size.Width)
				st.viewportH = float32(b.Size.Height)
				st.mu.Unlock()
			},
			Children: []core.Node{
				diag,
				core.Dynamic(func(*core.Scope) core.Node {
					th := GhosttyThemeFor(vtPalFn())
					return terminal.View{
						Ref:       &st.nativeRef,
						Terminal:  gt,
						Theme:     th,
						DarkTheme: th,
						NoKeyBar:  true,
						Font: core.Font{
							Family: getFontFamily(),
							Size:   core.Points(getFontSize()),
						},
						Style:  core.Style{FlexGrow: 1},
						TestID: "vt-ghostty",
					}
				}),
			},
		}
	}

	// Pure-Go VTScreen Canvas surface (Android arm64 + headless tests).
	// Renders the true 2D terminal grid (preserving TUI boxes/tables & full ANSI colors)
	// with horizontal scroll in Observe mode and native PTY reflow when Fit-to-Width is active.
	padX := float32(8)
	padY := float32(8)

	return core.Scroll{
		Ref:    &st.scrollRef,
		TestID: "vt-surface",
		// Dragging the terminal (reading history, or past its bottom) puts the keyboard away.
		Behavior:      core.ScrollBehavior{KeyboardDismissMode: core.KeyboardDismissInteractive},
		MinZoomScale:  0.6,
		MaxZoomScale:  2.2,
		HideIndicator: false,
		StyleFunc: func() core.Style {
			return core.Style{
				FlexGrow:   1,
				Background: vtPalFn().Bg,
			}
		},
		OnLayout: func(b core.Bounds) {
			st.mu.Lock()
			st.viewportW = float32(b.Size.Width)
			st.viewportH = float32(b.Size.Height)
			st.mu.Unlock()
		},
		OnScroll: func(ev core.ScrollEvent) {
			if ev.Stale || st.scrolledUp == nil {
				return
			}
			distFromBottom := float32(ev.ContentSize.Height) - (float32(ev.Offset.Y) + float32(ev.Size.Height))
			st.scrolledUp.Set(distFromBottom > 60)
		},
		Children: []core.Node{
			diag,
			core.Show{
				When: func() bool {
					return st.historyHint != nil && st.historyHint.Get() != "" && (st.diag == nil || st.diag.Get() == "")
				},
				Then: func(cx *core.Scope) core.Node {
					return core.View{
						TestID: "vt-load-more-history",
						Role:   core.RoleButton,
						OnPress: func(core.PressEvent) {
							st.LoadMoreHistory()
						},
						StyleFunc: func() core.Style {
							pal := palFn()
							return core.Style{
								AlignItems:  core.AlignCenter,
								Padding:     core.Symmetric(core.Points(6), Tokens.Space3),
								Borders:     core.Edges{Bottom: 1},
								BorderColor: pal.Separator,
							}
						},
						Children: []core.Node{
							core.Text{
								ContentFunc: st.historyHint.Get,
								StyleFunc: func() core.Style {
									return core.Style{
										Color:      vtPalFn().Accent,
										FontSize:   Tokens.FontMonoMeta,
										FontWeight: core.FontWeightMedium,
									}
								},
							},
						},
					}
				},
			},
			core.Scroll{
				Horizontal: true,
				NoShrink:   true,
				TestID:     "vt-surface-hscroll",
				StyleFunc: func() core.Style {
					return core.Style{Background: vtPalFn().Bg}
				},
				Children: []core.Node{
					core.View{
						TestID: "vt-press",
						// A long press opens the lines around it for selecting and copying: the grid is
						// drawn on a canvas, which has no text of its own to select.
						OnLongPress: func(ev core.PressEvent) {
							if st.pickText == nil {
								return
							}
							cellH := getFontSize() * 1.40
							st.pickText(vtPickText(st.screen, int((float32(ev.Position.Y)-padY)/cellH)))
						},
						OnPress: func(ev core.PressEvent) {
							if !st.RightClickArmed() {
								return
							}
							st.rightClickArmed.Set(false)
							fs := getFontSize()
							cellW := fs * 0.62
							cellH := fs * 1.40
							col := int((float32(ev.Position.X)-padX)/cellW) + 1
							lineIdx := int((float32(ev.Position.Y) - padY) / cellH)
							total := st.screen.TotalLines()
							_, screenRows := st.screen.Size()
							rendered := total
							if rendered > maxVTCanvasRenderLines {
								rendered = maxVTCanvasRenderLines
							}
							visibleStart := rendered - screenRows
							if visibleStart < 0 {
								visibleStart = 0
							}
							row := (lineIdx - visibleStart) + 1
							if col < 1 {
								col = 1
							}
							if row < 1 {
								row = 1
							}
							if row > screenRows && screenRows > 0 {
								row = screenRows
							}
							sgr := fmt.Sprintf("\x1b[<2;%d;%dM\x1b[<2;%d;%dm", col, row, col, row)
							_ = st.SendInput([]byte(sgr), fs)
						},
						Children: []core.Node{
							core.Canvas{
								TestID: "vt-canvas",
								StyleFunc: func() core.Style {
									if !isVisible() {
										return core.Style{
											Width:      core.Pt(320),
											Height:     core.Pt(220),
											Background: vtPalFn().Bg,
										}
									}
									if st.rev != nil {
										_ = st.rev.Get()
									}
									fs := getFontSize()
									cellW := fs * 0.62
									cellH := fs * 1.40
									cols, _ := st.screen.Size()
									totalLines := st.screen.TotalLines()
									if totalLines > maxVTCanvasRenderLines {
										totalLines = maxVTCanvasRenderLines
									}
									w := core.Points(padX*2 + float32(cols)*cellW)
									h := core.Points(padY*2 + float32(totalLines)*cellH)
									if h < 220 {
										h = 220
									}
									return core.Style{
										Width:      core.Pt(w),
										Height:     core.Pt(h),
										Background: vtPalFn().Bg,
									}
								},
								Draw: func(d *core.Drawing, size core.Size) {
									if !isVisible() {
										return
									}
									if st.rev != nil {
										_ = st.rev.Get()
									}
									fs := getFontSize()
									cellW := fs * 0.62
									cellH := fs * 1.40
									var query string
									var activeMatch int
									if st.searchQuery != nil {
										query = st.searchQuery.Get()
									}
									if st.searchIdx != nil {
										activeMatch = st.searchIdx.Get()
									}
									drawVTScreen(d, size, st.screen, palFn(), vtPalFn(), getFontFamily(), fs, cellW, cellH, padX, padY, query, activeMatch)
								},
							},
						},
					},
				},
			},
		},
	}
}

// mapTerminalGlyph substitutes Unicode Misc-Technical symbols missing from JetBrains Mono
// and Android default fallback fonts (like U+23F5 '⏵' in Claude Code) with crisp geometric equivalents.
func mapTerminalGlyph(r rune) rune {
	switch r {
	case '\u23f5': // ⏵
		return '\u25b8' // ▸
	case '\u23f4': // ⏴
		return '\u25c2' // ◂
	case '\u23fa': // ⏺
		return '\u25cf' // ●
	case '\u23f8': // ⏸
		return '\u2016' // ‖
	default:
		return r
	}
}

func drawVTScreen(
	d *core.Drawing,
	size core.Size,
	screen *VTScreen,
	pal Palette,
	vtPal VTPalette,
	fontFamily string,
	fontSize, cellW, cellH, padX, padY float32,
	searchQuery string,
	activeMatch int,
) {
	// Background fill.
	d.SetFillColor(vtPal.Bg)
	d.BeginPath().Rect(0, 0, float32(size.Width), float32(size.Height)).Fill()

	all := screen.AllLines()
	sbLen := screen.ScrollbackLen()
	if screen.InAltScreen() {
		sbLen = 0
	}
	lineOffset := 0
	if len(all) > maxVTCanvasRenderLines {
		lineOffset = len(all) - maxVTCanvasRenderLines
		all = all[lineOffset:]
	}
	curCol, curRow, curVis := screen.Cursor()

	var matches []VTMatch
	if strings.TrimSpace(searchQuery) != "" {
		matches = screen.Search(searchQuery)
	}

	// CRITICAL PERFORMANCE INVARIANT ON ANDROID:
	// Keep TextBaseline at default BaselineAlphabetic + TextAlignLeft!
	// In NSGo v0.3.0 (internal/driver/canvas.go:821), any non-alphabetic baseline triggers
	// 6 synchronous Go->Java StaticLayout IPC round-trips PER FillText call (30,000+ RPCs per CJK frame!).
	// Using BaselineAlphabetic + measuring Ascent ONCE per frame makes every FillText 0-IPC!
	d.SetTextBaseline(core.BaselineAlphabetic)
	d.SetTextAlign(core.TextAlignLeft)

	if fontFamily == "" {
		fontFamily = vtFontFamily
	}
	baseFont := core.Font{
		Family: fontFamily,
		Size:   core.Points(fontSize),
	}
	ascent := d.TextMetrics("Mg", baseFont).Ascent
	if ascent <= 0 {
		ascent = fontSize * 0.82
	}

	for relIdx, row := range all {
		absLineIdx := lineOffset + relIdx
		y := padY + float32(relIdx)*cellH

		// Pass 1: cell background rectangles.
		for col := 0; col < len(row); col++ {
			cell := row[col]
			if cell.Width == 0 {
				continue
			}
			bgCol := cell.Style.BG.Resolve(vtPal, false)
			hasBG := cell.Style.BG.Kind != VTColorDefault
			if cell.Style.Inverse {
				bgCol = cell.Style.FG.Resolve(vtPal, true)
				hasBG = true
			}
			if hasBG {
				w := float32(cell.Width) * cellW
				d.SetFillColor(bgCol)
				d.BeginPath().Rect(padX+float32(col)*cellW, y, w, cellH).Fill()
			}
		}

		// Search match highlights (translucent semantic fills so vtPal.Fg text stays WCAG AA readable in Light & Dark).
		for mi, m := range matches {
			if m.Line != absLineIdx {
				continue
			}
			x := padX + float32(m.Col)*cellW
			w := float32(m.Length) * cellW
			hl := pal.RunningSoft
			if mi == activeMatch {
				hl = pal.WarnSoft
			}
			d.SetFillColor(hl)
			d.BeginPath().Rect(x, y, w, cellH).Fill()
			if mi == activeMatch {
				d.SetFillColor(vtPal.Amber)
				d.BeginPath().Rect(x, y+cellH-2, w, 2).Fill()
			}
		}

		// Cursor drawn BEFORE text (as underline bar so character underneath stays readable).
		if curVis && absLineIdx == sbLen+curRow {
			d.SetFillColor(vtPal.Cursor)
			d.BeginPath().Rect(padX+float32(curCol)*cellW, y+cellH-2, cellW, 2).Fill()
		}

		// Pass 2: run-length batched ASCII/narrow runs; wide CJK/emoji drawn at exact col*cellW with 0 IPC!
		col := 0
		for col < len(row) {
			cell := row[col]
			if cell.Width == 0 || cell.Rune == 0 || cell.Rune == ' ' {
				col++
				continue
			}
			startCol := col
			runStyle := cell.Style
			var buf strings.Builder
			if cell.Width == 2 {
				buf.WriteRune(mapTerminalGlyph(cell.Rune))
				col += 2
			} else {
				for col < len(row) {
					c := row[col]
					if c.Width == 0 {
						col++
						continue
					}
					if c.Width == 2 || c.Style != runStyle {
						break
					}
					if c.Rune == 0 {
						buf.WriteByte(' ')
					} else {
						buf.WriteRune(mapTerminalGlyph(c.Rune))
					}
					col++
				}
			}

			fgCol := runStyle.FG.Resolve(vtPal, true)
			if runStyle.Inverse {
				fgCol = runStyle.BG.Resolve(vtPal, false)
			}
			if runStyle.Dim {
				fgCol = vtPal.Muted
			}

			f := baseFont
			if runStyle.Bold {
				f.Weight = core.FontWeightBold
			}
			if runStyle.Italic {
				f.Italic = true
			}
			d.SetFillColor(fgCol)
			d.FillText(buf.String(), padX+float32(startCol)*cellW, y+1+ascent, f)

			if runStyle.Underline {
				d.SetFillColor(fgCol)
				d.BeginPath().Rect(padX+float32(startCol)*cellW, y+cellH-2, float32(col-startCol)*cellW, 1).Fill()
			}
		}
	}
}
