package main

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// The mode is the user’s intent. Only a transcript echo confirms delivery.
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
	case kind == "codex" && mode == chatQueue:
		return "\t"
	case kind == "claude" && mode == chatSteer:
		return "\x18\x13" // chat:sendNow, Ctrl+X Ctrl+S
	}
	return ""
}

func submitChat(ctx context.Context, c *hc.Client, addr, text, kind string, mode chatSubmitMode) error {
	key := alternateSubmitKey(kind, mode)
	piBusy := kind == "pi" && (mode == chatQueue || mode == chatSteer)
	if !piBusy && key == "" {
		_, err := c.Send(ctx, addr, text)
		if err != nil && stillStarting(err) {
			return sendWhileStarting(ctx, c, addr, text, err)
		}
		return err
	}
	if strings.ContainsAny(text, "\x1b\x00") {
		return errors.New(tr().AgentErrControlChars())
	}
	terminal, err := chatTerminal(ctx, c, addr, kind)
	if err != nil {
		return err
	}
	if kind == "codex" && mode == chatQueue && terminal.StateWord() != "working" {
		switch terminal.StateWord() {
		case "idle", "done":
			_, err := c.Send(ctx, addr, text)
			return err
		default:
			return errors.New(tr().AgentErrCodexNoState())
		}
	}
	// Observe attachments discard input. Reuse the current dimensions for this short-lived writer.
	stream, res, err := c.Attach(ctx, hc.AttachParams{Terminal: addr, Resumed: true, Cols: terminal.Cols, Rows: terminal.Rows})
	if err != nil {
		return err
	}
	defer stream.Close()
	if DetectHarnessKind(res.Terminal) != kind || res.Terminal.NeedsYou() || res.Terminal.Finished() {
		return errors.New(tr().AgentErrSendModeRefused())
	}
	if kind == "codex" && res.Terminal.StateWord() != "working" {
		return errors.New(tr().AgentErrCodexStateChanged())
	}
	if !piBusy {
		return typeInto(c, stream, res, "\x1b[200~"+text+"\x1b[201~"+key)
	}
	// Let hc encode the key in the active keyboard protocol. ESC CR is a newline
	// in Pi's enhanced keyboard mode, leaving the whole message in the editor.
	if res.Terminal.StateWord() == "working" {
		screen, err := c.Read(ctx, addr, 0)
		if err != nil {
			return err
		}
		if _, draft, ok := piEditor(screen.Text); !ok || draft != "" {
			return errors.New(tr().AgentErrPiEditorNotEmpty())
		}
	}
	if err := typeInto(c, stream, res, "\x1b[200~"+text+"\x1b[201~"); err != nil {
		return err
	}
	key = "enter"
	if mode == chatQueue && res.Terminal.StateWord() != "idle" && res.Terminal.StateWord() != "done" {
		key = "alt+enter"
	}
	_, err = c.Keys(ctx, addr, key)
	return err
}

// chatTerminal fetches addr and refuses a terminal that cannot take a typed message for kind.
func chatTerminal(ctx context.Context, c *hc.Client, addr, kind string) (hc.Terminal, error) {
	terminal, err := c.Get(ctx, addr)
	if err != nil {
		return hc.Terminal{}, err
	}
	if terminal.Cols <= 0 || terminal.Rows <= 0 {
		return terminal, errors.New(tr().AgentErrNoTerminalSize())
	}
	if terminal.NeedsYou() || terminal.Finished() || DetectHarnessKind(terminal) != kind {
		return terminal, errors.New(tr().AgentErrSendModeRefused())
	}
	return terminal, nil
}

