package main

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/herdr/herdr-nsgo/hc"
)

// Claude Code lets the person message a running subagent from its terminal: ↓ opens the agent list
// under the prompt, the arrows pick the subagent, enter shows it, and the prompt then reads
// "Message @<type>…" and sends to that subagent. SendToSubagent does the same over the terminal,
// reading the screen before every key, and goes back to the main view after, so later messages
// from the chat reach the main agent again.
//
// Esc is never pressed: in a running subagent's view it stops the subagent.

// claudeScreen is what SendToSubagent reads off a Claude Code screen: the prompt box between the
// last two rules and the agent list under it.
type claudeScreen struct {
	ok        bool     // a prompt box was found
	viewTitle string   // the title in the prompt's top rule: the viewed subagent's, "" on the main view
	prompt    string   // what the prompt box holds, placeholder included
	manage    bool     // the footer offers "↓ to manage"
	selecting bool     // the agent list has the keys ("↑/↓ to select", "enter to view")
	rows      []string // the agent list's rows, main first, without their selection mark
	selected  int      // the selected row, or -1
}

func isRuleLine(s string) bool {
	t := strings.TrimSpace(s)
	return strings.HasPrefix(t, "──") && strings.HasSuffix(t, "─")
}

func parseClaudeScreen(screen string) claudeScreen {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	var rules []int
	for i, l := range lines {
		if isRuleLine(l) {
			rules = append(rules, i)
		}
	}
	var s claudeScreen
	s.selected = -1
	if len(rules) < 2 {
		return s
	}
	top, bottom := rules[len(rules)-2], rules[len(rules)-1]
	if bottom-top < 2 {
		return s
	}
	s.ok = true
	s.viewTitle = strings.TrimSpace(strings.Trim(strings.TrimSpace(lines[top]), "─"))
	var prompt []string
	for _, l := range lines[top+1 : bottom] {
		l = strings.TrimSpace(l)
		l = strings.TrimSpace(strings.TrimPrefix(l, "❯"))
		if l != "" {
			prompt = append(prompt, l)
		}
	}
	s.prompt = strings.Join(prompt, "\n")
	for _, l := range lines[bottom+1:] {
		t := strings.TrimSpace(l)
		switch {
		case strings.Contains(t, "↓ to manage"):
			s.manage = true
		case strings.Contains(t, "↑/↓ to select"), strings.Contains(t, "enter to view"):
			s.selecting = true
		}
		mark := strings.HasPrefix(t, "❯")
		row := strings.TrimSpace(strings.TrimPrefix(t, "❯"))
		if strings.HasPrefix(row, "●") || strings.HasPrefix(row, "◯") {
			if mark {
				s.selected = len(s.rows)
			}
			s.rows = append(s.rows, strings.TrimSpace(strings.TrimLeft(row, "●◯")))
		}
	}
	return s
}

// viewing reports whether the screen shows the view of a subagent, whose prompt sends to it.
func (s claudeScreen) viewing() bool {
	return s.viewTitle != "" && strings.HasPrefix(s.prompt, "Message @")
}

// titleMatches reports whether text, a row of the agent list or the view's rule, names title: whole,
// or cut short with an ellipsis after at least a dozen of its characters.
func titleMatches(text, title string) bool {
	title = strings.Join(strings.Fields(title), " ")
	text = strings.Join(strings.Fields(text), " ")
	if title == "" {
		return false
	}
	if strings.Contains(text, title) {
		return true
	}
	cut := strings.Index(text, "…")
	if cut < 0 {
		return false
	}
	pre := strings.TrimSpace(text[:cut])
	need := min(12, utf8.RuneCountInString(title))
	for i := range pre {
		tail := pre[i:]
		if utf8.RuneCountInString(tail) < need {
			break
		}
		if strings.HasPrefix(title, tail) {
			return true
		}
	}
	return false
}

// subagentRow is the one row of the agent list (past main) that names title, or -1 when none or
// several do.
func (s claudeScreen) subagentRow(title string) int {
	found := -1
	for i, r := range s.rows {
		if i == 0 || !titleMatches(r, title) {
			continue
		}
		if found >= 0 {
			return -1
		}
		found = i
	}
	return found
}

// subagentDriver drives one terminal's Claude Code; settle is how long it waits for a redraw.
type subagentDriver struct {
	pt     PromptTransport
	addr   string
	settle time.Duration
}

func (d subagentDriver) read(ctx context.Context) (claudeScreen, error) {
	rr, err := d.pt.Read(ctx, d.addr, 0)
	if err != nil {
		return claudeScreen{}, err
	}
	return parseClaudeScreen(rr.Text), nil
}

// await reads the screen until ok holds, for up to two seconds.
func (d subagentDriver) await(ctx context.Context, ok func(claudeScreen) bool) (claudeScreen, bool, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		s, err := d.read(ctx)
		if err != nil {
			return s, false, err
		}
		if ok(s) {
			return s, true, nil
		}
		if time.Now().After(deadline) {
			return s, false, nil
		}
		select {
		case <-ctx.Done():
			return s, false, ctx.Err()
		case <-time.After(d.settle):
		}
	}
}

func (d subagentDriver) keys(ctx context.Context, keys ...string) error {
	_, err := d.pt.Keys(ctx, d.addr, keys...)
	return err
}

