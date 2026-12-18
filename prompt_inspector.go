package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/herdr/herdr-nsgo/hc"
)

// PromptKind distinguishes permission dialogs, AskUserQuestion questions, and their Review screen.
type PromptKind string

const (
	PromptKindPermission PromptKind = "permission"
	PromptKindQuestion   PromptKind = "question"
	PromptKindReview     PromptKind = "review"
)

// OptionTone drives semantic styling in Quiet Studio cards without raw colors.
type OptionTone string

const (
	TonePrimary OptionTone = "primary"
	ToneNeutral OptionTone = "neutral"
	ToneDanger  OptionTone = "danger"
)

// PromptOption is one selectable row of a prompt card.
type PromptOption struct {
	Index          int
	KeyHint        string
	Label          string
	Description    string
	Tone           OptionTone
	Checked        bool
	NeedsText      bool
	InlineTextMode bool
	// FromScreen marks a choice of a status permission card (InteractivePrompt.Status) that
	// only the screen read shows; ScreenIndex is its row there.
	FromScreen  bool
	ScreenIndex int
}

// InteractivePrompt is a card ready for UI rendering and safe driving: a permission dialog parsed
// from the screen, or, with Ask set, the transcript's pending question as its dialog stands.
type InteractivePrompt struct {
	Harness     string
	Title       string
	Detail      string
	Cursor      int // permission: the ❯ row the screen showed
	Options     []PromptOption
	MultiSelect bool
	Tabs        []string
	ActiveTab   int
	Fingerprint string
	Ask         *AskDialog
	// Status is Claude Code's own report of the tool permission this card answers; Screen is
	// the screen read of the same dialog, when one found it (statusPermissionPrompt).
	Status *StatusPermission
	Screen *InteractivePrompt
}

// Kind is PromptKindPermission unless the card answers a transcript question.
func (p InteractivePrompt) Kind() PromptKind {
	switch {
	case p.Ask == nil:
		return PromptKindPermission
	case p.Ask.review():
		return PromptKindReview
	default:
		return PromptKindQuestion
	}
}

// PendingQuestion holds structured metadata extracted from an unanswered AskUserQuestion / ask_question tool call.
type PendingQuestion struct {
	ToolID    string
	ToolName  string
	Questions []PendingQuestionItem
}

type PendingQuestionItem struct {
	Question    string
	Header      string
	MultiSelect bool
	Options     []PendingQuestionOption
}

type PendingQuestionOption struct {
	Label       string
	Description string
	Preview     string
}

var (
	rePromptNumbered = regexp.MustCompile(`^(\d+)[.)]\s+(.+)$`)
	rePromptCheckbox = regexp.MustCompile(`^(\[[ xX✓✔]\]|[☐☑☒])\s*(.*)$`)
)

