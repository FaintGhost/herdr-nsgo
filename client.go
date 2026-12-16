package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RPCError is one hc failure. data.kind names it stably across versions, so
// the UI can say what to do next instead of echoing the message.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Kind string `json:"kind"`
	} `json:"data"`
	Method string `json:"-"`
}

func (e *RPCError) Error() string {
	if e.Data.Kind != "" {
		return fmt.Sprintf("%s: %s", e.Data.Kind, e.Message)
	}
	return e.Message
}

// Kind is the stable failure name, or "" when the core sent none.
func (e *RPCError) Kind() string { return e.Data.Kind }

// Remediation is the "how to fix it" line a person reads under the failure.
// Every kind names the repair, never the symptom alone.
func (e *RPCError) Remediation() string {
	switch e.Data.Kind {
	case "not_found":
		return tr().AppRpcNotFound()
	case "machine_unknown":
		return tr().AppRpcMachineUnknown()
	case "finished":
		return tr().AppRpcFinished()
	case "blocked":
		return tr().AppRpcBlocked()
	case "status_mismatch":
		return tr().AppRpcStatusMismatch()
	case "unavailable":
		return tr().AppRpcUnavailable()
	case "config":
		return tr().AppRpcConfig()
	case "needs_target":
		return tr().AppRpcNeedsTarget()
	case "needs_framed":
		return tr().AppRpcNeedsFramed()
	case "name_taken":
		return tr().AppRpcNameTaken()
	case "spawn_failed":
		return tr().AppRpcSpawnFailed()
	case "invalid_params":
		return tr().AppRpcInvalidParams()
	case "cancelled":
		return tr().AppRpcCancelled()
	}
	if e.Message != "" {
		return tr().AppRpcGeneric(e.Method, strconv.Itoa(e.Code), e.Error())
	}
	return tr().AppRpcRetry()
}

// Client speaks JSON-RPC 2.0 with a core: newline-delimited before hello,
// and optionally 9-byte LE binary framed after HelloFramed.
type Client struct {
	rw      io.ReadWriteCloser // the transport as dialed
	wire    *wire              // rw as the watchdog sees it; all reads and writes go through it
	born    time.Time
	debt    atomic.Uint64 // reads+1 as of the oldest request still owed a byte; see owe
	enc     *json.Encoder
	writeMu sync.Mutex
	nextID  atomic.Int64
	framed  atomic.Bool
	helloID atomic.Int64 // request ID expecting framed upgrade
	// sendFramed sends requests as frames before hello's answer has switched the link: see
	// HelloFramedPipelined. Reading still waits for that answer.
	sendFramed atomic.Bool

	mu          sync.Mutex
	pending     map[int64]chan reply
	streams     map[uint32]*AttachStream
	eventChans  map[uint32]chan queuedFrame
	earlyFrames map[uint32][]queuedFrame
	earlySince  map[uint32]time.Time // when each channel's first early frame came
	events      func(Event)
	closed      chan struct{}
	once        sync.Once
	err         error
}

type reply struct {
	result json.RawMessage
	err    error
}

// NewClient starts reading from rw. It does not handshake; call Hello or HelloFramed.
func NewClient(rw io.ReadWriteCloser) *Client { return newClient(rw, defaultLinkDeadAfter) }

// newClient is NewClient with the watchdog's window: a link that owes an answer and sends nothing
// for deadAfter is closed.
func newClient(rw io.ReadWriteCloser, deadAfter time.Duration) *Client {
	w := &wire{rw: rw}
	c := &Client{
		rw:          rw,
		wire:        w,
		born:        time.Now(),
		enc:         json.NewEncoder(w),
		pending:     make(map[int64]chan reply),
		streams:     make(map[uint32]*AttachStream),
		eventChans:  make(map[uint32]chan queuedFrame),
		earlyFrames: make(map[uint32][]queuedFrame),
		earlySince:  make(map[uint32]time.Time),
		closed:      make(chan struct{}),
	}
	go c.readLoop()
	go c.watch(deadAfter)
	return c
}

// IsFramed reports whether this connection switched to binary framed mode.
func (c *Client) IsFramed() bool { return c.framed.Load() }

// OnEvent sets the handler called for every events.subscribe notification.
func (c *Client) OnEvent(f func(Event)) {
	c.mu.Lock()
	c.events = f
	c.mu.Unlock()
}

