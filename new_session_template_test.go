package main

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Templates named after an agent read like the agent's name elsewhere in the app; others stay as written.
func TestTemplateChipLabel(t *testing.T) {
	for in, want := range map[string]string{
		"claude":      "Claude",
		"codex":       "Codex",
		"Claude":      "Claude",
		"claude-fast": "claude-fast",
		"review-bot":  "review-bot",
	} {
		if got := templateChipLabel(in); got != want {
			t.Errorf("templateChipLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewSessionTemplateChipsCapitalized(t *testing.T) {
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		_, root := testSeededApp(cx)
		return root
	}, nsgotest.Size(390, 844))
	h.Press("id:fab-new-session")
	h.Find("id:tpl-chip-claude >> text:Claude")
	h.Find("id:tpl-chip-codex >> text:Codex")
	h.Find("id:tpl-chip-shell >> text:Shell")
}