// pick opens the agent list and moves its selection to row want, then shows that row.
func (d subagentDriver) pick(ctx context.Context, want func(claudeScreen) int) (claudeScreen, error) {
	s, err := d.read(ctx)
	if err != nil {
		return s, err
	}
	if !s.selecting {
		if !s.manage {
			return s, errors.New(tr().AgentErrSubagentNotListed())
		}
		if err := d.keys(ctx, "down"); err != nil {
			return s, err
		}
		var ok bool
		if s, ok, err = d.await(ctx, func(s claudeScreen) bool { return s.selecting && s.selected >= 0 }); err != nil || !ok {
			return s, errors.Join(err, errors.New(tr().AgentErrSubagentPanel()))
		}
	}
	target := want(s)
	if target < 0 {
		return s, errors.New(tr().AgentErrSubagentNotListed())
	}
	var moves []string
	for i := s.selected; i < target; i++ {
		moves = append(moves, "down")
	}
	for i := s.selected; i > target; i-- {
		moves = append(moves, "up")
	}
	if len(moves) > 0 {
		if err := d.keys(ctx, moves...); err != nil {
			return s, err
		}
		var ok bool
		if s, ok, err = d.await(ctx, func(s claudeScreen) bool { return s.selecting && s.selected == target }); err != nil || !ok {
			return s, errors.Join(err, errors.New(tr().AgentErrSubagentPanel()))
		}
	}
	if err := d.keys(ctx, "enter"); err != nil {
		return s, err
	}
	return s, nil
}

// backToMain shows the main agent again, through the agent list's first row.
func (d subagentDriver) backToMain(ctx context.Context) error {
	if _, err := d.pick(ctx, func(claudeScreen) int { return 0 }); err != nil {
		return err
	}
	s, ok, err := d.await(ctx, func(s claudeScreen) bool { return s.ok && !s.viewing() && !s.selecting })
	if err != nil || ok {
		return err
	}
	// Still in the list, on main: up leaves it. Up anywhere else would bring back an old prompt, so
	// it goes only while the list shows main selected.
	if s.ok && !s.viewing() && s.selecting && s.selected == 0 {
		if err := d.keys(ctx, "up"); err != nil {
			return err
		}
		if _, ok, err = d.await(ctx, func(s claudeScreen) bool { return s.ok && !s.viewing() && !s.selecting }); err != nil || ok {
			return err
		}
	}
	return errors.New(tr().AgentErrSubagentPanel())
}

// SendToSubagent sends text to the running subagent titled title in the Claude Code at addr.
func SendToSubagent(ctx context.Context, pt PromptTransport, addr, title, text string) error {
	return subagentDriver{pt: pt, addr: addr, settle: 120 * time.Millisecond}.send(ctx, title, text)
}

func (d subagentDriver) send(ctx context.Context, title, text string) (err error) {
	if d.pt == nil {
		return errors.New(tr().AgentErrNotConnected())
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if strings.ContainsAny(text, "\x1b\x00") {
		return errors.New(tr().AgentErrControlChars())
	}
	term, err := d.pt.Get(ctx, d.addr)
	if err != nil {
		return err
	}
	if term.Finished() {
		return errors.New(tr().AgentErrSessionEnded())
	}
	if term.StateWord() == "blocked" {
		return errors.New(tr().AgentErrTerminalDialog())
	}
	s, err := d.read(ctx)
	if err != nil {
		return err
	}
	if !s.ok {
		return errors.New(tr().AgentErrSubagentPanel())
	}
	if !s.viewing() && s.prompt != "" {
		return errors.New(tr().AgentErrTerminalDraft())
	}
	startedOnMain := !s.viewing()
	if !(s.viewing() && titleMatches(s.viewTitle, title)) {
		if s.viewing() && s.prompt != "" && !strings.HasPrefix(s.prompt, "Message @") {
			return errors.New(tr().AgentErrTerminalDraft())
		}
		if _, err := d.pick(ctx, func(s claudeScreen) int { return s.subagentRow(title) }); err != nil {
			if startedOnMain {
				_ = d.backToMain(ctx)
			}
			return err
		}
	}
	// Only once the screen shows this subagent's view does any text go out.
	s, ok, err := d.await(ctx, func(s claudeScreen) bool { return s.viewing() && titleMatches(s.viewTitle, title) })
	if err != nil || !ok {
		_ = d.backToMain(ctx)
		return errors.Join(err, errors.New(tr().AgentErrSubagentPanel()))
	}
	if _, err := d.pt.SendForced(ctx, d.addr, text); err != nil {
		_ = d.backToMain(ctx)
		return err
	}
	// The sent text leaves the prompt before the view can be left.
	if _, _, err := d.await(ctx, func(s claudeScreen) bool { return strings.HasPrefix(s.prompt, "Message @") }); err != nil {
		return err
	}
	return d.backToMain(ctx)
}

// subagentRunning reports whether core lists subagent id of t as working, and the title it gives
// it: only then does Claude Code keep it in the agent list, where it can be messaged.
func subagentRunning(t hc.Terminal, id string) (title string, ok bool) {
	r, found := t.Records[id]
	if !found || r.State != "working" {
		return "", false
	}
	return strings.TrimSpace(r.Title), true
}

// SendToSubagent sends text to the subagent titled title in the Claude Code of key, off the UI
// thread, and calls done on it with the outcome.
func (a *App) SendToSubagent(key TermKey, title, text string, done func(error)) {
	c, addr, _ := a.ResolveTransport(key)
	if c == nil {
		err := errors.New(tr().AppInstanceNotConnected())
		a.notifyToastWithKind(err.Error(), toastError)
		done(err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := SendToSubagent(ctx, c, addr, title, text)
		if err != nil {
			a.notifyToastWithKind(explain(err), toastError)
		} else {
			a.notifyToastWithKind(tr().SessionSubagentSent(), toastSuccess)
		}
		a.post(func() { done(err) })
	}()
}