func (c *Client) readLoop() {
	br := bufio.NewReaderSize(c.wire, 1<<20)
	for !c.framed.Load() {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			upgraded := c.dispatchJSON(line, true)
			if upgraded {
				c.framed.Store(true)
				break
			}
		}
		if err != nil {
			c.failRead(err)
			return
		}
	}
	// Binary framed loop after hello(framed: true).
	for {
		ch, kind, body, err := readRawFrame(br)
		if err != nil {
			c.failRead(err)
			return
		}
		if ch == 0 && kind == FrameData {
			c.dispatchJSON(body, false)
			continue
		}
		c.dispatchStreamFrame(ch, kind, body)
	}
}

func (c *Client) dispatchStreamFrame(ch uint32, kind FrameKind, body []byte) {
	c.mu.Lock()
	events := c.eventChans[ch]
	stream := c.streams[ch]
	if events == nil && stream == nil {
		// Frames on a freshly opened channel can arrive before Attach/Subscribe
		// finishes decoding its JSON-RPC reply; buffer them briefly so initial paint is never lost.
		now := time.Now()
		if _, waiting := c.earlySince[ch]; !waiting {
			c.dropStaleEarlyFramesLocked(now)
			c.earlySince[ch] = now
		}
		if len(c.earlyFrames[ch]) < 64 {
			c.earlyFrames[ch] = append(c.earlyFrames[ch], queuedFrame{kind: kind, body: body})
		}
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	if events != nil {
		select {
		case events <- queuedFrame{kind: kind, body: body}:
		case <-c.closed:
		}
		return
	}
	if stream != nil {
		stream.deliver(kind, body)
	}
}

// readEvents consumes the subscription in wire order. JSON lines can share a
// DATA frame or span frames. CREDIT counts bytes, independently of line breaks.
func (c *Client) readEvents(ch uint32, early []queuedFrame, frames <-chan queuedFrame) {
	const window = 64 << 10
	grant := func(n uint32) bool {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], n)
		return c.writeFrame(ch, FrameCredit, b[:]) == nil
	}
	if !grant(window) {
		_ = c.Close()
		return
	}
	var tail []byte
	var consumed uint32
	for {
		var f queuedFrame
		if len(early) > 0 {
			f, early = early[0], early[1:]
		} else {
			select {
			case <-c.closed:
				return
			case f = <-frames:
			}
		}
		if f.kind == FrameClose {
			_ = c.Close()
			return
		}
		if f.kind != FrameData {
			continue
		}
		consumed += uint32(len(f.body))
		if consumed >= window/2 {
			if !grant(consumed) {
				_ = c.Close()
				return
			}
			consumed = 0
		}
		c.mu.Lock()
		fn := c.events
		c.mu.Unlock()
		tail = append(tail, f.body...)
		for {
			line, rest, ok := bytes.Cut(tail, []byte{'\n'})
			if !ok {
				break
			}
			if fn != nil && len(line) > 0 {
				c.deliverEventJSON(line, fn)
			}
			tail = rest
		}
		// Older cores can send a complete object without a trailing newline.
		if len(tail) > 0 && json.Valid(tail) {
			if fn != nil {
				c.deliverEventJSON(tail, fn)
			}
			tail = nil
		}
		if len(tail) > maxFramePayload {
			_ = c.Close()
			return
		}
	}
}