// ParseInteractivePrompt parses the permission dialog at the bottom of a live terminal screen
// (terminal.read lines=0). It fails closed (returns ok=false) on fewer than 2 valid options, no ❯
// on an option row, or a question dialog: a question is answered from the transcript
// (readAskDialog), never from rows scraped off the screen.
func ParseInteractivePrompt(screen, harness, statusKind string) (InteractivePrompt, bool) {
	if statusKind == "question" {
		return InteractivePrompt{}, false
	}
	norm := strings.ReplaceAll(screen, "\r\n", "\n")
	rawLines := strings.Split(norm, "\n")
	if len(rawLines) == 0 {
		return InteractivePrompt{}, false
	}

	var (
		opts         []PromptOption
		cursor       = -1
		firstOptLine = -1
		multiSelect  bool
		questionRows bool
		headerLines  []string
	)

	resetBlock := func() {
		opts = nil
		cursor = -1
		firstOptLine = -1
		multiSelect = false
		questionRows = false
		headerLines = nil
	}

	// Scan top-to-bottom, resetting whenever a dialog rule or new prose header starts
	// after an earlier list so scrollback markdown lists/prompts never bleed into the bottom dialog.
	for i, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || isPromptFooterHint(trimmed) {
			continue
		}
		if isTUIStatusChrome(trimmed) {
			// A horizontal rule before the bottom dialog separates scrollback from the active dialog;
			// ignore a trailing bottom border rule if no non-footer content follows.
			if hasMeaningfulLinesAfter(rawLines, i+1) {
				resetBlock()
			}
			continue
		}

		active := false
		body := trimmed
		for _, prefix := range []string{"❯", "›", "→", "▸", ">"} {
			if strings.HasPrefix(body, prefix+" ") || body == prefix {
				active = true
				body = strings.TrimSpace(strings.TrimPrefix(body, prefix))
				break
			}
		}

		keyHint := ""
		if m := rePromptNumbered.FindStringSubmatch(body); m != nil {
			keyHint = m[1]
			body = strings.TrimSpace(m[2])
		}

		checked := false
		hasCheckbox := false
		if m := rePromptCheckbox.FindStringSubmatch(body); m != nil {
			hasCheckbox = true
			multiSelect = true
			mark := m[1]
			checked = strings.ContainsAny(mark, "xX✓✔☑☒")
			body = strings.TrimSpace(m[2])
		}

		isOptionLine := keyHint != "" || hasCheckbox
		if !isOptionLine && firstOptLine >= 0 {
			if isUnnumberedSentinelOption(body) {
				isOptionLine = true
			}
		}
		if !isOptionLine && (isSubmitLabel(body) || (active && isDenyOrCancelLabel(body))) {
			isOptionLine = true
		}

		if isOptionLine && body != "" {
			if firstOptLine < 0 {
				firstOptLine = i
			}
			idx := len(opts)
			if active && cursor < 0 {
				cursor = idx
			}
			needsText, inlineText := classifyNeedsText(body, harness)
			if isSubmitLabel(body) || strings.HasPrefix(strings.ToLower(body), "type something") {
				questionRows = true
			}
			opts = append(opts, PromptOption{
				Index:          idx,
				KeyHint:        keyHint,
				Label:          body,
				Checked:        checked,
				NeedsText:      needsText,
				InlineTextMode: inlineText,
			})
			continue
		}

		// Indented description line immediately under an option row (before footer).
		if firstOptLine >= 0 && len(opts) > 0 && !active {
			leadingSpaces := len(raw) - len(strings.TrimLeft(raw, " \t"))
			if leadingSpaces >= 3 {
				last := &opts[len(opts)-1]
				if last.Description == "" {
					last.Description = trimmed
				} else {
					last.Description += " " + trimmed
				}
				continue
			}
		}

		// Non-option, non-indented prose line arriving after an earlier option list
		// means that earlier list was scrollback prose; begin a fresh dialog candidate.
		if len(opts) > 0 {
			resetBlock()
		}
		headerLines = append(headerLines, trimmed)
	}

	// Without ❯ on one of its rows, Enter would confirm whichever row the dialog's cursor is on.
	if len(opts) < 2 || cursor < 0 {
		return InteractivePrompt{}, false
	}

	// Checkboxes, Submit/Next and "Type something" rows, or a Review header belong to a question dialog.
	if multiSelect || questionRows || strings.Contains(strings.ToLower(strings.Join(headerLines, "\n")), "review your answers") {
		return InteractivePrompt{}, false
	}

	// Assign semantic tones & default key hints.
	for i := range opts {
		if opts[i].KeyHint == "" {
			opts[i].KeyHint = fmt.Sprintf("%d", i+1)
		}
		opts[i].Tone = classifyOptionTone(opts[i].Label, i)
	}

	title, detail := tr().AgentPromptPermissionTitle(), ""
	if len(headerLines) > 0 {
		title, detail = headerLines[0], strings.Join(headerLines[1:], "\n")
	}
	p := InteractivePrompt{
		Harness: harness,
		Title:   title,
		Detail:  detail,
		Cursor:  cursor,
		Options: opts,
	}
	p.Fingerprint = computePromptFingerprint(p)
	return p, true
}

func hasMeaningfulLinesAfter(lines []string, start int) bool {
	for i := start; i < len(lines); i++ {
		tr := strings.TrimSpace(lines[i])
		if tr == "" || isTUIStatusChrome(tr) || isPromptFooterHint(tr) {
			continue
		}
		return true
	}
	return false
}