// typeInto writes p to an attached terminal as input, as automatic input when the core marks it so.
func typeInto(c *hc.Client, stream *hc.AttachStream, res hc.AttachResult, p string) error {
	if res.AutomaticInput {
		return c.WriteFrame(stream.Channel(), hc.FrameAutomaticInput, []byte(p))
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

func imageInputReady(t hc.Terminal) bool {
	switch t.StateWord() {
	case "idle", "done", "working":
		return true
	}
	return false
}

func sameImageTarget(before, now hc.Terminal, kind string) bool {
	return !now.NeedsYou() && !now.Finished() && DetectHarnessKind(now) == kind &&
		now.CreatedMS == before.CreatedMS && now.Turn == before.Turn && (kind != "codex" || imageInputReady(now))
}

// submitChatImage pastes imagePath on its own so the harness attaches the image natively, waits for the
// attachment to show, then pastes text and submits. It reports whether the attachment showed; when it did
// not, the path stays in the message as text, which the agent can still read.
func submitChatImage(ctx context.Context, c *hc.Client, addr, imagePath, text, kind string, mode chatSubmitMode) (bool, error) {
	return submitChatImages(ctx, c, addr, []string{imagePath}, text, kind, mode)
}

// Paste one path at a time into the same editor. A multi-image send requires
// evidence for each attachment before the one and only submit key.
func submitChatImages(ctx context.Context, c *hc.Client, addr string, paths []string, text, kind string, mode chatSubmitMode) (bool, error) {
	marker := nativeImageMarker(kind)
	if marker == "" || len(paths) == 0 {
		return false, errors.New(tr().AgentErrNoNativeImages())
	}
	for _, p := range paths {
		if p == "" || strings.ContainsAny(p, "\x1b\x00\r\n") {
			return false, errors.New(tr().AgentErrBadAttachmentPath())
		}
	}
	if strings.ContainsAny(text, "\x1b\x00") {
		return false, errors.New(tr().AgentErrControlChars())
	}
	terminal, err := chatTerminal(ctx, c, addr, kind)
	if err != nil {
		return false, err
	}
	// Codex paints an editor while starting up, before it can accept images.
	if kind == "codex" && !imageInputReady(terminal) {
		return false, errors.New(tr().AgentErrCodexNotReady())
	}
	screen, err := c.Read(ctx, addr, 0)
	if err != nil {
		return false, err
	}
	before := strings.Count(screen.Text, marker)
	for _, p := range paths {
		if strings.Contains(screen.Text, p) {
			return false, errors.New(tr().AgentErrAttachmentPathOnScreen())
		}
	}
	stream, res, err := c.Attach(ctx, hc.AttachParams{Terminal: addr, Resumed: true, Cols: terminal.Cols, Rows: terminal.Rows})
	if err != nil {
		return false, err
	}
	defer stream.Close()
	if !sameImageTarget(terminal, res.Terminal, kind) {
		return false, errors.New(tr().AgentErrStateChangedNoPaste())
	}
	latest := res.Terminal
	native := false
	for i, imagePath := range paths {
		if err := typeInto(c, stream, res, "\x1b[200~"+imagePath+"\x1b[201~"); err != nil {
			return false, err
		}
		name := path.Base(imagePath)
		alreadyVisible := strings.Contains(screen.Text, name)
		native = false
		visible := false
		for deadline := time.Now().Add(nativeImageWait); time.Now().Before(deadline) && !native; {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			if r, err := c.Read(ctx, addr, 0); err == nil {
				native = strings.Count(r.Text, marker) == before+i+1
				visible = !alreadyVisible && strings.Contains(r.Text, name)
			}
		}
		if !native && (len(paths) > 1 || !visible) {
			return false, errors.New(tr().AgentErrImageUnconfirmed(i + 1))
		}
		latest, err = c.Get(ctx, addr)
		if err != nil || !sameImageTarget(terminal, latest, kind) {
			return false, errors.New(tr().AgentErrPasteUnconfirmed())
		}
	}
	submit := alternateSubmitKey(kind, mode)
	if submit == "" || (kind == "codex" && latest.StateWord() != "working") {
		submit = "\r"
	}
	if text != "" && !native {
		text = "\n" + text // keep the words apart from the path left as text
	}
	tail := submit
	if text != "" {
		tail = "\x1b[200~" + text + "\x1b[201~" + submit
	}
	return native, typeInto(c, stream, res, tail)
}

// piEditor reads the current input and the rows above it, never a previous
// editor left in the scrollback. Refuse ambiguous layouts for queue changes.
func piEditor(screen string) (above, draft string, ok bool) {
	lines := strings.Split(screen, "\n")
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "──") || !strings.HasSuffix(line, "──") {
			if end < 0 && (strings.Contains(line, "[y/n]") || strings.Contains(line, "[Y/n]")) {
				return "", "", false
			}
			continue
		}
		if end < 0 {
			end = i
			continue
		}
		return strings.TrimSpace(strings.Join(lines[:i], "\n")), strings.TrimSpace(strings.Join(lines[i+1:end], "\n")), true
	}
	return "", "", false
}

// Alt+Up restores ALL queued messages, so only a single exact, untruncated
// follow-up in an empty editor can be promoted. Never interrupt the running turn.
func piOnlyFollowUp(screen, text string) bool {
	if text == "" || strings.ContainsAny(text, "\r\n") {
		return false
	}
	above, draft, ok := piEditor(screen)
	if !ok || draft != "" {
		return false
	}
	before, hint, ok := strings.CutLast(above, "\n")
	if !ok {
		return false
	}
	switch strings.TrimSpace(hint) {
	case "↳ Option+Up to edit all queued messages", "↳ Alt+Up to edit all queued messages":
	default:
		return false
	}
	previous, queued, found := strings.CutLast(strings.TrimSpace(before), "\n")
	if !found {
		queued, previous = before, ""
	}
	if strings.TrimSpace(queued) != "Follow-up: "+text {
		return false
	}
	// Ignore transcript text outside the queue, but never merge a second queued entry.
	_, last, found := strings.CutLast(previous, "\n")
	if !found {
		last = previous
	}
	last = strings.TrimSpace(last)
	return !strings.HasPrefix(last, "Steering:") && !strings.HasPrefix(last, "Follow-up:")
}