func (c *Client) deliverEventJSON(raw []byte, evFn func(Event)) {
	// Framed subscribe channel may deliver raw Event JSON OR a JSON-RPC notification envelope.
	var env struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Type   string          `json:"type"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	if env.Method == "event" && len(env.Params) > 0 {
		var ev Event
		if json.Unmarshal(env.Params, &ev) == nil {
			evFn(ev)
		}
		return
	}
	if env.Method == "missed" {
		evFn(Event{Type: "missed", Data: env.Params})
		return
	}
	if env.Type != "" {
		var ev Event
		if json.Unmarshal(raw, &ev) == nil {
			evFn(ev)
		}
	}
}

// dispatchJSON processes one JSON-RPC message and returns true if this message
// was a successful framed hello response that flips the wire to binary frames.
func (c *Client) dispatchJSON(line []byte, checkFramedUpgrade bool) bool {
	var env struct {
		ID     *int64          `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return false
	}
	if env.Method != "" {
		c.mu.Lock()
		evFn := c.events
		c.mu.Unlock()
		if evFn != nil {
			if env.Method == "event" {
				var ev Event
				if json.Unmarshal(env.Params, &ev) == nil {
					evFn(ev)
				}
			} else if env.Method == "missed" {
				evFn(Event{Type: "missed", Data: env.Params})
			}
		}
		return false
	}
	if env.ID == nil {
		return false
	}

	upgraded := false
	if checkFramedUpgrade && env.Error == nil && *env.ID == c.helloID.Load() && *env.ID != 0 {
		var hr struct {
			Framed bool `json:"framed"`
		}
		if json.Unmarshal(env.Result, &hr) == nil && hr.Framed {
			upgraded = true
			c.framed.Store(true)
		}
	}

	c.mu.Lock()
	ch := c.pending[*env.ID]
	delete(c.pending, *env.ID)
	c.mu.Unlock()
	if ch == nil {
		return upgraded
	}
	if env.Error != nil {
		ch <- reply{err: env.Error}
		return upgraded
	}
	ch <- reply{result: env.Result}
	return upgraded
}

func (c *Client) writeFrame(ch uint32, kind FrameKind, body []byte) error {
	c.writeMu.Lock()
	err := writeRawFrame(c.wire, ch, kind, body)
	c.writeMu.Unlock()
	if err != nil {
		c.failWrite(err)
	}
	return err
}

// earlyFrameWait is how long frames wait for the call that opens their channel. No reply takes
// this long to decode, so frames older than this belong to a stream already closed here.
const earlyFrameWait = 30 * time.Second

// dropStaleEarlyFramesLocked forgets frames nobody claimed: the core keeps sending on a channel
// until it has read this side's CLOSE. Caller holds c.mu.
func (c *Client) dropStaleEarlyFramesLocked(now time.Time) {
	for ch, since := range c.earlySince {
		if now.Sub(since) > earlyFrameWait {
			delete(c.earlyFrames, ch)
			delete(c.earlySince, ch)
		}
	}
}

func (c *Client) removeStream(ch uint32) {
	c.mu.Lock()
	delete(c.streams, ch)
	c.mu.Unlock()
}

func (c *Client) failRead(err error) {
	if errors.Is(err, io.EOF) {
		c.fail("eof", err)
		return
	}
	c.fail("read error: "+err.Error(), err)
}

func (c *Client) failWrite(err error) { c.fail("write error: "+err.Error(), err) }

// fail ends the client once, for the reason why, and logs the line every closed link leaves.
func (c *Client) fail(why string, err error) {
	c.once.Do(func() {
		c.err = err
		close(c.closed)
		c.mu.Lock()
		waiting := len(c.pending)
		for id, ch := range c.pending {
			delete(c.pending, id)
			ch <- reply{err: fmt.Errorf("connection lost: %w", err)}
		}
		streams := make([]*AttachStream, 0, len(c.streams))
		for _, st := range c.streams {
			streams = append(streams, st)
		}
		c.streams = make(map[uint32]*AttachStream)
		c.mu.Unlock()
		last := "no byte ever came"
		if at := c.wire.lastIn.Load(); at != 0 {
			last = fmt.Sprintf("last byte %dms ago", time.Since(time.Unix(0, at)).Milliseconds())
		}
		log.Printf("hc link closed: %s; up %s, %s, %d requests waiting", why, time.Since(c.born).Round(time.Millisecond), last, waiting)
		for _, st := range streams {
			st.closeLocal(err)
		}
	})
}

// Closed reports the connection's end, if any.
func (c *Client) Closed() <-chan struct{} { return c.closed }

// Close ends the connection and all multiplexed streams.
func (c *Client) Close() error { return c.CloseFor("closed") }

// Call runs one JSON-RPC method and decodes its result into out.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan reply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()

	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}

	c.owe()
	var err error
	if c.framed.Load() || c.sendFramed.Load() {
		var raw []byte
		raw, err = json.Marshal(msg)
		if err == nil {
			err = c.writeFrame(0, FrameData, raw)
		}
	} else {
		c.writeMu.Lock()
		err = c.enc.Encode(msg)
		c.writeMu.Unlock()
		if err != nil {
			c.failWrite(err)
		}
	}
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}

	select {
	case r := <-ch:
		if r.err != nil {
			if re, ok := r.err.(*RPCError); ok {
				re.Method = method
			}
			return r.err
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(r.result, out)
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.closed:
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return errors.New("connection closed")
	}
}

