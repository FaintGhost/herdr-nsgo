package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
)

type fakePromptTransport struct {
	term       hc.Terminal
	screen     string
	keysSent   [][]string
	forcedSent []string
	onAction   func()
}

func (f *fakePromptTransport) Get(_ context.Context, _ string) (hc.Terminal, error) {
	return f.term, nil
}

func (f *fakePromptTransport) Read(_ context.Context, _ string, _ int) (hc.ReadResult, error) {
	return hc.ReadResult{Text: f.screen}, nil
}

func (f *fakePromptTransport) Keys(_ context.Context, _ string, keys ...string) (hc.KeysResult, error) {
	f.keysSent = append(f.keysSent, append([]string(nil), keys...))
	if f.onAction != nil {
		f.onAction()
	}
	return hc.KeysResult{}, nil
}

func (f *fakePromptTransport) SendForced(_ context.Context, _ string, text string) (hc.SendResult, error) {
	f.forcedSent = append(f.forcedSent, text)
	if f.onAction != nil {
		f.onAction()
	}
	return hc.SendResult{}, nil
}

func TestInlineApprovalOnlyOnce(t *testing.T) {
	p, ok := ParseInteractivePrompt("Edit file\nReceipt.txt\n❯ 1. Always allow\n  2. No\n  3. Allow once", "codex", "permission")
	if !ok {
		t.Fatal("invalid fixture")
	}
	for allow, want := range map[bool]int{true: 2, false: 1} {
		r, err := inlineApprovalRequest(p, allow)
		if err != nil || r.OptionIndex != want || !r.RequireBlocked {
			t.Fatal("unsafe approval option", r, err)
		}
	}
	p.Options = p.Options[:2]
	if _, err := inlineApprovalRequest(p, true); err == nil {
		t.Fatal("accepted a permanent grant")
	}
	if _, err := inlineApprovalRequest(InteractivePrompt{}, true); err == nil {
		t.Fatal("approved unknown dialog")
	}
}

func TestPermissionTargetChanged(t *testing.T) {
	const original = "Edit file\n  receipt.txt\n❯ 1. Yes\n  2. No"
	p, ok := ParseInteractivePrompt(original, "codex", "permission")
	if !ok {
		t.Fatal("invalid fixture")
	}
	for _, tc := range []struct{ name, screen, kind, app string }{
		{"different-file", strings.ReplaceAll(original, "receipt.txt", "another.txt"), "permission", "codex"},
		{"different-case", strings.ReplaceAll(original, "receipt.txt", "Receipt.txt"), "permission", "codex"},
		{"another-dialog", original, "auth", "codex"},
		{"another-agent", original, "permission", "claude"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &fakePromptTransport{term: hc.Terminal{Status: &hc.Status{App: tc.app, Kind: tc.kind, State: "blocked"}}, screen: tc.screen}
			err := DriveInteractivePrompt(t.Context(), tr, "t1", PromptSubmitRequest{Expected: p, RequireBlocked: true, OptionIndex: 0})
			if err == nil || len(tr.keysSent) > 0 {
				t.Fatalf("approved changed request: %v", tr.keysSent)
			}
		})
	}
}

func TestDrivePromptSingleOptionCursorDeltaAndFingerprintGuard(t *testing.T) {
	agyScreen := strings.Join([]string{
		"Tool execution requires confirmation",
		"run_command: git push origin main",
		"❯ 1. Allow once",
		"  2. Allow for this session",
		"  3. Always allow (save to config)",
		"  4. Deny",
		"↑/↓ to navigate · Enter to select · Esc to cancel",
	}, "\n")
	parsed, ok := ParseInteractivePrompt(agyScreen, "antigravity", "permission")
	if !ok {
		t.Fatal("failed to parse Agy screen")
	}

	tr := &fakePromptTransport{
		term:   hc.Terminal{Address: "t1", State: "blocked", Status: &hc.Status{State: "blocked", Kind: "permission", App: "antigravity"}},
		screen: agyScreen,
	}

	// Select option 3 (index 2: Always allow) -> down, down, enter.
	err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{
		Expected:    parsed,
		OptionIndex: 2,
	})
	if err != nil {
		t.Fatalf("DriveInteractivePrompt failed: %v", err)
	}
	flat := flattenKeyBatches(tr.keysSent)
	want := []string{"down", "down", "enter"}
	if !slices.Equal(flat, want) {
		t.Fatalf("expected keys %v, got %v", want, flat)
	}

	// Now mutate screen -> fingerprint guard MUST abort and send zero keys!
	tr.keysSent = nil
	tr.screen = strings.ReplaceAll(agyScreen, "Always allow (save to config)", "Different option")
	err = DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{
		Expected:    parsed,
		OptionIndex: 2,
	})
	if err == nil {
		t.Fatal("expected error when screen fingerprint drifted")
	}
	if len(tr.keysSent) != 0 {
		t.Fatalf("expected zero keys sent after drift, got %v", tr.keysSent)
	}
}

func TestDrivePromptInlineNeedsTextSendsForcedTextWithoutBlankEnter(t *testing.T) {
	claudeScreen := strings.Join([]string{
		"Bash command",
		"  npm install",
		"Do you want to proceed?",
		"❯ 1. Yes",
		"  2. Yes, and don't ask again for npm commands",
		"  3. No, and tell Claude what to do differently (esc)",
	}, "\n")
	parsed, ok := ParseInteractivePrompt(claudeScreen, "claude", "permission")
	if !ok {
		t.Fatal("failed to parse Claude screen")
	}

	tr := &fakePromptTransport{
		term:   hc.Terminal{Address: "t1", State: "blocked", Status: &hc.Status{State: "blocked", Kind: "permission", App: "claude"}},
		screen: claudeScreen,
	}
	err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{
		Expected:    parsed,
		OptionIndex: 2,
		CustomText:  "use pnpm instead",
	})
	if err != nil {
		t.Fatalf("DriveInteractivePrompt custom text failed: %v", err)
	}
	flat := flattenKeyBatches(tr.keysSent)
	// Must move down twice WITHOUT pressing Enter before typing!
	wantKeys := []string{"down", "down"}
	if !slices.Equal(flat, wantKeys) {
		t.Fatalf("expected keys %v (no blank enter), got %v", wantKeys, flat)
	}
	if !slices.Equal(tr.forcedSent, []string{"use pnpm instead"}) {
		t.Fatalf("expected SendForced with custom text, got %v", tr.forcedSent)
	}
}

func flattenKeyBatches(batches [][]string) []string {
	var out []string
	for _, b := range batches {
		out = append(out, b...)
	}
	return out
}
