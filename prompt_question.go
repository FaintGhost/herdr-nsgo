package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/herdr/herdr-nsgo/hc"
)

// askHarnesses are the harnesses whose AskUserQuestion dialogs were answered key by key on a real
// terminal (Claude Code 2.1.337 and Pi 1.8.0, testdata/askq/*.keys.json). Only their dialogs get a
// question card, and the card sends only keys measured there. freeText: pasting into a
// single-select question's "Type something." row records the text.
var askHarnesses = map[string]struct{ freeText bool }{
	"claude": {freeText: true},
	"pi":     {},
}

// AskDialog is a pending AskUserQuestion and where its dialog on the terminal stands. The
// questions and options come from the transcript. The screen only says which question shows,
// which boxes it ticks and which row ❯ is on.
type AskDialog struct {
	Harness string
	Pending PendingQuestion
	Step    int    // the question on screen; len(Pending.Questions) on the Review screen
	Checked []bool // multiSelect: the boxes ticked on screen
	Row     int    // the ❯ row: options 1..n, "Type something" n+1, multiSelect's Submit n+2; 0 unknown
}

func (d AskDialog) review() bool { return d.Step == len(d.Pending.Questions) }

func (d AskDialog) fingerprint() string {
	var b strings.Builder
	b.WriteString(d.Pending.ToolID)
	b.WriteString("|" + strconv.Itoa(d.Step) + "|")
	for _, on := range d.Checked {
		if on {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// askBlocked reports whether t waits on a question, the only state a question card answers.
func askBlocked(t hc.Terminal) bool {
	return t.StateWord() == "blocked" && t.Status != nil && t.Status.Kind == "question"
}

// askable reports whether every question of pq can be answered with measured keys: a digit per
// option, and no option previews, whose dialogs were never measured.
func askable(pq PendingQuestion) bool {
	if len(pq.Questions) == 0 {
		return false
	}
	for _, q := range pq.Questions {
		if askNorm(q.Question) == "" || len(q.Options) == 0 || len(q.Options) > 9 {
			return false
		}
		for _, o := range q.Options {
			if o.Preview != "" {
				return false
			}
		}
	}
	return true
}

var reAskRow = regexp.MustCompile(`^(?:❯\s*)?(\d+)\.\s+(.*)$`)

// readAskDialog ties the dialog at the bottom of screen to pq, the transcript's pending question.
// It fails unless the screen shows exactly one of pq's questions with every option on its numbered
// row, or the Review screen with ❯ on "1. Submit answers".
func readAskDialog(screen, harness string, pq PendingQuestion) (AskDialog, bool) {
	if _, ok := askHarnesses[harness]; !ok || !askable(pq) {
		return AskDialog{}, false
	}
	lines := askDialogLines(screen)
	cursor := ""
	rows := map[int]string{}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "❯") {
			cursor = t
		}
		if m := reAskRow.FindStringSubmatch(t); m != nil {
			k, _ := strconv.Atoi(m[1])
			rows[k] = m[2]
		}
	}
	d := AskDialog{Harness: harness, Pending: pq}
	text := askNorm(strings.Join(lines, "\n"))
	if askReviewShown(text, rows) {
		m := reAskRow.FindStringSubmatch(cursor)
		if m == nil || m[1] != "1" || askNorm(m[2]) != "Submitanswers" {
			return AskDialog{}, false
		}
		d.Step, d.Row = len(pq.Questions), 1
		return d, true
	}

	var shown []int
	for i, q := range pq.Questions {
		if strings.Contains(text, askNorm(q.Question)) {
			shown = append(shown, i)
		}
	}
	d.Step = -1
	for _, i := range shown {
		// A question whose text sits inside another shown question's text is not the one on screen.
		inside := false
		for _, j := range shown {
			if j != i && strings.Contains(askNorm(pq.Questions[j].Question), askNorm(pq.Questions[i].Question)) {
				inside = true
			}
		}
		if inside {
			continue
		}
		if d.Step >= 0 {
			return AskDialog{}, false
		}
		d.Step = i
	}
	if d.Step < 0 {
		return AskDialog{}, false
	}

	q := pq.Questions[d.Step]
	n := len(q.Options)
	if q.MultiSelect {
		d.Checked = make([]bool, n)
	}
	for i, o := range q.Options {
		body, ok := rows[i+1]
		if !ok {
			return AskDialog{}, false
		}
		if q.MultiSelect {
			switch {
			case strings.HasPrefix(body, "[ ]"):
			case strings.HasPrefix(body, "[✔]"):
				d.Checked[i] = true
			default:
				return AskDialog{}, false
			}
			body = body[strings.Index(body, "]")+1:]
		}
		// A label too long for the terminal wraps, so its row holds only the start of it.
		got, want := askNorm(body), askNorm(o.Label)
		if got == "" || !strings.HasPrefix(want, strings.TrimSuffix(got, "…")) {
			return AskDialog{}, false
		}
	}
	if m := reAskRow.FindStringSubmatch(cursor); m != nil {
		if k, _ := strconv.Atoi(m[1]); k <= n+1 {
			d.Row = k
		}
	} else if body := strings.TrimSpace(strings.TrimPrefix(cursor, "❯")); q.MultiSelect && (body == "Submit" || body == "Next") {
		d.Row = n + 2
	}
	return d, true
}

// askReviewShown reports whether the dialog is the Review screen that ends several questions.
// Claude Code 2.1.337 heads it "Review your answers". 2.1.351 drops the heading and lists each
// answer under its header, so there it is the screen whose only rows are "1. Submit answers" and
// "2. Cancel".
func askReviewShown(text string, rows map[int]string) bool {
	if strings.Contains(text, "Reviewyouranswers") {
		return true
	}
	return len(rows) == 2 && askNorm(rows[1]) == "Submitanswers" && askNorm(rows[2]) == "Cancel"
}

// askDialogLines is the bottom dialog of screen: from the second-to-last horizontal rule down, or
// the whole screen when it shows fewer than two rules.
func askDialogLines(screen string) []string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	var rules []int
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if len([]rune(t)) >= 10 && strings.Trim(t, "─━") == "" {
			rules = append(rules, i)
		}
	}
	if len(rules) >= 2 {
		return lines[rules[len(rules)-2]:]
	}
	return lines
}