// Hello is the unframed handshake (kept for compatibility with simple checks).
func (c *Client) Hello(ctx context.Context) (HelloResult, error) {
	var out HelloResult
	err := c.Call(ctx, "hello", map[string]any{
		"generation": 1,
		"calls_you":  "herdr-nsgo",
	}, &out)
	return out, err
}

// HelloFramed negotiates binary framed multiplexing for concurrent attach + events + RPC.
func (c *Client) HelloFramed(ctx context.Context) (HelloResult, error) {
	wait, err := c.sendHelloFramed()
	if err != nil {
		return HelloResult{}, err
	}
	return wait(ctx)
}

// HelloFramedPipelined sends hello and lets the requests that follow go out at once as frames,
// without waiting for hello's answer: on a slow link the first list then costs one round trip
// after the connect, not two. Only for a core that answered framed before, as one that does not
// speak frames would read them as garbage. Call the returned func for hello's answer.
func (c *Client) HelloFramedPipelined() (func(context.Context) (HelloResult, error), error) {
	wait, err := c.sendHelloFramed()
	if err != nil {
		return nil, err
	}
	c.sendFramed.Store(true)
	return wait, nil
}

func (c *Client) sendHelloFramed() (func(context.Context) (HelloResult, error), error) {
	id := c.nextID.Add(1)
	c.helloID.Store(id)
	ch := make(chan reply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "hello",
		"params": map[string]any{
			"generation": 1,
			"framed":     true,
			"calls_you":  "herdr-nsgo",
			"features":   []string{"resize_notifications", "automatic_input"},
		},
	}
	// No debt for hello: its caller's deadline bounds it, and a watchdog ping sent before the reply
	// would go out as a line on a stream hc is switching to frames, which makes hc hang up.
	c.writeMu.Lock()
	err := c.enc.Encode(msg)
	c.writeMu.Unlock()
	if err != nil {
		c.failWrite(err)
		return nil, err
	}

	return func(ctx context.Context) (HelloResult, error) {
		select {
		case r := <-ch:
			if r.err != nil {
				if re, ok := r.err.(*RPCError); ok {
					re.Method = "hello"
				}
				return HelloResult{}, r.err
			}
			var out HelloResult
			if err := json.Unmarshal(r.result, &out); err != nil {
				return HelloResult{}, err
			}
			return out, nil
		case <-ctx.Done():
			c.mu.Lock()
			delete(c.pending, id)
			c.mu.Unlock()
			return HelloResult{}, ctx.Err()
		case <-c.closed:
			return HelloResult{}, errors.New("connection closed")
		}
	}, nil
}

// List returns the terminals and machines this core sees.
func (c *Client) List(ctx context.Context, all bool) (ListResult, error) {
	var out ListResult
	err := c.Call(ctx, "terminal.list", map[string]any{"all": all}, &out)
	return out, err
}

// Machines lists the connected and configured machines.
func (c *Client) Machines(ctx context.Context) ([]MachineView, error) {
	var out MachineListResult
	err := c.Call(ctx, "machine.list", nil, &out)
	return out.Machines, err
}

// Templates lists the ready-made agent templates configured on this core.
func (c *Client) Templates(ctx context.Context) ([]Template, error) {
	var out TemplatesResult
	err := c.Call(ctx, "templates.list", nil, &out)
	return out.Templates, err
}

// Get returns one terminal's record.
func (c *Client) Get(ctx context.Context, addr string) (Terminal, error) {
	var out Terminal
	err := c.Call(ctx, "terminal.get", map[string]any{"terminal": addr}, &out)
	return out, err
}

// Run starts a new shell or agent/template terminal on this core (or remote machine via On).
func (c *Client) Run(ctx context.Context, p RunParams) (RunResult, error) {
	var out RunResult
	err := c.Call(ctx, "terminal.run", p, &out)
	return out, err
}

// Kill terminates a live terminal's process.
func (c *Client) Kill(ctx context.Context, addr string) (Terminal, error) {
	var out Terminal
	err := c.Call(ctx, "terminal.kill", map[string]any{"terminal": addr}, &out)
	return out, err
}

