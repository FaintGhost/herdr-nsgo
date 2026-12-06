package main

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"
)

// Enter uses the agent's normal send RPC. Only alternate submit keys need a PTY write.
type chatSubmitMode string

const (
	chatNormal chatSubmitMode = ""
	chatSteer  chatSubmitMode = "插队"
	chatQueue  chatSubmitMode = "排队"
)

func defaultSubmitMode(kind string) chatSubmitMode {
	switch kind {
	case "claude":
		return chatQueue
	case "pi", "codex":
		return chatSteer
	}
	return chatNormal
}

// supportsModelEffortPicker reports whether a harness supports the Chat composer model & effort selector chips.
func supportsModelEffortPicker(kind string) bool {
	switch kind {
	case "claude", "codex", "pi", "omp", "antigravity":
		return true
	}
	return false
}

// agentSelectorCommand opens the agent-owned picker, which knows the account's models and limits.
func agentSelectorCommand(kind string, effort bool) string {
	switch kind {
	case "pi", "omp":
		if effort {
			return "/thinking"
		}
	case "claude", "antigravity":
		if effort {
			return "/effort"
		}
	case "codex": // Model selection leads into reasoning effort selection.
	default:
		return ""
	}
	return "/model"
}

func alternateSubmitKey(kind string, mode chatSubmitMode) string {
	switch {
	case kind == "pi" && mode == chatQueue:
		return "\x1b\r"
	case kind == "codex" && mode == chatQueue:
		return "\t"
	case kind == "claude" && mode == chatSteer:
		return "\x18\x13" // chat:sendNow, Ctrl+X Ctrl+S
	}
	return ""
}

func (c *Client) submitChat(ctx context.Context, addr, text, kind string, mode chatSubmitMode) error {
	key := alternateSubmitKey(kind, mode)
	if key == "" {
		_, err := c.Send(ctx, addr, text)
		return err
	}
	if strings.ContainsAny(text, "\x1b\x00") {
		return errors.New("消息包含终端控制字符，无法提交")
	}
	terminal, err := c.chatTerminal(ctx, addr, kind)
	if err != nil {
		return err
	}
	if kind == "codex" && mode == chatQueue && terminal.StateWord() != "working" {
		switch terminal.StateWord() {
		case "idle", "done":
			_, err := c.Send(ctx, addr, text)
			return err
		default:
			return errors.New("Codex 尚未报告工作状态，无法确认是否可以排队；草稿已保留。")
		}
	}
	// Observe attachments discard input. Reuse the current dimensions for this short-lived writer.
	stream, res, err := c.Attach(ctx, AttachParams{Terminal: addr, Resumed: true, Cols: terminal.Cols, Rows: terminal.Rows})
	if err != nil {
		return err
	}
	defer stream.Close()
	if DetectHarnessKind(res.Terminal) != kind || res.Terminal.NeedsYou() || res.Terminal.Finished() {
		return errors.New("当前终端不接受此发送方式，请查看会话状态")
	}
	if kind == "codex" && res.Terminal.StateWord() != "working" {
		return errors.New("Codex 工作状态已变化，草稿已保留。")
	}
	// One bracketed paste and one submit gesture, without resizing the desktop terminal.
	return c.typeInto(stream, res, "\x1b[200~"+text+"\x1b[201~"+key)
}

// chatTerminal fetches addr and refuses a terminal that cannot take a typed message for kind.
func (c *Client) chatTerminal(ctx context.Context, addr, kind string) (Terminal, error) {
	terminal, err := c.Get(ctx, addr)
	if err != nil {
		return Terminal{}, err
	}
	if terminal.Cols <= 0 || terminal.Rows <= 0 {
		return terminal, errors.New("尚未取得终端尺寸，请稍后再试")
	}
	if terminal.NeedsYou() || terminal.Finished() || DetectHarnessKind(terminal) != kind {
		return terminal, errors.New("当前终端不接受此发送方式，请查看会话状态")
	}
	return terminal, nil
}

// typeInto writes p to an attached terminal as input, as automatic input when the core marks it so.
func (c *Client) typeInto(stream *AttachStream, res AttachResult, p string) error {
	if res.AutomaticInput {
		return c.writeFrame(stream.Channel(), FrameAutomaticInput, []byte(p))
	}
	_, err := stream.Write([]byte(p))
	return err
}

// nativeImageWait bounds how long submitChatImage waits for the TUI to show a pasted image as an attachment.
var nativeImageWait = 2 * time.Second

// nativeImageMarker is what a harness's prompt shows once a pasted image path became an attachment, or ""
// when the harness takes images as a path in the message text (Pi's own image paste inserts a path).
func nativeImageMarker(kind string) string {
	switch kind {
	case "claude", "codex":
		return "[Image #"
	case "antigravity":
		return "media attached"
	}
	return ""
}