func isPromptFooterHint(trimmed string) bool {
	low := strings.ToLower(trimmed)
	for _, kw := range []string{
		"to navigate", "to select", "to cancel", "to toggle",
		"to switch", "to confirm", "press enter", "esc to",
		"space to toggle", "tab to switch", "n to add a note",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func isUnnumberedSentinelOption(body string) bool {
	low := strings.ToLower(strings.TrimSpace(body))
	switch low {
	case "next", "submit", "submit answers", "cancel", "other", "other...", "type something", "type something.":
		return true
	}
	return strings.HasPrefix(low, "submit ") || strings.HasPrefix(low, "type something")
}

func isSubmitLabel(body string) bool {
	low := strings.ToLower(strings.TrimSpace(body))
	return low == "next" || low == "submit" || low == "submit answers" || strings.HasPrefix(low, "submit answers")
}

func isDenyOrCancelLabel(body string) bool {
	low := strings.ToLower(strings.TrimSpace(body))
	if low == "no" || low == "deny" || low == "cancel" || low == "reject" || low == "decline" || low == "拒绝" || low == "取消" {
		return true
	}
	for _, prefix := range []string{"no,", "no ", "deny ", "reject ", "decline ", "cancel ", "拒绝"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

func classifyNeedsText(body, harness string) (needsText, inlineText bool) {
	low := strings.ToLower(strings.TrimSpace(body))
	switch {
	case strings.Contains(low, "tell claude what to do"),
		strings.Contains(low, "type something"),
		strings.Contains(low, "type your own"),
		low == "other",
		low == "other...",
		strings.HasPrefix(low, "other:") || strings.HasPrefix(low, "other (") || strings.HasPrefix(low, "其他"):
		inline := harness == "claude" || harness == "pi" || harness == "omp" || strings.Contains(low, "type something") || strings.Contains(low, "tell claude")
		return true, inline
	}
	return false, false
}

func classifyOptionTone(label string, idx int) OptionTone {
	if isDenyOrCancelLabel(label) {
		return ToneDanger
	}
	if idx == 0 {
		return TonePrimary
	}
	return ToneNeutral
}

func computePromptFingerprint(p InteractivePrompt) string {
	var b strings.Builder
	b.WriteString(string(PromptKindPermission))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(p.Title))
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(p.Detail))
	b.WriteByte('|')
	for _, o := range p.Options {
		b.WriteString(strings.TrimSpace(o.Label))
		b.WriteByte('|')
		b.WriteString(strings.TrimSpace(o.Description))
		if o.Checked {
			b.WriteString(":1")
		} else {
			b.WriteString(":0")
		}
		if o.NeedsText {
			b.WriteString(":T")
		}
		b.WriteByte(';')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// ExtractPendingQuestionFromItems scans only the active trailing turn of parsed conversation items
// and returns an unanswered AskUserQuestion / ask_question / ask_user_question tool call, if any.
// It stops at newer user/assistant messages, so a question from an earlier turn never stays
// latched. Within the turn, tools called beside the question (a background command, a quick read)
// can finish while the question still waits, so their results don't end the search; an answered
// or cancelled question has a result of its own.
func ExtractPendingQuestionFromItems(items []ChatTurnItem) (PendingQuestion, bool) {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role == RoleUser || it.Role == RoleAssistant {
			return PendingQuestion{}, false
		}
		if it.Role != RoleToolGroup {
			continue
		}
		for j := len(it.Tools) - 1; j >= 0; j-- {
			tc := it.Tools[j]
			if !isQuestionToolName(tc.Name) {
				continue
			}
			if tc.HasResult {
				return PendingQuestion{}, false
			}
			pq := parsePendingQuestionJSON(tc.ID, tc.Name, tc.RawInput)
			if len(pq.Questions) > 0 {
				return pq, true
			}
			return PendingQuestion{
				ToolID:   tc.ID,
				ToolName: tc.Name,
			}, true
		}
	}
	return PendingQuestion{}, false
}

func parsePendingQuestionJSON(toolID, toolName, raw string) PendingQuestion {
	out := PendingQuestion{ToolID: toolID, ToolName: toolName}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	var payload struct {
		Questions []struct {
			Question      string            `json:"question"`
			Header        string            `json:"header"`
			MultiSelect   bool              `json:"multiSelect"`
			IsMultiSelect bool              `json:"is_multi_select"`
			Options       []json.RawMessage `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return out
	}
	for _, q := range payload.Questions {
		item := PendingQuestionItem{
			Question:    strings.TrimSpace(q.Question),
			Header:      strings.TrimSpace(q.Header),
			MultiSelect: q.MultiSelect || q.IsMultiSelect,
		}
		for _, rawOpt := range q.Options {
			var strOpt string
			if json.Unmarshal(rawOpt, &strOpt) == nil {
				if s := strings.TrimSpace(strOpt); s != "" {
					item.Options = append(item.Options, PendingQuestionOption{Label: s})
				}
				continue
			}
			var objOpt struct {
				Label       string `json:"label"`
				Description string `json:"description"`
				Preview     string `json:"preview"`
			}
			if json.Unmarshal(rawOpt, &objOpt) == nil && strings.TrimSpace(objOpt.Label) != "" {
				item.Options = append(item.Options, PendingQuestionOption{
					Label:       strings.TrimSpace(objOpt.Label),
					Description: strings.TrimSpace(objOpt.Description),
					Preview:     objOpt.Preview,
				})
			}
		}
		if item.Question != "" || len(item.Options) > 0 {
			out.Questions = append(out.Questions, item)
		}
	}
	return out
}

// PromptTransport is the minimal RPC subset needed by DriveInteractivePrompt (satisfied by *Client).
type PromptTransport interface {
	Get(ctx context.Context, addr string) (hc.Terminal, error)
	Read(ctx context.Context, addr string, lines int) (hc.ReadResult, error)
	Keys(ctx context.Context, addr string, keys ...string) (hc.KeysResult, error)
	SendForced(ctx context.Context, addr, text string) (hc.SendResult, error)
}

// PromptSubmitRequest describes a user action against a live InteractivePrompt.
type PromptSubmitRequest struct {
	Expected        InteractivePrompt
	OptionIndex     int    // target option for single-select / permission / review
	SelectedIndices []int  // multiSelect: the options to leave ticked before moving on
	CustomText      string // optional free-text for NeedsText ("Type something." / Claude option 3)
	RequireBlocked  bool   // enforce live terminal.StateWord() == "blocked"
}

// DriveInteractivePrompt safely re-verifies the remote terminal state and live screen
// fingerprint before sending exact navigation, toggle, text, or confirmation inputs.
func DriveInteractivePrompt(ctx context.Context, pt PromptTransport, addr string, req PromptSubmitRequest) error {
	if pt == nil {
		return errors.New(tr().AgentErrNotConnected())
	}
	if req.Expected.Ask != nil {
		return driveAsk(ctx, pt, addr, *req.Expected.Ask, req)
	}
	if req.Expected.Status != nil {
		return driveStatusPermission(ctx, pt, addr, req)
	}
	latest, err := pt.Get(ctx, addr)
	if err != nil {
		return err
	}
	if latest.Finished() {
		return errors.New(tr().AgentErrSessionEnded())
	}
	if req.RequireBlocked && !CanInlineApprove(latest) {
		return errors.New(tr().AgentErrStateChanged())
	}

	rr, err := pt.Read(ctx, addr, 0)
	if err != nil {
		return err
	}
	statusKind := ""
	if latest.Status != nil {
		statusKind = latest.Status.Kind
	}
	harness := req.Expected.Harness
	if harness != "" && DetectHarnessKind(latest) != harness {
		return errors.New(tr().AgentErrProgramChanged())
	}
	if harness == "" {
		harness = DetectHarnessKind(latest)
	}
	live, ok := ParseInteractivePrompt(rr.Text, harness, statusKind)
	if !ok {
		return errors.New(tr().AgentErrScreenMoved())
	}
	if req.Expected.Fingerprint != "" && live.Fingerprint != req.Expected.Fingerprint {
		return errors.New(tr().AgentErrOptionsChanged())
	}

	// Single choice: move ❯ to the option and confirm it.
	if req.OptionIndex < 0 || req.OptionIndex >= len(live.Options) {
		return errors.New(tr().AgentErrOptionGone())
	}
	targetOpt := live.Options[req.OptionIndex]
	if req.OptionIndex < len(req.Expected.Options) {
		wantLbl := strings.ToLower(strings.TrimSpace(req.Expected.Options[req.OptionIndex].Label))
		gotLbl := strings.ToLower(strings.TrimSpace(targetOpt.Label))
		if wantLbl != "" && gotLbl != wantLbl {
			return errors.New(tr().AgentErrOptionTextChanged())
		}
	}

	var moveKeys []string
	for cur := live.Cursor; cur < req.OptionIndex; cur++ {
		moveKeys = append(moveKeys, "down")
	}
	for cur := live.Cursor; cur > req.OptionIndex; cur-- {
		moveKeys = append(moveKeys, "up")
	}

	if targetOpt.NeedsText {
		custom := strings.TrimSpace(req.CustomText)
		if custom == "" {
			if targetOpt.Tone == ToneDanger {
				_, err := pt.Keys(ctx, addr, "esc")
				return err
			}
			return errors.New(tr().AgentErrNeedCustomText())
		}
		if !targetOpt.InlineTextMode {
			moveKeys = append(moveKeys, "enter")
		}
		if len(moveKeys) > 0 {
			if _, err := pt.Keys(ctx, addr, moveKeys...); err != nil {
				return err
			}
		}
		_, err := pt.SendForced(ctx, addr, custom)
		return err
	}

	moveKeys = append(moveKeys, "enter")
	_, err = pt.Keys(ctx, addr, moveKeys...)

	return err
}