func steerQueuedChat(ctx context.Context, c *hc.Client, addr, text string) error {
	before, err := chatTerminal(ctx, c, addr, "pi")
	if err != nil {
		return err
	}
	screen, err := c.Read(ctx, addr, 0)
	if err != nil {
		return err
	}
	if before.StateWord() != "working" || !piOnlyFollowUp(screen.Text, text) {
		return errors.New(tr().AgentErrQueuedNotUnique())
	}
	if _, err := c.Keys(ctx, addr, "alt+up"); err != nil {
		return err
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		screen, err = c.Read(ctx, addr, 0)
		if err != nil {
			return err
		}
		above, draft, ok := piEditor(screen.Text)
		if !ok || draft != text || !strings.Contains(above, "Restored 1 queued message to editor") {
			continue
		}
		now, err := chatTerminal(ctx, c, addr, "pi")
		if err != nil {
			return err
		}
		if now.StateWord() != "working" || now.Turn != before.Turn || now.CreatedMS != before.CreatedMS {
			break
		}
		_, err = c.Keys(ctx, addr, "enter")
		return err
	}
	return errors.New(tr().AgentErrSteerUnconfirmed())
}

type pendingChatReply struct {
	id, userID, phase string
	since             time.Time
}

const deliveryCheckDelay = 15 * time.Second

// confirmSubmission records only that the transport accepted input. A newer
// user turn in the transcript is the sole source of a delivery confirmation.
func (c *ChatSessionController) confirmSubmission(id string) {
	c.mu.Lock()
	for i := range c.optimistic {
		if msg := &c.optimistic[i]; msg.id == id && msg.submittedAt.IsZero() {
			msg.submittedAt = time.Now()
			if c.pendingReply.id == id {
				c.pendingReply.phase = "等待确认"
			}
			break
		}
	}
	c.mu.Unlock()
	c.bumpRev(false)
}

func (c *ChatSessionController) pendingDelivery(id string) (optimisticMsg, bool) {
	if c == nil {
		return optimisticMsg{}, false
	}
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, msg := range c.optimistic {
		if msg.id == id && !msg.submittedAt.IsZero() {
			return msg, true
		}
	}
	return optimisticMsg{}, false
}

func (c *ChatSessionController) CanSteerItem(id string) bool {
	msg, ok := c.pendingDelivery(id)
	if !ok || msg.mode != string(chatQueue) || msg.promoting || msg.promotionFailed {
		return false
	}
	c.mu.Lock()
	screen := c.activityScreen
	c.mu.Unlock()
	return screen != nil && piOnlyFollowUp(screen(), msg.text)
}

// Don't switch the badge on tap. A failed promotion may leave text in the editor.
func (c *ChatSessionController) promote(a *App, id string) {
	if !c.CanSteerItem(id) {
		return
	}
	c.mu.Lock()
	var text string
	for i := range c.optimistic {
		if msg := &c.optimistic[i]; msg.id == id && !msg.promoting {
			msg.promoting = true
			text = msg.text
			break
		}
	}
	c.mu.Unlock()
	if text == "" {
		return
	}
	c.bumpRev(false)
	a.SteerQueuedChat(c.Key(), text, func(err error) {
		c.mu.Lock()
		for i := range c.optimistic {
			if msg := &c.optimistic[i]; msg.id == id {
				msg.promoting = false
				if err == nil {
					msg.mode = string(chatSteer)
					msg.submittedAt = time.Now()
					msg.unconfirmed = false
				} else {
					msg.unconfirmed = true
					msg.promotionFailed = true
				}
				break
			}
		}
		c.mu.Unlock()
		if err != nil {
			a.notifyToastWithKind(tr().AgentSteerUnconfirmed(explain(err)), toastWarn)
		}
		c.bumpRev(false)
		c.RefreshAsync()
	})
}

func (c *ChatSessionController) activity(t hc.Terminal) string {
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
		return tr().AgentActivityReplying()
	}
	return activityLabel(phase)
}

// activityLabel is how the activity line shows a reply phase: a word or two. The phases themselves
// stay as they are, since the controller compares them.
func activityLabel(phase string) string {
	switch phase {
	case "正在发送":
		return tr().AgentActivitySending()
	case "Agent 已收到，等待回复":
		return tr().AgentActivityDelivered()
	case "等待确认":
		return "" // the individual bubble owns the unconfirmed state
	case "正在思考":
		return tr().AgentActivityThinking()
	case "正在使用工具":
		return tr().AgentActivityUsingTools()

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

// stillStarting reports hc's refusal to type into a program whose output has not settled since
// it started. hc 0.1.23 holds an agent there for its whole first turn (its spinner never lets the
// output settle), and calls it unavailable, which is not the core going away.
func stillStarting(err error) bool {
	var rpcErr *hc.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Kind() == "unavailable" && strings.Contains(rpcErr.Message, "still starting")
}

// sendWhileStarting sends text to an agent that hc still counts as starting, once the agent
// itself says it is at work: hc's force types past the starting check. A dialog on screen, or
// any state but working, keeps hc's refusal, since force would type into the dialog.
func sendWhileStarting(ctx context.Context, c *hc.Client, addr, text string, refusal error) error {
	term, err := c.Get(ctx, addr)
	if err != nil || term.StateWord() != "working" || term.NeedsYou() || (term.Status != nil && term.Status.Kind != "") {
		return refusal
	}
	_, err = c.SendForced(ctx, addr, text)
	return err
}
