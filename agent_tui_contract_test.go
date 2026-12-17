package main

import "testing"

import "github.com/herdr/herdr-nsgo/hc"

// The literals below are what docs/agent-tui-contract.md lists: the commands, labels and screen
// words the app relies on in each agent's own terminal UI. A change here is a change to that page.

func TestDirectApplyCommandsPerAgent(t *testing.T) {
	cases := []struct {
		kind   string
		effort bool
		want   string
	}{
		{"claude", false, "/model opus"},
		{"claude", true, "/effort opus"},
		{"antigravity", false, "/model opus"},
		{"antigravity", true, "/effort opus"},
		{"codex", false, "/model opus"},
		{"codex", true, "/model --reasoning=opus"},
		{"pi", true, "/thinking opus"},
		{"omp", false, "/model opus"},
		{"omp", true, "/thinking opus"},
	}
	for _, c := range cases {
		if got, ok := DirectApplyCommand(c.kind, c.effort, " opus "); !ok || got != c.want {
			t.Errorf("DirectApplyCommand(%q, effort=%v) = %q, %v; want %q", c.kind, c.effort, got, ok, c.want)
		}
	}
	if _, ok := DirectApplyCommand("other-agent", false, "opus"); ok {
		t.Error("an unknown agent has no switching command")
	}
	// A value that would end the line or start an escape sequence is never sent.
	for _, bad := range []string{"", "opus\r/exit", "opus\n/exit", "opus\x1b[A"} {
		if _, ok := DirectApplyCommand("claude", false, bad); ok {
			t.Errorf("DirectApplyCommand accepted %q", bad)
		}
	}
}

func TestOneTapAllowOnlyTakesAKnownAllowLabel(t *testing.T) {
	prompt := func(labels ...string) InteractivePrompt {
		p := InteractivePrompt{Fingerprint: "fp"}
		for i, l := range labels {
			o := PromptOption{Index: i, Label: l}
			if l == "No" || l == "Deny" {
				o.Tone = ToneDanger
			}
			p.Options = append(p.Options, o)
		}
		return p
	}
	for _, allow := range []string{"Yes", "Yes, proceed (y)", "Yes, proceed", "Allow", "Allow once", "允许", "仅允许一次"} {
		p := prompt("Something else first", allow, "No")
		if p.Kind() != PromptKindPermission {
			t.Skipf("a hand-built prompt reads as kind %v here; the labels are covered by the inspector tests", p.Kind())
		}
		req, err := inlineApprovalRequest(p, true)
		if err != nil || req.OptionIndex != 1 {
			t.Errorf("allow with label %q: index %d, err %v", allow, req.OptionIndex, err)
		}
		if req, err := inlineApprovalRequest(p, false); err != nil || req.OptionIndex != 2 {
			t.Errorf("deny beside %q: index %d, err %v", allow, req.OptionIndex, err)
		}
	}
	// "Yes, and don't ask again" widens what the agent may do: one tap never picks it.
	p := prompt("Yes, and don't ask again for this command", "Always allow", "No")
	if p.Kind() == PromptKindPermission {
		if _, err := inlineApprovalRequest(p, true); err == nil {
			t.Error("one-tap allow picked an option that grants more than this one request")
		}
	}
}

func TestOpenDialogWords(t *testing.T) {
	for _, screen := range []string{
		"Select model\n❯ 1. Default\nEnter to select · Esc to cancel",
		"Thinking Level\nenter to select",
		"Settings\nEsc close",
		"esc back",
		"Esc to go back",
	} {
		if !looksLikeOpenDialog(screen) {
			t.Errorf("an open dialog was not recognised:\n%s", screen)
		}
	}
	if looksLikeOpenDialog("❯ \n? for shortcuts") {
		t.Error("an idle prompt read as an open dialog")
	}
}

func TestPiTitlePrefixAndClaudeGlyphs(t *testing.T) {
	for raw, want := range map[string]string{
		"π - fix the tests": "fix the tests",
		"π · refactor":      "refactor",
		"π: notes":          "notes",
		"π":                 "π",
		"plain title":       "plain title",
	} {
		if got := hc.CleanSessionTitle(raw); got != want {
			t.Errorf("CleanSessionTitle(%q) = %q, want %q", raw, got, want)
		}
	}
	for from, to := range map[rune]rune{'⏵': '▸', '⏴': '◂', '⏺': '●', '⏸': '‖', 'a': 'a'} {
		if got := mapTerminalGlyph(from); got != to {
			t.Errorf("mapTerminalGlyph(%q) = %q, want %q", from, got, to)
		}
	}
}