// askNorm drops what a terminal adds when it lays text out: spaces, line breaks and quote bars.
func askNorm(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '│' || r == '┃' {
			return -1
		}
		return r
	}, s)
}

// askReviewSummary is the answers the Review screen lists, line by line: after its "Review your
// answers" heading, or, where the screen has none, after the row of question tabs ("Ask  tab ✔ …").
func askReviewSummary(screen string) string {
	lines := askDialogLines(screen)
	heading := false
	for _, l := range lines {
		if askNorm(l) == "Reviewyouranswers" {
			heading = true
		}
	}
	var out []string
	started := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if !started {
			if heading {
				started = askNorm(t) == "Reviewyouranswers"
			} else {
				started = strings.HasPrefix(t, "Ask") || strings.HasPrefix(t, "←")
			}
			continue
		}
		if strings.HasPrefix(t, "❯") || reAskRow.MatchString(t) || strings.HasPrefix(t, "Ready to submit") {
			break
		}
		if t != "" && strings.Trim(t, "─━") != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

// askPrompt is the card for d: the transcript's question and options, ticked as the screen ticks
// them, or Submit answers on the Review screen.
func askPrompt(d AskDialog, screen string) InteractivePrompt {
	p := InteractivePrompt{Harness: d.Harness, Ask: &d, ActiveTab: d.Step, Fingerprint: d.fingerprint()}
	if qs := d.Pending.Questions; len(qs) > 1 {
		for i, q := range qs {
			tab := q.Header
			if tab == "" {
				tab = strconv.Itoa(i + 1)
			}
			p.Tabs = append(p.Tabs, tab)
		}
	}
	if d.review() {
		p.Detail = askReviewSummary(screen)
		p.Options = []PromptOption{{Label: "Submit answers", Tone: TonePrimary}}
		return p
	}
	q := d.Pending.Questions[d.Step]
	p.Title = q.Question
	p.MultiSelect = q.MultiSelect
	for i, o := range q.Options {
		p.Options = append(p.Options, PromptOption{
			Index:       i,
			KeyHint:     strconv.Itoa(i + 1),
			Label:       o.Label,
			Description: o.Description,
			Tone:        ToneNeutral,
			Checked:     q.MultiSelect && d.Checked[i],
		})
	}
	if !q.MultiSelect && askHarnesses[d.Harness].freeText {
		p.Options = append(p.Options, PromptOption{Index: len(q.Options), Label: "Type something.", Tone: ToneNeutral, NeedsText: true, InlineTextMode: true})
	}
	return p
}

// The ask errors are made when returned, so they read in the language on screen.
func errAskOptionGone() error     { return errors.New(tr().AgentErrOptionGone()) }
func errAskScreenMoved() error    { return errors.New(tr().AgentErrScreenMoved()) }
func errAskCustomTextMiss() error { return errors.New(tr().AgentErrNeedCustomText()) }

// askKeys are the measured keys that make d's dialog record req: a digit selects a single-select
// option or toggles a multiSelect box without moving ❯; Tab leaves a multiSelect question of
// several for the next one, or Review after the last; a lone multiSelect question submits from its
// Submit row; Enter on "1. Submit answers" submits Review; Claude takes free text pasted on
// "Type something.".
func askKeys(d AskDialog, req PromptSubmitRequest) (keys []string, text string, err error) {
	if d.review() {
		if req.OptionIndex != 0 || d.Row != 1 {
			return nil, "", errAskOptionGone()
		}
		return []string{"enter"}, "", nil
	}
	qs := d.Pending.Questions
	q := qs[d.Step]
	n := len(q.Options)
	if q.MultiSelect {
		want := make([]bool, n)
		for _, i := range req.SelectedIndices {
			if i < 0 || i >= n {
				return nil, "", errAskOptionGone()
			}
			want[i] = true
		}
		for i := range want {
			if want[i] != d.Checked[i] {
				keys = append(keys, strconv.Itoa(i+1))
			}
		}
		if len(qs) > 1 {
			return append(keys, "tab"), "", nil
		}
		down, ok := askDown(d.Row, n+2)
		if !ok {
			return nil, "", errAskScreenMoved()
		}
		return append(append(keys, down...), "enter"), "", nil
	}
	switch {
	case req.OptionIndex >= 0 && req.OptionIndex < n:
		return []string{strconv.Itoa(req.OptionIndex + 1)}, "", nil
	case req.OptionIndex == n && askHarnesses[d.Harness].freeText:
		text = strings.TrimSpace(req.CustomText)
		if text == "" {
			return nil, "", errAskCustomTextMiss()
		}
		down, ok := askDown(d.Row, n+1)
		if !ok {
			return nil, "", errAskScreenMoved()
		}
		return down, text, nil
	}
	return nil, "", errAskOptionGone()
}

// askDown moves ❯ down from row from to row to. Up was never measured.
func askDown(from, to int) ([]string, bool) {
	if from < 1 || from > to {
		return nil, false
	}
	keys := make([]string, 0, to-from)
	for ; from < to; from++ {
		keys = append(keys, "down")
	}
	return keys, true
}

// driveAsk re-reads the dialog and, if it still stands where the card showed it, sends the keys
// that record req.
func driveAsk(ctx context.Context, pt PromptTransport, addr string, want AskDialog, req PromptSubmitRequest) error {
	latest, err := pt.Get(ctx, addr)
	if err != nil {
		return err
	}
	if latest.Finished() {
		return errors.New(tr().AgentErrSessionEnded())
	}
	if !askBlocked(latest) {
		return errors.New(tr().AgentErrStateChanged())
	}
	rr, err := pt.Read(ctx, addr, 0)
	if err != nil {
		return err
	}
	live, ok := readAskDialog(rr.Text, want.Harness, want.Pending)
	if !ok {
		return errAskScreenMoved()
	}
	if live.fingerprint() != want.fingerprint() {
		return errors.New(tr().AgentErrOptionsChanged())
	}
	keys, text, err := askKeys(live, req)
	if err != nil {
		return err
	}
	// One key per call, as measured: a TUI may read the keys of one call as one chunk of input.
	for _, k := range keys {
		if _, err := pt.Keys(ctx, addr, k); err != nil {
			return err
		}
	}
	if text != "" {
		_, err = pt.SendForced(ctx, addr, text)

	}
	return err
}