// Rm removes a finished terminal record.
func (c *Client) Rm(ctx context.Context, addr string) error {
	var out map[string]any
	return c.Call(ctx, "terminal.rm", map[string]any{"terminal": addr}, &out)
}

// Read returns the screen plus lines of history as text.
func (c *Client) Read(ctx context.Context, addr string, lines int) (ReadResult, error) {
	var out ReadResult
	err := c.Call(ctx, "terminal.read", map[string]any{"terminal": addr, "lines": lines}, &out)
	return out, err
}

// FileRead reads lines from a remote file on this core or a federated machine (p.On).
func (c *Client) FileRead(ctx context.Context, p FileReadParams) (FileReadResult, error) {
	var out FileReadResult
	err := c.Call(ctx, "file.read", p, &out)
	return out, err
}

// MachineExec executes a bounded command on this core or a federated machine (p.On).
// Timeout defaults to 5.0 seconds (capped at 600s per herdr-core OpenRPC schema).
func (c *Client) MachineExec(ctx context.Context, p ExecParams) (ExecResult, error) {
	if p.Timeout <= 0 {
		p.Timeout = 5.0
	} else if p.Timeout > 600 {
		p.Timeout = 600
	}
	var out ExecResult
	err := c.Call(ctx, "machine.exec", p, &out)
	return out, err
}

// Attach opens a real-time raw VT byte stream on a framed connection.
func (c *Client) Attach(ctx context.Context, p AttachParams) (*AttachStream, AttachResult, error) {
	if !c.framed.Load() {
		return nil, AttachResult{}, errors.New("terminal.attach requires HelloFramed first")
	}
	var res AttachResult
	if err := c.Call(ctx, "terminal.attach", p, &res); err != nil {
		return nil, AttachResult{}, err
	}
	stream := newAttachStream(c, res.Channel)
	// The early frames go in under c.mu so no later frame overtakes them. A CLOSE among them ends
	// the stream, and ending a stream takes c.mu: that happens after the unlock, and the stream is
	// never registered. A link that ended since the reply closes the stream the same way.
	ended := false
	c.mu.Lock()
	early := c.earlyFrames[res.Channel]
	delete(c.earlyFrames, res.Channel)
	delete(c.earlySince, res.Channel)
	for _, f := range early {
		if f.kind == FrameClose {
			ended = true
			break
		}
		stream.deliver(f.kind, f.body)
	}
	var linkErr error
	select {
	case <-c.closed:
		ended, linkErr = true, c.err
	default:
	}
	if !ended {
		c.streams[res.Channel] = stream
	}
	c.mu.Unlock()
	if ended {
		stream.closeLocal(linkErr)
	}
	return stream, res, nil
}

// Send pastes text and presses Enter, as a person would.
func (c *Client) Send(ctx context.Context, addr, text string) (SendResult, error) {
	var out SendResult
	err := c.Call(ctx, "terminal.send", map[string]any{"terminal": addr, "text": text}, &out)
	return out, err
}

// SendForced sends text + Enter even when the terminal reports blocked (for answering TUI
// "Other" / "tell Claude what to do differently" dialogs). Falls back to a short-lived
// framed Attach bracketed-paste write preserving Cols/Rows if an older core rejects force.
func (c *Client) SendForced(ctx context.Context, addr, text string) (SendResult, error) {
	var out SendResult
	err := c.Call(ctx, "terminal.send", map[string]any{"terminal": addr, "text": text, "force": true}, &out)
	if err == nil {
		return out, nil
	}
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || (rpcErr.Kind() != "blocked" && rpcErr.Kind() != "invalid_params") {
		return SendResult{}, err
	}
	if !c.framed.Load() || strings.ContainsAny(text, "\x1b\x00") {
		return SendResult{}, err
	}
	term, gerr := c.Get(ctx, addr)
	if gerr != nil || term.Cols <= 0 || term.Rows <= 0 {
		return SendResult{}, err
	}
	stream, res, aerr := c.Attach(ctx, AttachParams{Terminal: addr, Resumed: true, Cols: term.Cols, Rows: term.Rows})
	if aerr != nil {
		return SendResult{}, err
	}
	defer stream.Close()
	payload := []byte("\x1b[200~" + text + "\x1b[201~\r")
	if res.AutomaticInput {
		if werr := c.writeFrame(stream.Channel(), FrameAutomaticInput, payload); werr != nil {
			return SendResult{}, werr
		}
		return SendResult{}, nil
	}
	if _, werr := stream.Write(payload); werr != nil {
		return SendResult{}, werr
	}
	return SendResult{}, nil
}

