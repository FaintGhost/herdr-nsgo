package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// permTerm is a terminal whose program reports a blocked permission with msg.
func permTerm(app, msg string) hc.Terminal {
	return hc.Terminal{State: "live", Argv: []string{"claude"}, Status: &hc.Status{App: app, State: "blocked", Kind: "permission", Msg: msg}}
}

func readPermFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/permission/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Claude Code 2.1.351 reports its own tool permissions as "approve <Tool>: <target>" (measured
// on Bash, Write, Update and Fetch). A plan approval, another program, or any other state is
// not such a report.
func TestStatusPermissionReadsClaudeCodesOwnReport(t *testing.T) {
	for msg, want := range map[string]StatusPermission{
		"approve Bash: touch /tmp/claude/demo/perm-demo.txt": {Tool: "Bash", Target: "touch /tmp/claude/demo/perm-demo.txt"},
		"approve Update: /tmp/claude/demo/edit-demo.txt":     {Tool: "Update", Target: "/tmp/claude/demo/edit-demo.txt"},
		"approve Fetch: https://example.com/":                {Tool: "Fetch", Target: "https://example.com/"},
		"approve mcp__notes__save: Save the demo note":       {Tool: "mcp__notes__save", Target: "Save the demo note"},
	} {
		got, ok := ParseStatusPermission(permTerm("claude-code", msg))
		if !ok || got.Tool != want.Tool || got.Target != want.Target || got.Msg != msg {
			t.Fatalf("%q: got %+v %v", msg, got, ok)
		}
	}
	for name, term := range map[string]hc.Terminal{
		"plan approval": permTerm("claude-code", "approve plan"),
		"other program": permTerm("codex", "approve Bash: ls"),
		"no message":    permTerm("claude-code", ""),
		"question":      {State: "live", Status: &hc.Status{App: "claude-code", State: "blocked", Kind: "question", Msg: "approve Bash: ls"}},
		"working":       {State: "live", Status: &hc.Status{App: "claude-code", State: "working", Kind: "permission", Msg: "approve Bash: ls"}},
		"no status":     {State: "live", Argv: []string{"claude"}},
	} {
		if _, ok := ParseStatusPermission(term); ok {
			t.Fatalf("%s: read as a tool permission", name)
		}
	}
}

// With no screen read at all, the card has Allow and Deny and the report's target.
func TestStatusPermissionCardNeedsNoScreen(t *testing.T) {
	sp, _ := ParseStatusPermission(permTerm("claude-code", "approve Bash: touch /tmp/claude/demo/perm-demo.txt"))
	p := statusPermissionPrompt(sp, nil)
	if p.Kind() != PromptKindPermission || p.Detail != sp.Target || p.Title != tr().AgentPromptApproveTool("Bash") {
		t.Fatalf("card %+v", p)
	}
	if len(p.Options) != 2 || p.Options[0].KeyHint != "1" || p.Options[1].Tone != ToneDanger || p.Options[1].KeyHint != "esc" {
		t.Fatalf("options %+v", p.Options)
	}
	for allow, want := range map[bool]int{true: 0, false: 1} {
		r, err := inlineApprovalRequest(p, allow)
		if err != nil || r.OptionIndex != want {
			t.Fatalf("inline %v: %+v %v", allow, r, err)
		}
	}
}

// A screen read of the same dialog adds the choices only it shows, between Allow and Deny; a
// read of another dialog adds nothing.
func TestStatusPermissionCardAddsTheScreensOtherChoices(t *testing.T) {
	bash, ok := ParseInteractivePrompt(readPermFixture(t, "claude-2.1.351-bash.screen.txt"), "claude", "permission")
	if !ok {
		t.Fatal("bash fixture did not parse")
	}
	sp, _ := ParseStatusPermission(permTerm("claude-code", "approve Bash: touch /tmp/claude/demo/perm-demo.txt"))
	p := statusPermissionPrompt(sp, &bash)
	var labels []string
	for _, o := range p.Options {
		labels = append(labels, o.Label)
	}
	if len(p.Options) != 4 || !p.Options[1].FromScreen || p.Options[1].ScreenIndex != 1 || !p.Options[2].FromScreen || p.Options[2].ScreenIndex != 2 {
		t.Fatalf("options %q %+v", labels, p.Options)
	}
	if p.Options[0].FromScreen || p.Options[3].FromScreen || p.Options[3].Tone != ToneDanger {
		t.Fatalf("allow/deny %+v", p.Options)
	}

	write, ok := ParseInteractivePrompt(readPermFixture(t, "claude-2.1.351-write.screen.txt"), "claude", "permission")
	if !ok {
		t.Fatal("write fixture did not parse")
	}
	if got := statusPermissionPrompt(sp, &write); got.Screen != nil || len(got.Options) != 2 {
		t.Fatalf("another dialog's choices joined the card: %+v", got.Options)
	}
	spw, _ := ParseStatusPermission(permTerm("claude-code", "approve Write: /tmp/claude/demo/notes-demo.md"))
	if got := statusPermissionPrompt(spw, &write); got.Screen == nil || len(got.Options) != 3 {
		t.Fatalf("write dialog by its file's name: %+v", got.Options)
	}
}

// statusTransport reports a permission until a key arrives, then what follows.
type statusTransport struct {
	fakePromptTransport
	after *hc.Terminal
}

func (s *statusTransport) Keys(ctx context.Context, addr string, keys ...string) (hc.KeysResult, error) {
	r, err := s.fakePromptTransport.Keys(ctx, addr, keys...)
	if s.after != nil {
		s.term = *s.after
	}
	return r, err
}

func (s *statusTransport) Get(context.Context, string) (hc.Terminal, error) { return s.term, nil }

func TestStatusPermissionAnswersByItsFixedKeys(t *testing.T) {
	permissionPollEvery, permissionWaitFor = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { permissionPollEvery, permissionWaitFor = 150*time.Millisecond, 3*time.Second })
	bash := readPermFixture(t, "claude-2.1.351-bash.screen.txt")
	msg := "approve Bash: touch /tmp/claude/demo/perm-demo.txt"
	sp, _ := ParseStatusPermission(permTerm("claude-code", msg))
	p := statusPermissionPrompt(sp, nil)
	working := hc.Terminal{State: "live", Status: &hc.Status{App: "claude-code", State: "working"}}

	for i, want := range map[int]string{0: "1", 1: "esc"} {
		tr := &statusTransport{fakePromptTransport: fakePromptTransport{screen: bash, term: permTerm("claude-code", msg)}, after: &working}
		err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{Expected: p, OptionIndex: i, RequireBlocked: true})
		if err != nil || len(tr.keysSent) != 1 || !slices.Equal(tr.keysSent[0], []string{want}) {
			t.Fatalf("option %d: keys %v err %v", i, tr.keysSent, err)
		}
	}

	// The next call asks the same thing: a new report counts as moving on.
	ms1, ms2 := uint64(1), uint64(2)
	again := permTerm("claude-code", msg)
	again.StatusMS = &ms2
	first := permTerm("claude-code", msg)
	first.StatusMS = &ms1
	tr := &statusTransport{fakePromptTransport: fakePromptTransport{screen: bash, term: first}, after: &again}
	if err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{Expected: p, OptionIndex: 0}); err != nil {
		t.Fatal("same request reported anew:", err)
	}

	// Another dialog now: nothing is pressed.
	tr = &statusTransport{fakePromptTransport: fakePromptTransport{screen: bash, term: permTerm("claude-code", "approve Bash: rm -r /tmp/claude/demo")}}
	if err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{Expected: p, OptionIndex: 0}); err == nil || len(tr.keysSent) != 0 {
		t.Fatalf("pressed on another dialog: %v %v", tr.keysSent, err)
	}

	// The key went out but Claude Code still asks the same: say so.
	tr = &statusTransport{fakePromptTransport: fakePromptTransport{screen: bash, term: permTerm("claude-code", msg)}}
	if err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{Expected: p, OptionIndex: 0}); !errors.Is(err, errPermissionNoEffect) {
		t.Fatalf("no effect not reported: %v", err)
	}
}

