package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func desktopApp(t *testing.T, rpc func(string, json.RawMessage) (any, error)) (*App, *nsgotest.App) {
	t.Helper()
	conn, srv := net.Pipe()
	hc.FakeFramedServer(t, srv, func(method string, p json.RawMessage, _ func(uint32, hc.FrameKind, []byte)) (any, error) {
		return rpc(method, p)
	}, nil)
	c := hc.NewClient(conn)
	t.Cleanup(func() { c.Close() })
	if _, err := c.HelloFramed(t.Context()); err != nil {
		t.Fatal(err)
	}
	var a *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		app, root := testSeededApp(cx)
		a = app
		app.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(360, 760))
	a.pool.mu.Lock()
	a.pool.workers["mac"] = &coreWorker{client: c, cancel: func() {}}
	a.pool.mu.Unlock()
	return a, h
}

func seedDesktopTerms(a *App, h *nsgotest.App, terms []hc.Terminal) {
	done := make(chan struct{})
	a.post(func() {
		snaps := append([]InstanceSnapshot(nil), a.instances.Get()...)
		snaps[1].Terminals = terms
		a.SeedSnapshots(snaps)
		close(done)
	})
	h.WaitUntil(2*time.Second, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
}

func TestDesktopCreate(t *testing.T) {
	requests := make(chan hc.RunParams, 1)
	a, h := desktopApp(t, func(method string, raw json.RawMessage) (any, error) {
		if method != "terminal.run" {
			return nil, fmt.Errorf("unexpected %s", method)
		}
		var p hc.RunParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		requests <- p
		return hc.Terminal{Address: "t42"}, nil
	})
	seedDesktopTerms(a, h, []hc.Terminal{
		{Address: "t1", Cwd: "/project", Foreground: &hc.Foreground{Cwd: "/different"}, Labels: map[string]string{"herdr.space": "wrong"}},
		{Address: "kr/t1", Cwd: "/project", Labels: map[string]string{"herdr.space": "remote"}},
		{Address: "t2", Cwd: "/project/", Labels: map[string]string{"herdr.space": "local", "herdr.tab": "existing"}},
	})
	start := func(p hc.RunParams) string {
		t.Helper()
		if _, err := a.CreateTerminal(t.Context(), "mac", p); err != nil {
			t.Fatal(err)
		}
		got := <-requests
		if !got.Keep || got.Labels["herdr.space"] == "" || got.Labels["herdr.tab"] != "" || got.On != p.On || got.Cwd != p.Cwd || got.Labels["custom"] != p.Labels["custom"] {
			t.Fatalf("bad desktop launch: %+v", got)
		}
		return got.Labels["herdr.space"]
	}
	if s := start(newSessionRunParams("shell", "/project", "", "", "")); s != "local" {
		t.Fatal(s)
	}
	if s := start(newSessionRunParams("pi", "/project", "", "", "kr")); s != "remote" {
		t.Fatal(s)
	}
	p := hc.RunParams{Cwd: "/other", Labels: map[string]string{"custom": "keep"}}
	first := start(p)
	if first != start(p) || first == "local" || first == "remote" || len(p.Labels) != 1 {
		t.Fatal("new space should be stable and not mutate caller labels")
	}
	start(hc.RunParams{})
	if id := start(hc.RunParams{Labels: map[string]string{"herdr.space": "explicit"}, Cwd: "/project"}); id != "explicit" {
		t.Fatal(id)
	}
}
func TestDesktopSpaceSelection(t *testing.T) {
	terms := []hc.Terminal{{Address: "lab/t1", Cwd: "/repo", Labels: map[string]string{"herdr.space": "lab/right"}}, {Address: "lab/t2", Cwd: "/repo", Labels: map[string]string{"herdr.space": "archived"}, State: "finished"}}
	if s := desktopSpace(terms, "lab", "/repo"); s != "right" {
		t.Fatalf("expected machine-local ID, got %q", s)
	}
	terms = append(terms, hc.Terminal{Address: "lab/t3", Cwd: "/repo", Labels: map[string]string{"herdr.space": "alternate"}})
	if s := desktopSpace(terms, "lab", "/repo"); s != desktopSpace(nil, "lab", "/repo") {
		t.Fatalf("ambiguous workspaces picked %s", s)
	}
	if desktopSpace(nil, "", "/repo") == desktopSpace(nil, "", "/other") {
		t.Fatal("different projects share a space")
	}
}

func TestDesktopTool(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		a.SetTranscriptBackend(&fakeTranscriptBackend{})
		return root
	}, nsgotest.Size(360, 760))
	h.Press("id:session-row-mac::t1")
	h.Press("id:session-tools-btn")
	h.Advance(time.Second)
	h.Screenshot("desktop-tool")
	if len(h.Query("id:tool-show-desktop")) != 1 {
		t.Fatal("no way to add a running terminal to Herdr")
	}
}