// Keys presses keys by name: enter, esc, up, ctrl+c.
func (c *Client) Keys(ctx context.Context, addr string, keys ...string) (KeysResult, error) {
	var out KeysResult
	err := c.Call(ctx, "terminal.keys", map[string]any{"terminal": addr, "keys": keys}, &out)
	return out, err
}

// Interrupt presses the stop key and reports what happened.
func (c *Client) Interrupt(ctx context.Context, addr string) error {
	var out map[string]any
	return c.Call(ctx, "terminal.interrupt", map[string]any{"terminal": addr}, &out)
}

// Wait blocks until the program stops working, or the timeout is a check-in.
func (c *Client) Wait(ctx context.Context, addr string, timeoutMS int) (WaitResult, error) {
	var out WaitResult
	params := map[string]any{"terminal": addr}
	if timeoutMS > 0 {
		params["timeout"] = timeoutMS
	}
	err := c.Call(ctx, "terminal.wait", params, &out)
	return out, err
}

// Subscribe asks for the snapshot and then every fact change, registering the
// returned framed event channel automatically when present.
func (c *Client) Subscribe(ctx context.Context) (SubscribeResult, error) {
	var out SubscribeResult
	err := c.Call(ctx, "events.subscribe", map[string]any{}, &out)
	if err == nil && out.Channel != nil {
		ch := *out.Channel
		frames := make(chan queuedFrame, 64)
		c.mu.Lock()
		early := c.earlyFrames[ch]
		delete(c.earlyFrames, ch)
		delete(c.earlySince, ch)
		c.eventChans[ch] = frames
		c.mu.Unlock()
		go c.readEvents(ch, early, frames)
	}
	return out, err
}

// PutFile uploads bytes beside a live terminal using 64 KiB chunked RPCs when framed,
// or single-shot terminal.put on unframed links, returning the remote absolute path.
func (c *Client) PutFile(ctx context.Context, addr, name string, data []byte) (PutResult, error) {
	// put_begin is core-local. terminal.put routes machine/tN to the owner.
	on, _ := SplitMachineAddr(addr)
	if !c.framed.Load() || on != "" {
		var out PutResult
		err := c.Call(ctx, "terminal.put", map[string]any{
			"terminal": addr,
			"name":     name,
			"data":     base64.StdEncoding.EncodeToString(data),
		}, &out)
		return out, err
	}

	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return PutResult{}, err
	}
	transfer := hex.EncodeToString(rnd[:])

	var beginOut struct {
		Transfer string `json:"transfer"`
	}
	if err := c.Call(ctx, "terminal.put_begin", map[string]any{
		"terminal": addr,
		"name":     name,
		"bytes":    len(data),
		"transfer": transfer,
	}, &beginOut); err != nil {
		return PutResult{}, err
	}
	if beginOut.Transfer != "" {
		transfer = beginOut.Transfer
	}

	const chunkSize = 64 * 1024
	for offset := 0; offset < len(data); offset += chunkSize {
		end := offset + chunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := c.Call(ctx, "terminal.put_chunk", map[string]any{
			"transfer": transfer,
			"offset":   offset,
			"data":     base64.StdEncoding.EncodeToString(data[offset:end]),
		}, nil); err != nil {
			abortCtx, abortCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = c.Call(abortCtx, "terminal.put_abort", map[string]any{"transfer": transfer}, nil)
			abortCancel()
			return PutResult{}, err
		}
	}

	var res PutResult
	if err := c.Call(ctx, "terminal.put_finish", map[string]any{"transfer": transfer}, &res); err != nil {
		return PutResult{}, err
	}
	return res, nil
}

// Ping reports whether the core answers within d (an RPCError still proves the link is alive).
func (c *Client) Ping(d time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var out map[string]any
	err := c.Call(ctx, "server.status", nil, &out)
	if err == nil {
		return true
	}
	var re *RPCError
	return errors.As(err, &re)
}
