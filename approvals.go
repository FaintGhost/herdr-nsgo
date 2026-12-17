package main

import (
	"errors"
	"strings"

	"github.com/herdr/herdr-nsgo/hc"
)

func inlineApprovalRequest(p InteractivePrompt, allow bool) (PromptSubmitRequest, error) {
	if p.Status != nil && len(p.Options) >= 2 {
		// statusPermissionPrompt: Allow first, Deny last.
		i := 0
		if !allow {
			i = len(p.Options) - 1
		}
		return PromptSubmitRequest{Expected: p, OptionIndex: i, RequireBlocked: true}, nil
	}
	if p.Fingerprint != "" && p.Kind() == PromptKindPermission {
		for i, o := range p.Options {
			if allow {
				switch strings.ToLower(strings.TrimSpace(o.Label)) {
				case "yes", "yes, proceed (y)", "yes, proceed", "allow", "allow once", "允许", "仅允许一次":
				default:
					continue
				}
			} else if o.Tone != ToneDanger {
				continue
			}
			return PromptSubmitRequest{Expected: p, OptionIndex: i, RequireBlocked: true}, nil
		}
	}
	return PromptSubmitRequest{}, errors.New(tr().AgentErrNoSingleApproval())

}

// ApprovalAction identifies an inline approval adapter's key sequences.
type ApprovalAction struct {
	AllowKeys []string
	DenyKeys  []string
}

// verifiedApprovalAdapters maps normalized Status.App names to conservative key sequences
// for OSC 7501 blocked+permission dialogs. Unlisted apps MUST degrade to "进终端处理".
var verifiedApprovalAdapters = map[string]ApprovalAction{
	"claude":          {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
	"claude-code":     {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
	"codex":           {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
	"pi":              {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
	"omp":             {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
	"antigravity":     {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
	"antigravity-cli": {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
	"agy":             {AllowKeys: []string{"enter"}, DenyKeys: []string{"esc"}},
}

func approvalAdapterKey(t hc.Terminal) string {
	if t.Status == nil {
		return ""
	}
	if app := strings.ToLower(strings.TrimSpace(t.Status.App)); app != "" {
		return app
	}
	return DetectHarnessKind(t)
}

// CanInlineApprove reports whether t is eligible for one-tap inline Approve/Deny buttons:
// strictly blocked + permission + verified Status.App whitelist.
func CanInlineApprove(t hc.Terminal) bool {
	if t.StateWord() != "blocked" || t.Status == nil {
		return false
	}
	if t.Status.Kind != "permission" {
		return false
	}
	_, ok := verifiedApprovalAdapters[approvalAdapterKey(t)]
	return ok
}

// ApproveKeys returns the verified key sequence for allow/deny, or (_, false) if not whitelisted.
func ApproveKeys(t hc.Terminal, allow bool) ([]string, bool) {
	if !CanInlineApprove(t) {
		return nil, false
	}
	act := verifiedApprovalAdapters[approvalAdapterKey(t)]
	if allow {
		return append([]string(nil), act.AllowKeys...), true
	}
	return append([]string(nil), act.DenyKeys...), true
}
