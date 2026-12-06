package main

import (
	"regexp"
	"strings"
)

// claudeSpinnerLine is Claude Code's working line: a turning glyph, the verb it picked for this turn
// ("Tinkering…", "Brewing…"), then in parentheses the time the turn has run, its tokens and hints
// ("· Tinkering… (1m 46s · ↓ 6.1k tokens · thought for 4s)"). A finished turn reads
// "✻ Sautéed for 20m 47s", and a tool line starts with ⏺: neither matches. The verb starts with a
// capital, or with a CJK letter for verbs set in Claude Code's spinnerVerbs setting.
var claudeSpinnerLine = regexp.MustCompile(`^\s*[·✢✳✶✻✽*]\s+((?:\p{Lu}|\p{Han}|\p{Hiragana}|\p{Katakana}|\p{Hangul})[\p{L}'-]*…)\s*(?:\(([^)]*)\))?`)

// claudeSpinnerActivity is the chat's activity line for a working Claude Code screen: the verb, how
// long the turn has run, and then what core says it is doing (msg) or else its tokens. It is "" when
// the screen shows no working line.
func claudeSpinnerActivity(screen, msg string) string {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		m := claudeSpinnerLine.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		parts := []string{m[1]}
		var tokens string
		for _, p := range strings.Split(m[2], "·") {
			p = strings.TrimSpace(p)
			switch {
			case strings.HasSuffix(p, "tokens"):
				tokens = p
			case len(parts) == 1 && p != "" && p[0] >= '0' && p[0] <= '9':
				parts = append(parts, p) // the elapsed time, first in the parentheses
			}
		}
		if msg = strings.TrimSpace(msg); msg != "" {
			parts = append(parts, msg)
		} else if tokens != "" {
			parts = append(parts, tokens)
		}
		return strings.Join(parts, " · ")
	}
	return ""
}