// submitChatImage pastes imagePath on its own so the harness attaches the image natively, waits for the
// attachment to show, then pastes text and submits. It reports whether the attachment showed; when it did
// not, the path stays in the message as text, which the agent can still read.
func (c *Client) submitChatImage(ctx context.Context, addr, imagePath, text, kind string, mode chatSubmitMode) (bool, error) {
	marker := nativeImageMarker(kind)
	if marker == "" {
		return false, errors.New("这个 Agent 不支持原生图片附件")
	}
	if strings.ContainsAny(imagePath+text, "\x1b\x00") {
		return false, errors.New("消息包含终端控制字符，无法提交")
	}
	terminal, err := c.chatTerminal(ctx, addr, kind)
	if err != nil {
		return false, err
	}
	submit := alternateSubmitKey(kind, mode)
	if submit == "" || (kind == "codex" && mode == chatQueue && terminal.StateWord() != "working") {
		submit = "\r"
	}
	before := 0
	if r, err := c.Read(ctx, addr, 0); err == nil {
		before = strings.Count(r.Text, marker)
	}
	stream, res, err := c.Attach(ctx, AttachParams{Terminal: addr, Resumed: true, Cols: terminal.Cols, Rows: terminal.Rows})
	if err != nil {
		return false, err
	}
	defer stream.Close()
	if err := c.typeInto(stream, res, "\x1b[200~"+imagePath+"\x1b[201~"); err != nil {
		return false, err
	}
	native, visible := false, false
	name := path.Base(imagePath)
	for deadline := time.Now().Add(nativeImageWait); time.Now().Before(deadline) && !native; {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if r, err := c.Read(ctx, addr, 0); err == nil {
			native = strings.Count(r.Text, marker) > before
			visible = strings.Contains(r.Text, name)
		}
	}
	if !native && !visible {
		// The paste went somewhere else, such as a dialog the agent opened; Enter would answer it.
		return false, errors.New("Agent 没有接收这张图片（可能弹出了对话框），未提交；请在终端里处理后重发")
	}
	if text != "" && !native {
		text = "\n" + text // keep the words apart from the path left as text
	}
	tail := submit
	if text != "" {
		tail = "\x1b[200~" + text + "\x1b[201~" + submit
	}
	return native, c.typeInto(stream, res, tail)
}

// steerQueuedChat interrupts the currently running turn cleanly with Esc and nudges Enter
// so a previously queued message begins executing immediately without duplicating prompt text.
func (c *Client) steerQueuedChat(ctx context.Context, addr string) error {
	if _, err := c.Keys(ctx, addr, "esc"); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(250 * time.Millisecond):
	}
	_, err := c.Keys(ctx, addr, "enter")
	return err
}

type pendingChatReply struct {
	id, userID, phase string
	since             time.Time
}

func (c *ChatSessionController) confirmSubmission(id string, mode chatSubmitMode) {
	c.mu.Lock()
	changed := c.pendingReply.id == id && c.pendingReply.phase == "正在发送"
	if changed {
		switch mode {
		case chatQueue:
			c.pendingReply.phase = "已发送，等待处理"
		case chatSteer:
			c.pendingReply.phase = "已发送，正在插队"
		default:
			c.pendingReply.phase = "已提交，等待回复"
		}
	}
	c.mu.Unlock()
	if changed {
		c.bumpRev(false)
	}
}

// CanSteerItem reports whether a sent user message is still waiting in queue and can be promoted to steer now.
func (c *ChatSessionController) CanSteerItem(id string) bool {
	if c == nil || id == "" {
		return false
	}
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pendingReply.id == "" || (c.pendingReply.id != id && c.pendingReply.userID != id) {
		return false
	}
	for _, opt := range c.optimistic {
		if opt.id == id {
			return opt.mode == string(chatQueue)
		}
	}
	return c.deliveryModes[id] == string(chatQueue)
}

// MarkSteered updates a waiting message locally to steered state once the user taps "插队".
func (c *ChatSessionController) MarkSteered(id string) {
	if c == nil || id == "" {
		return
	}
	c.mu.Lock()
	changed := false
	for i := range c.optimistic {
		if c.optimistic[i].id == id && c.optimistic[i].mode != string(chatSteer) {
			c.optimistic[i].mode = string(chatSteer)
			changed = true
		}
	}
	if c.deliveryModes == nil {
		c.deliveryModes = make(map[string]string)
	}
	if c.deliveryModes[id] != string(chatSteer) {
		c.deliveryModes[id] = string(chatSteer)
		changed = true
	}
	if c.pendingReply.id == id || c.pendingReply.userID == id {
		c.pendingReply.phase = "已插队，等待回复"
		changed = true
	}
	if changed {
		c.rebuildMergedLocked()
	}
	c.mu.Unlock()
	if changed {
		c.bumpRev(false)
	}
}

func (c *ChatSessionController) activity(t Terminal) string {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	phase := c.pendingReply.phase
	c.mu.Unlock()
	if phase == "正在发送" {
		return activityLabel(phase)
	}
	if t.NeedsYou() || t.Finished() {
		return ""
	}
	if phase == "正在思考" || phase == "正在使用工具" {
		return activityLabel(phase)
	}
	if t.StateWord() == "working" {
		c.mu.Lock()
		screen := c.activityScreen
		c.mu.Unlock()
		if screen != nil && DetectHarnessKind(t) == "claude" {
			msg := ""
			if t.Status != nil {
				msg = t.Status.Msg
			}
			if line := claudeSpinnerActivity(screen(), msg); line != "" {
				return line
			}
		}
		if t.Status != nil && t.Status.Msg != "" {
			return firstLine(t.Status, t)
		}
		return "回复中"
	}
	return activityLabel(phase)
}

// activityLabel is how the activity line shows a reply phase: a word or two. The phases themselves
// stay as they are, since the controller compares them.
func activityLabel(phase string) string {
	switch phase {
	case "正在发送":
		return "发送中"
	case "已发送，等待处理", "已提交，等待回复", "Agent 已收到，等待回复":
		return "已送达"
	case "已发送，正在插队", "已插队，等待回复":
		return "已插队"
	case "正在思考":
		return "思考中"
	case "正在使用工具":
		return "使用工具"
	}
	return phase
}

// claimEntrance reports whether the message id has yet to play its arrival, and marks it played, so
// a bubble animates once however often the list re-mounts it.
func (c *ChatSessionController) claimEntrance(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entered == nil {
		c.entered = map[string]bool{}
	}
	if c.entered[id] {
		return false
	}
	c.entered[id] = true
	return true
}
