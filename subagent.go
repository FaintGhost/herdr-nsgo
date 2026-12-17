package main

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// Claude Code names a subagent with a short id ("aba283092586a04de") and keeps its transcript beside
// the session's: <session>/subagents/agent-<id>.jsonl. An id of any other shape never reaches a path.
var reSubagentID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func subagentTranscriptPath(session, id string) string {
	if !strings.HasSuffix(session, ".jsonl") || !reSubagentID.MatchString(id) {
		return ""
	}
	return strings.TrimSuffix(session, ".jsonl") + "/subagents/agent-" + id + ".jsonl"
}

// subagentProbe is what the chat knows of one subagent's transcript file.
type subagentProbe struct {
	exists  bool
	pending bool
	at      time.Time
}

// subagentReprobe is how long a subagent without a transcript waits before the chat looks again: a
// record can show before Claude Code writes the file, and a background shell never has one.
const subagentReprobe = 5 * time.Second

// SubagentTranscript is where the Claude Code subagent id of this chat's session keeps its transcript.
func (c *ChatSessionController) SubagentTranscript(id string) (path, on string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.format != FormatClaude {
		return "", "", false
	}
	path = subagentTranscriptPath(c.resolvedPath, id)
	return path, c.onMachine, path != ""
}

// HasSubagentTranscript reports whether subagent id has a transcript the chat can open. Until the
// machine has answered it is false: the first ask looks in the background, and the answer refreshes
// the chat.
func (c *ChatSessionController) HasSubagentTranscript(id string) bool {
	path, on, ok := c.SubagentTranscript(id)
	if !ok || c.backend == nil {
		return false
	}
	c.mu.Lock()
	p := c.subagentFiles[path]
	if p.exists || p.pending || c.closed || !p.at.IsZero() && time.Since(p.at) < subagentReprobe {
		c.mu.Unlock()
		return p.exists
	}
	if c.subagentFiles == nil {
		c.subagentFiles = make(map[string]subagentProbe)
	}
	c.subagentFiles[path] = subagentProbe{pending: true}
	parent := c.loopCtx
	c.mu.Unlock()
	if parent == nil {
		parent = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(parent, 15*time.Second)
		defer cancel()
		_, exists, _ := c.resolver.probeFileLines(ctx, c.backend, c.currentKey().InstanceID, on, path)
		c.mu.Lock()
		c.subagentFiles[path] = subagentProbe{exists: exists, at: time.Now()}
		c.mu.Unlock()
		if exists {
			c.bumpRev(false)
		}
	}()
	return false
}

// SetSubagentOpener lets the chat open a subagent's transcript, from a pill of a subagent at work or
// from the Agent call that started it.
func (c *ChatSessionController) SetSubagentOpener(fn func(id, title string)) {
	c.mu.Lock()
	c.openSubagent = fn
	c.mu.Unlock()
}

// subagentOpener opens subagent id under title when its transcript can be opened, else it is nil. It
// reads the chat's revision, so a view asking it follows the machine's answer.
func (c *ChatSessionController) subagentOpener(id, title string) func() {
	if c.rev != nil {
		_ = c.rev.Get()
	}
	c.mu.Lock()
	open := c.openSubagent
	c.mu.Unlock()
	if open == nil || id == "" || !c.HasSubagentTranscript(id) {
		return nil
	}
	return func() { open(id, title) }
}

// NewSubagentChatController reads one subagent's transcript, read-only, for the chat of key. It stays
// on path: it never looks for the pane's session again, keeps no snapshot under key (that is the
// parent's) and shows no terminal text.
func NewSubagentChatController(cx *core.Scope, key TermKey, backend TranscriptBackend, path, on string) *ChatSessionController {
	c := NewChatSessionController(cx, key, backend, nil, nil)
	c.pinned = true
	c.resolvedPath, c.format, c.onMachine = path, FormatClaude, on
	return c
}

// subagentChat is a subagent's chat open over its session's.
type subagentChat struct {
	ctrl  *ChatSessionController
	id    string
	title string
}

// openSubagent opens the chat of subagent id of the open session over the session's own. While the
// subagent works it can be messaged; otherwise the chat is read-only.
func (u *uiController) openSubagent(id, title string) {
	parent := u.activeChat.Get()
	if parent == nil {
		return
	}
	path, on, ok := parent.SubagentTranscript(id)
	if !ok {
		return
	}
	u.closeSubagent()
	c := NewSubagentChatController(u.app.cx, parent.Key(), u.app.TranscriptBackend(), path, on)
	c.StartLoop()
	u.subagentChat.Set(&subagentChat{ctrl: c, id: id, title: nonEmpty(title, tr().SessionSubagent())})
}

func (u *uiController) closeSubagent() {
	if s := u.subagentChat.Get(); s != nil {
		s.ctrl.Close()
		u.subagentChat.Set(nil)
	}
}