func TestDesktopToolPress(t *testing.T) {
	term := hc.Terminal{Address: "t1", State: "live", Cwd: "/repo"}
	a, h := desktopApp(t, func(method string, p json.RawMessage) (any, error) {
		switch method {
		case "terminal.get":
			return term, nil
		case "doc.get":
			return map[string]any{"value": nil}, nil
		case "terminal.label":
			var result hc.Terminal
			if err := json.Unmarshal(p, &result); err != nil {
				return nil, err
			}
			result.Address = term.Address
			result.Keep = true
			return result, nil
		default:
			return nil, fmt.Errorf("unexpected %s", method)
		}
	})
	h.Press("id:session-row-mac::t1")
	h.Press("id:session-tools-btn")
	h.Press("id:tool-show-desktop")
	h.WaitUntil(3*time.Second, func() bool { return a.toastMsg.Get() == "已关联 Herdr 工作区，打开电脑端即可查看" })
	h.WaitForGone("id:sheet-session-tools", time.Second)
	snaps, _ := a.snapshotsSafe()
	shown := snaps[1].Terminals[0]
	shown.Labels = map[string]string{"herdr.space": "existing"}
	shown.Keep = true
	seedDesktopTerms(a, h, []hc.Terminal{shown})
	h.Press("id:session-tools-btn")
	h.Find("id:sheet-session-tools")
	if len(h.Query("id:tool-show-desktop")) != 0 {
		t.Fatal("desktop action still visible after adoption")
	}
}

func TestDesktopExistingTerminal(t *testing.T) {
	for _, tc := range []string{"hidden", "in layout", "already labeled", "finished", "replaced", "offline", "layout error", "adopted meanwhile", "keep retry"} {
		t.Run(tc, func(t *testing.T) {
			var writes []string
			var bad string
			var reads int
			term := hc.Terminal{Address: "kr/t7", Cwd: "/srv/repo", CreatedMS: 55, State: "live"}
			a, h := desktopApp(t, func(method string, raw json.RawMessage) (any, error) {
				var p struct {
					Terminal, Name, On string
					Labels             map[string]string
					Keep               bool
				}
				if err := json.Unmarshal(raw, &p); err != nil {
					return nil, err
				}
				if method == "doc.get" {
					if p.Name != "herdr-app" || p.On != "kr" {
						bad = "wrong layout machine"
					}
					if tc == "layout error" {
						return nil, fmt.Errorf("unavailable")
					}
					if tc == "in layout" {
						return json.RawMessage(`{"value":{"spaces":[{"id":"x","tabs":[{"root":{"children":[{"children":[{"content":{"terminal":"t7"}}]}]}}]}]}}`), nil
					}
					return map[string]any{"version": 0, "value": nil}, nil
				}
				if p.Terminal != "kr/t7" {
					bad = "wrong address: " + p.Terminal
				}
				v := term
				switch method {
				case "terminal.get":
					reads++
					switch tc {
					case "adopted meanwhile":
						if reads > 1 {
							v.Labels = map[string]string{"herdr.space": "already-adopted"}
							v.Keep = true
						}
					case "keep retry":
						if len(writes) > 0 {
							v.Labels = map[string]string{"herdr.space": "original"}
						}
					case "finished":
						v.State = "finished"
					case "already labeled":
						v.Labels = map[string]string{"herdr.space": "user"}
						v.Keep = true
					case "replaced":
						v.CreatedMS++
					}
				case "terminal.label":
					writes = append(writes, method)
					if len(p.Labels) != 1 || p.Labels["herdr.space"] == "" || p.Labels["herdr.space"] == "local" {
						bad = "invalid labels"
					}
					v.Labels = p.Labels
				case "terminal.keep":
					writes = append(writes, method)
					if !p.Keep {
						bad = "keep disabled"
					}
					if tc == "keep retry" && len(writes) == 2 {
						return nil, fmt.Errorf("disconnected")
					}
					v.Keep = p.Keep
				default:
					return nil, fmt.Errorf("unexpected: %s", method)
				}
				return v, nil
			})
			seedDesktopTerms(a, h, []hc.Terminal{term, {Address: "t4", Cwd: term.Cwd, Labels: map[string]string{"herdr.space": "local"}}})
			target := AggregatedTerminal{Key: TermKey{"mac", "kr/t7"}, Terminal: term, Relayed: true}
			if tc == "offline" {
				target.Key.InstanceID = "other"
			}
			changed, err := a.addToDesktop(t.Context(), target)
			if tc == "keep retry" {
				if !changed || err == nil {
					t.Fatalf("missing partial failure: %t %v", changed, err)
				}
				if _, err = a.addToDesktop(t.Context(), target); err != nil || fmt.Sprint(writes) != "[terminal.label terminal.keep terminal.keep]" {
					t.Fatalf("retry %s %v", writes, err)
				}
				return
			}
			wantErr := tc == "finished" || tc == "replaced" || tc == "offline" || tc == "layout error"
			if (err != nil) != wantErr || changed != (tc == "hidden") || bad != "" || (tc != "hidden" && len(writes) > 0) || (tc == "hidden" && len(writes) != 2) {
				t.Fatalf("changed=%v writes=%v err=%v bad=%s", changed, writes, err, bad)
			}
		})
	}
}

