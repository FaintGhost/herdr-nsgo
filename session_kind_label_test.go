package main

import "testing"

import "github.com/herdr/herdr-nsgo/hc"

func TestSessionKindLabelFollowsTheAgent(t *testing.T) {
	fg := func(name string) *hc.Foreground { return &hc.Foreground{Name: name} }
	cases := []struct {
		name string
		t    hc.Terminal
		want string
	}{
		{"plain shell", hc.Terminal{Address: "t1", Argv: []string{"bash"}, Foreground: fg("bash")}, "Shell"},
		{"claude under node", hc.Terminal{Address: "t2", Argv: []string{"claude"}, Foreground: fg("node")}, "Claude"},
		{"wrapper script runs a shell", hc.Terminal{Address: "t3", Argv: []string{"/opt/bin/claude"}, Foreground: fg("bash")}, "Claude"},
		{"codex", hc.Terminal{Address: "t4", Argv: []string{"codex"}, Foreground: fg("codex")}, "Codex"},
		{"other program", hc.Terminal{Address: "t5", Argv: []string{"bash"}, Foreground: fg("vim")}, "vim"},
	}
	for _, c := range cases {
		if got := sessionKindLabel(c.t); got != c.want {
			t.Errorf("%s: label %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIsPlainTerminal(t *testing.T) {
	if isPlainTerminal(AggregatedTerminal{}) {
		t.Error("a terminal the app has not seen yet counts as plain")
	}
	if !isPlainTerminal(AggregatedTerminal{Terminal: hc.Terminal{Address: "t1", Argv: []string{"bash"}}}) {
		t.Error("a shell does not count as plain")
	}
	if isPlainTerminal(AggregatedTerminal{Terminal: hc.Terminal{Address: "t2", Argv: []string{"claude"}}}) {
		t.Error("claude counts as plain")
	}
}
