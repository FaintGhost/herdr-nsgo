package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// Claude Code reports each tool permission it waits on through OSC 7501, on its own, with no
// plugin or hook: state blocked, kind permission, msg "approve <Tool>: <target>", e.g.
// "approve Bash: touch notes.txt", "approve Update: /src/app.go", "approve Fetch: https://…".
// That report, not the screen, says what the dialog asks. Its answer keys are fixed: "1" is
// the dialog's first choice, Yes, for every tool, and esc rejects the call (Claude Code
// 2.1.351, measured on Bash, Write, Update and Fetch dialogs). A plan approval ("approve plan")
// has other choices and stays on the screen-read card.

// StatusPermission is a tool permission as Claude Code itself reports it.
type StatusPermission struct {
	Tool   string // Claude Code's display name: Bash, Write, Update, Fetch, an MCP tool…
	Target string // the command, file or address
	Msg    string // the whole report, which names this one dialog
}

var reStatusApprove = regexp.MustCompile(`^approve ([^:\n]{1,64}): (.+)$`)

// ParseStatusPermission reads t's own report of the tool permission it waits on. Only Claude
// Code's reports are read: their keys were measured there.
func ParseStatusPermission(t hc.Terminal) (StatusPermission, bool) {
	if t.Finished() || t.StateWord() != "blocked" || t.Status == nil || t.Status.Kind != "permission" {
		return StatusPermission{}, false
	}
	if app := strings.ToLower(strings.TrimSpace(t.Status.App)); app != "claude-code" && app != "claude" {
		if app != "" || DetectHarnessKind(t) != "claude" {
			return StatusPermission{}, false
		}
	}
	msg := strings.TrimSpace(t.Status.Msg)
	m := reStatusApprove.FindStringSubmatch(msg)
	if m == nil {
		return StatusPermission{}, false
	}
	tool, target := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	if tool == "" || target == "" {
		return StatusPermission{}, false
	}
	return StatusPermission{Tool: tool, Target: target, Msg: msg}, true
}

// statusPermissionPrompt is the card for sp: Allow and Deny, which need nothing from the screen,
// with the dialog's other choices between them when a screen read of this dialog found them.
func statusPermissionPrompt(sp StatusPermission, screen *InteractivePrompt) InteractivePrompt {
	p := InteractivePrompt{
		Harness: "claude",
		Title:   tr().AgentPromptApproveTool(sp.Tool),
		Detail:  sp.Target,
		Status:  &sp,
	}
	p.Options = append(p.Options, PromptOption{Label: tr().AgentPromptAllowOnce(), KeyHint: "1", Tone: TonePrimary})
	if screen != nil && screen.Ask == nil && screenShowsTarget(*screen, sp) {
		s := *screen
		p.Screen = &s
		for i, o := range s.Options {
			if i == 0 && askNorm(o.Label) == "Yes" {
				continue // Allow, by key "1"
			}
			if o.Tone == ToneDanger && !o.NeedsText {
				continue // Deny, by esc
			}
			o.FromScreen, o.ScreenIndex = true, i
			p.Options = append(p.Options, o)
		}
	}
	p.Options = append(p.Options, PromptOption{Label: tr().AgentDeny(), KeyHint: "esc", Tone: ToneDanger})
	for i := range p.Options {
		p.Options[i].Index = i
	}
	h := sha256.New()
	h.Write([]byte("status\x00" + sp.Msg))
	if p.Screen != nil {
		h.Write([]byte("\x00" + p.Screen.Fingerprint))
	}
	p.Fingerprint = hex.EncodeToString(h.Sum(nil)[:8])
	return p
}

// screenShowsTarget reports whether a screen read is of sp's dialog and not of one before it:
// the dialog's text names sp's target (its first line, or a file's name).
func screenShowsTarget(screen InteractivePrompt, sp StatusPermission) bool {
	text := askNorm(screen.Title + "\n" + screen.Detail)
	first := firstNonEmptyLine(sp.Target)
	wants := []string{first}
	if strings.Contains(first, "/") && !strings.Contains(first, " ") {
		wants = append(wants, path.Base(strings.TrimRight(first, "/")))
	}
	for _, w := range wants {
		w = askNorm(w)
		if r := []rune(w); len(r) > 40 {
			w = string(r[:40])
		}
		if w != "" && w != "." && w != "/" && strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func firstNonEmptyLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			return t
		}
	}
	return ""
}

// errPermissionNoEffect: the key went out but Claude Code still reports the same permission.
var errPermissionNoEffect error = permissionNoEffect{}

type permissionNoEffect struct{}

func (permissionNoEffect) Error() string { return tr().AgentErrNoEffect() }