// A choice only the screen shows goes through the screen read it came from.
func TestStatusPermissionScreenChoiceUsesTheScreen(t *testing.T) {
	permissionPollEvery, permissionWaitFor = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { permissionPollEvery, permissionWaitFor = 150*time.Millisecond, 3*time.Second })
	screen := readPermFixture(t, "claude-2.1.351-bash.screen.txt")
	bash, _ := ParseInteractivePrompt(screen, "claude", "permission")
	msg := "approve Bash: touch /tmp/claude/demo/perm-demo.txt"
	sp, _ := ParseStatusPermission(permTerm("claude-code", msg))
	p := statusPermissionPrompt(sp, &bash)
	done := hc.Terminal{State: "live", Argv: []string{"claude"}, Status: &hc.Status{App: "claude-code", State: "done"}}
	tr := &statusTransport{fakePromptTransport: fakePromptTransport{term: permTerm("claude-code", msg), screen: screen}, after: &done}
	if err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{Expected: p, OptionIndex: 1}); err != nil {
		t.Fatal(err)
	}
	if len(tr.keysSent) != 1 || !slices.Equal(tr.keysSent[0], []string{"down", "enter"}) {
		t.Fatalf("keys %v", tr.keysSent)
	}
}

func TestPendingToolTargetGivesTheWholeCommand(t *testing.T) {
	long := "printf 'demo line one' > /tmp/claude/demo/a.txt && printf 'demo line two' > /tmp/claude/demo/b.txt"
	items := []ChatTurnItem{
		{Role: RoleUser},
		{Role: RoleToolGroup, Tools: []ChatToolCall{
			{ID: "t0", Name: "Bash", RawInput: `{"command":"ls"}`, HasResult: true},
			{ID: "t1", Name: "Bash", RawInput: `{"command":"` + long + `","description":"Write the demo files"}`},
		}},
	}
	sp := StatusPermission{Tool: "Bash", Target: long[:40] + "…"}
	if got := pendingToolTarget(items, sp); got != long {
		t.Fatalf("got %q", got)
	}
	if got := pendingToolTarget(items, StatusPermission{Tool: "Bash", Target: "rm"}); got != "" {
		t.Fatalf("matched another call: %q", got)
	}
}

