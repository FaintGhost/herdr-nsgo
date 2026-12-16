package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const muxKindLabel = "nsgo.mux"
const muxNameLabel = "nsgo.mux.session"

type muxSession struct {
	name, target string
	resumable    bool
}

// Use the same non-interactive PATH for discovery and attach. Session names
// are separate argv entries and never interpolated into this launcher.
func muxArgv(kind string, args ...string) []string {
	argv := []string{"sh", "-c", `export PATH="$PATH:$HOME/.local/bin:$HOME/.cargo/bin:/opt/homebrew/bin:/usr/local/bin" LC_ALL=C; exec "$@"`, "nsgo-mux", kind}
	return append(argv, args...)
}

func listMuxSessions(ctx context.Context, b TranscriptBackend, instance, machine, kind string) ([]muxSession, error) {
	var args []string
	switch kind {
	case "tmux":
		args = []string{"list-sessions", "-F", "#{session_id}|#{session_name}"}
	case "zellij":
		args = []string{"list-sessions", "--no-formatting"}
	default:
		return nil, errors.New(tr().AppMuxUnknown())
	}
	res, err := b.MachineExec(ctx, instance, ExecParams{On: machine, Argv: muxArgv(kind, args...), Timeout: 6})
	if err != nil {
		return nil, err
	}
	if res.Code == nil {
		return nil, errors.New(tr().AppMuxNoExitStatus())
	}
	if res.Truncated {
		return nil, errors.New(tr().AppMuxListTooLarge())
	}
	if *res.Code != 0 {
		detail := strings.TrimSpace(res.StderrText())
		if detail == "" {
			detail = strings.TrimSpace(res.StdoutText())
		}
		switch {
		case *res.Code == 127:
			return nil, errors.New(tr().AppMuxNotFound(kind))
		case kind == "tmux" && (strings.HasPrefix(detail, "no server running on ") || strings.HasPrefix(detail, "error connecting to ") && strings.HasSuffix(detail, "(No such file or directory)")), kind == "zellij" && strings.EqualFold(strings.TrimSuffix(detail, "."), "No active zellij sessions found"):
			return nil, nil
		}
		return nil, errors.New(tr().AppMuxListFailed(kind, strconv.Itoa(int(*res.Code)), detail))
	}
	var sessions []muxSession
	for line := range strings.SplitSeq(res.StdoutText(), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		var s muxSession
		var ok bool
		if kind == "tmux" {
			s.target, s.name, ok = strings.Cut(line, "|")
			if !ok || !strings.HasPrefix(s.target, "$") {
				return nil, errors.New(tr().AppMuxBadTmuxList())
			}
		} else {
			s.name, _, ok = strings.CutLast(line, " [Created ")
			if !ok {
				return nil, errors.New(tr().AppMuxBadZellijList())
			}
			s.target = s.name
			s.resumable = strings.Contains(line[len(s.name):], "EXITED")
		}
		if s.name != "" {
			sessions = append(sessions, s)
		}
	}
	return sessions, nil
}

func muxRunParams(kind, machine, cwd string, s muxSession, create bool) (RunParams, error) {
	if strings.TrimSpace(s.name) == "" || strings.IndexFunc(s.name, unicode.IsControl) >= 0 {
		return RunParams{}, errors.New(tr().AppMuxInvalidName())
	}
	p := RunParams{On: machine, NoNotify: true, Labels: map[string]string{muxKindLabel: kind, muxNameLabel: s.name}}
	if create {
		p.Cwd = cwd
	}
	switch kind {
	case "tmux":
		if create {
			if strings.ContainsAny(s.name, ".:") {
				return RunParams{}, errors.New(tr().AppMuxTmuxNameChars())
			}
			p.Argv = muxArgv(kind, "new-session", "-A", "-s", s.name)
		} else {
			p.Argv = muxArgv(kind, "attach-session", "-t", s.target)
		}
	case "zellij":
		args := []string{"attach"}
		if create {
			args = append(args, "--create")
		}
		p.Argv = muxArgv(kind, append(args, "--", s.name)...)
	default:
		return RunParams{}, errors.New(tr().AppMuxUnknown())
	}
	return p, nil
}