// driveStatusPermission answers a card from statusPermissionPrompt. Allow and Deny check
// Claude Code's own report, still of this dialog, then press its fixed key; the dialog's
// other choices go through the screen read they came from. Either way the answer counts only
// once Claude Code reports something else.
func driveStatusPermission(ctx context.Context, pt PromptTransport, addr string, req PromptSubmitRequest) error {
	want := *req.Expected.Status
	if req.OptionIndex < 0 || req.OptionIndex >= len(req.Expected.Options) {
		return errors.New(tr().AgentErrOptionGone())
	}
	opt := req.Expected.Options[req.OptionIndex]
	before, err := pt.Get(ctx, addr)
	if err != nil {
		return err
	}
	if before.Finished() {
		return errors.New(tr().AgentErrSessionEnded())
	}
	if now, ok := ParseStatusPermission(before); !ok || now.Msg != want.Msg {
		return errors.New(tr().AgentErrStateChanged())
	}
	if opt.FromScreen {
		if req.Expected.Screen == nil {
			return errors.New(tr().AgentErrOptionGone())
		}
		sub := req
		sub.Expected = *req.Expected.Screen
		sub.OptionIndex = opt.ScreenIndex
		sub.RequireBlocked = true
		if err := DriveInteractivePrompt(ctx, pt, addr, sub); err != nil {
			return err
		}
	} else {
		key := "1"
		if opt.Tone == ToneDanger {
			key = "esc"
		}
		// Claude Code reports the request before its dialog takes keys: a "1" now would land
		// in its input box, and Esc would stop the turn.
		if err := waitPermissionDrawn(ctx, pt, addr, before, want); err != nil {
			return err
		}
		if _, err := pt.Keys(ctx, addr, key); err != nil {
			return err
		}
	}
	return waitPermissionMoved(ctx, pt, addr, before, want)
}

// permissionPollEvery and permissionWaitFor bound the check that an answer took.
var (
	permissionPollEvery = 150 * time.Millisecond
	permissionWaitFor   = 3 * time.Second
	// permissionDrawWait bounds the wait for the dialog itself; permissionDrawnSettle is how long
	// a dialog just drawn is left before a key, since a key in its first moments is dropped.
	permissionDrawWait    = 4 * time.Second
	permissionDrawnSettle = 250 * time.Millisecond
)

// waitPermissionDrawn waits until the permission dialog Claude Code reported is on screen.
func waitPermissionDrawn(ctx context.Context, pt PromptTransport, addr string, before hc.Terminal, want StatusPermission) error {
	kind := ""
	if before.Status != nil {
		kind = before.Status.Kind
	}
	harness := DetectHarnessKind(before)
	deadline := time.Now().Add(permissionDrawWait)
	for first := true; ; first = false {
		rr, err := pt.Read(ctx, addr, 0)
		if err != nil {
			return err
		}
		if _, ok := ParseInteractivePrompt(rr.Text, harness, kind); ok {
			if first {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(permissionDrawnSettle):
			}
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New(tr().AgentErrScreenMoved())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(permissionPollEvery / 2):
		}
		now, err := pt.Get(ctx, addr)
		if err != nil {
			return err
		}
		if sp, ok := ParseStatusPermission(now); !ok || sp.Msg != want.Msg {
			return errors.New(tr().AgentErrStateChanged())
		}
	}
}

// waitPermissionMoved waits until Claude Code no longer reports want as it did before the key:
// it moved on, ended, or reported anew (the next call can ask the same thing).
func waitPermissionMoved(ctx context.Context, pt PromptTransport, addr string, before hc.Terminal, want StatusPermission) error {
	deadline := time.Now().Add(permissionWaitFor)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(permissionPollEvery):
		}
		now, err := pt.Get(ctx, addr)
		if err == nil {
			if now.Finished() {
				return nil
			}
			sp, ok := ParseStatusPermission(now)
			if !ok || sp.Msg != want.Msg {
				return nil
			}
			if before.StatusMS != nil && now.StatusMS != nil && *now.StatusMS != *before.StatusMS {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errPermissionNoEffect
		}
	}
}

// pendingToolTarget is the whole command, file or address of the transcript's call that sp
// asks about, for a report Claude Code shortened. It is the call still waiting for a result
// whose input begins as sp's target does; "" when none or more than one fits.
func pendingToolTarget(items []ChatTurnItem, sp StatusPermission) string {
	found := ""
	n := 0
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role == RoleUser || it.Role == RoleAssistant {
			break
		}
		if it.Role != RoleToolGroup {
			continue
		}
		for _, tc := range it.Tools {
			if tc.HasResult {
				continue
			}
			var in struct {
				Command  string `json:"command"`
				FilePath string `json:"file_path"`
				URL      string `json:"url"`
			}
			if json.Unmarshal([]byte(tc.RawInput), &in) != nil {
				continue
			}
			for _, v := range []string{in.Command, in.FilePath, in.URL} {
				v = strings.TrimSpace(v)
				if v != "" && strings.HasPrefix(v, strings.TrimSuffix(strings.TrimSpace(sp.Target), "…")) {
					found = v
					n++
					break
				}
			}
		}
	}
	if n != 1 {
		return ""
	}
	return found
}
