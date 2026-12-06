package main

import "testing"

// Claude Code's working line, as its screen shows it, becomes the chat's activity: the verb it picked
// for this turn, how long the turn has run, and its tokens or what core says it is doing.
func TestClaudeSpinnerActivity(t *testing.T) {
	screen := func(spinner string) string {
		return "⏺ Running 1 shell command…\n  ⎿  $ go test ./...\n\n" + spinner + "\n\n────────\n❯ \n────────\n  ⏵⏵ auto mode on (shift+tab to cycle)"
	}
	for _, tc := range []struct {
		name, screen, msg, want string
	}{
		{"thinking", screen("· Tinkering… (1m 46s · ↓ 6.1k tokens · thought for 4s)"), "", "Tinkering… · 1m 46s · ↓ 6.1k tokens"},
		{"another glyph and verb", screen("✻ Brewing… (12s · ↑ 820 tokens · esc to interrupt)"), "", "Brewing… · 12s · ↑ 820 tokens"},
		{"core says what it does", screen("✶ Sautéing… (3m 2s · ↓ 40k tokens)"), "1 shell still running", "Sautéing… · 3m 2s · 1 shell still running"},
		{"verb alone", screen("✢ Pondering…"), "", "Pondering…"},
		{"a verb from spinnerVerbs", screen("✳ 琢磨中… (5s · ↓ 120 tokens)"), "", "琢磨中… · 5s · ↓ 120 tokens"},
		{"a bulleted sentence is no spinner", screen("· the build passed… (see above)"), "", ""},
		{"a finished turn is no spinner", screen("✻ Sautéed for 20m 47s · done 12:11 AM"), "", ""},
		{"a tool line is no spinner", "⏺ Running 1 shell command…\n❯ ", "", ""},
		{"no screen", "", "", ""},
	} {
		if got := claudeSpinnerActivity(tc.screen, tc.msg); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