func (a *App) connectMux(ctx context.Context, instance string, params RunParams, create bool) (TermKey, error) {
	c := a.pool.ClientFor(instance)
	if c == nil {
		return TermKey{}, errors.New(tr().AppTargetOffline())
	}
	existing, err := c.List(ctx, false)
	if err != nil {
		return TermKey{}, err
	}
	key, found := existingMuxClient(existing.Terminals, instance, params)
	if !found {
		res, err := c.Run(ctx, desktopRunParams(params, existing.Terminals))
		if err != nil {
			return TermKey{}, err
		}
		key = TermKey{instance, res.Address}
	}
	if create {
		err = waitMuxCreation(ctx, a.TranscriptBackend(), instance, params)
		if err != nil {
			return TermKey{}, fmt.Errorf("%s%w", tr().AppMuxTerminalPrefix(key.Addr), err)
		}
	}
	return key, nil
}

func waitMuxCreation(ctx context.Context, b TranscriptBackend, instance string, p RunParams) error {
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	kind, name := p.Labels[muxKindLabel], p.Labels[muxNameLabel]
	for {
		sessions, err := listMuxSessions(ctx, b, instance, p.On, kind)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			return err
		}
		if slices.ContainsFunc(sessions, func(s muxSession) bool { return s.name == name && !s.resumable }) {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(350 * time.Millisecond):
		}
	}
	return errors.New(tr().AppMuxNotListed(kind, strconv.Quote(name)))
}

func existingMuxClient(terminals []Terminal, instance string, params RunParams) (TermKey, bool) {
	for _, t := range terminals {
		on, _ := SplitMachineAddr(t.Address)
		if on == params.On && !t.Finished() && t.Labels[muxKindLabel] == params.Labels[muxKindLabel] && t.Labels[muxNameLabel] == params.Labels[muxNameLabel] {
			return TermKey{instance, t.Address}, true
		}
	}
	return TermKey{}, false
}

// A mode-changing prefix and its follow-up need distinct input events in
// Zellij. A single VT write may be interpreted as pasted text instead.
func sendMuxShortcut(ctx context.Context, c *Client, addr string, action muxShortcut) error {
	prefix, key, ok := strings.Cut(action.binding, ",")
	if !ok {
		return errors.New(tr().AppMuxBadKeys())
	}
	prefix = "ctrl+" + strings.TrimPrefix(prefix, "C-")
	if _, err := c.Keys(ctx, addr, prefix); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(160 * time.Millisecond):
	}
	_, err := c.Keys(ctx, addr, key)
	return err
}

type muxShortcut struct{ id, label, binding string }

func muxShortcuts(kind string) []muxShortcut {
	switch kind {
	case "tmux":
		t := tr()
		return []muxShortcut{{"prev", t.AppMuxPrevWindow(), "C-b,p"}, {"next", t.AppMuxNextWindow(), "C-b,n"}, {"new", t.AppMuxNewWindow(), "C-b,c"}, {"split-h", t.AppMuxSplitH(), "C-b,%"}, {"split-v", t.AppMuxSplitV(), `C-b,"`}, {"pane", t.AppMuxNextPane(), "C-b,o"}, {"detach", t.AppMuxDetach(), "C-b,d"}}
	case "zellij":
		t := tr()
		items := []muxShortcut{{"prev", t.AppMuxPrevTab(), "C-t,h"}, {"next", t.AppMuxNextTab(), "C-t,l"}, {"new", t.AppMuxNewTab(), "C-t,n"}, {"pane", t.AppMuxNewPane(), "C-p,n"}, {"split-v", t.AppMuxSplitDown(), "C-p,d"}, {"detach", t.AppMuxDetach(), "C-o,d"}}
		for i := 1; i <= 9; i++ {
			n := fmt.Sprint(i)
			items = append(items, muxShortcut{"tab-" + n, t.AppMuxTab(n), "C-t," + n})
		}
		return items
	}
	return nil
}

func supportedMux(kind string) bool { return slices.Contains([]string{"tmux", "zellij"}, kind) }