// Use only disposable shells, never relabel or stop an existing user terminal.
func TestLiveDesktopSpace(t *testing.T) {
	if os.Getenv("HERDR_TEST_DESKTOP") != "1" {
		t.Skip("requires a local hc core and an open Herdr desktop")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c := localTestClient(t, ctx)
	a := &App{pool: NewCorePool(nil, nil)}
	a.pool.workers["local"] = &coreWorker{client: c}
	dir := t.TempDir()
	cleanup := func(addr string) {
		t.Cleanup(func() {
			ctx, stop := context.WithTimeout(context.Background(), 4*time.Second)
			defer stop()
			_, _ = c.Kill(ctx, addr)
			_ = c.Rm(ctx, addr)
		})
	}
	key, err := a.CreateTerminal(ctx, "local", hc.RunParams{Cwd: dir, Argv: []string{"/bin/sh"}, NoNotify: true})
	if err != nil {
		t.Fatal(err)
	}
	cleanup(key.Addr)
	term, err := c.Get(ctx, key.Addr)
	if err != nil {
		t.Fatal(err)
	}
	if term.Labels["herdr.space"] == "" {
		t.Fatal("the new shell has no desktop space")
	}
	space := term.Labels["herdr.space"]
	waitDesktopPane(t, ctx, key.Addr, space)
	old, err := c.Run(ctx, hc.RunParams{Cwd: dir, Argv: []string{"/bin/sh"}, NoNotify: true, Labels: map[string]string{"other": "retained"}})
	if err != nil {
		t.Fatal(err)
	}
	cleanup(old.Address)
	prior, err := c.Get(ctx, old.Address)
	if err != nil || prior.Labels["herdr.space"] != "" {
		t.Fatalf("expected a hidden terminal: %v", err)
	}
	a.cachedSnaps = []InstanceSnapshot{{InstanceID: "local", Online: true, CoreID: "local", Terminals: []hc.Terminal{term, prior}}}
	a.cachedAgg = AggregateTerminals(a.cachedSnaps)
	target, ok := a.FindTerminalSafe(TermKey{"local", old.Address})
	if !ok {
		t.Fatal("missing test shell")
	}
	if _, err = a.addToDesktop(ctx, target); err != nil {
		t.Fatal(err)
	}
	waitDesktopPane(t, ctx, old.Address, space)
	if changed, err := a.addToDesktop(ctx, target); changed || err != nil {
		t.Fatalf("not idempotent: %v, %v", changed, err)
	}
	now, err := c.Get(ctx, old.Address)
	if err != nil || now.PID == nil || prior.PID == nil || *now.PID != *prior.PID || !now.Keep || now.Labels["other"] != "retained" {
		t.Fatalf("lost process, keep or labels: %+v %v", now, err)
	}
}

func waitDesktopPane(t *testing.T, ctx context.Context, addr, space string) {
	t.Helper()
	waitUntil(t, 6*time.Second, "Herdr desktop pane for "+addr, func() bool {
		raw, err := exec.CommandContext(ctx, "herdr-app", "ls").Output()
		if err != nil {
			t.Fatal(err)
		}
		var layout struct {
			Spaces []struct {
				ID   string
				Tabs []struct {
					ID        string
					Terminals []struct{ Terminal, Pane string }
				}
			}
		}
		if err = json.Unmarshal(raw, &layout); err != nil {
			t.Fatal(err)
		}
		for _, s := range layout.Spaces {
			for _, tab := range s.Tabs {
				for _, p := range tab.Terminals {
					if p.Terminal == addr && p.Pane != "" && s.ID == space {
						t.Logf("%s visible in space=%s tab=%s pane=%s", addr, s.ID, tab.ID, p.Pane)
						return true
					}
				}
			}
		}
		return false
	})
}