// drawTransport shows Claude Code's waiting screen for the first reads, then the dialog.
type drawTransport struct {
	statusTransport
	waiting int
}

func (d *drawTransport) Read(ctx context.Context, addr string, n int) (hc.ReadResult, error) {
	if d.waiting > 0 {
		d.waiting--
		return hc.ReadResult{Text: "❯ 建文件\n\n  Waiting for permission…\n\n❯ "}, nil
	}
	return d.statusTransport.Read(ctx, addr, n)
}

func TestStatusPermissionWaitsForItsDialog(t *testing.T) {
	permissionPollEvery, permissionWaitFor, permissionDrawWait, permissionDrawnSettle = time.Millisecond, 50*time.Millisecond, 100*time.Millisecond, time.Millisecond
	t.Cleanup(func() {
		permissionPollEvery, permissionWaitFor, permissionDrawWait, permissionDrawnSettle = 150*time.Millisecond, 3*time.Second, 4*time.Second, 250*time.Millisecond
	})
	msg := "approve Bash: touch /tmp/claude/demo/perm-demo.txt"
	sp, _ := ParseStatusPermission(permTerm("claude-code", msg))
	p := statusPermissionPrompt(sp, nil)
	working := hc.Terminal{State: "live", Status: &hc.Status{App: "claude-code", State: "working"}}
	bash := readPermFixture(t, "claude-2.1.351-bash.screen.txt")

	// Drawn after a few looks: the key goes then.
	tr := &drawTransport{statusTransport: statusTransport{fakePromptTransport: fakePromptTransport{screen: bash, term: permTerm("claude-code", msg)}, after: &working}, waiting: 3}
	if err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{Expected: p, OptionIndex: 0, RequireBlocked: true}); err != nil || len(tr.keysSent) != 1 || tr.waiting != 0 {
		t.Fatalf("keys %v err %v waiting %d", tr.keysSent, err, tr.waiting)
	}

	// Never drawn: nothing is typed, neither "1" into the input box nor Esc into the turn.
	for i := range 2 {
		tr = &drawTransport{statusTransport: statusTransport{fakePromptTransport: fakePromptTransport{screen: bash, term: permTerm("claude-code", msg)}, after: &working}, waiting: 1 << 20}
		if err := DriveInteractivePrompt(context.Background(), tr, "t1", PromptSubmitRequest{Expected: p, OptionIndex: i, RequireBlocked: true}); err == nil || len(tr.keysSent) != 0 {
			t.Fatalf("option %d pressed with no dialog drawn: %v %v", i, tr.keysSent, err)
		}
	}
}
