package main

import (
	"os"
	"testing"
)

// Claude Code 2.1.352 reports a question before it draws the dialog; until the dialog is on
// screen the app keeps reading it.
func TestPromptScreenDrawn(t *testing.T) {
	waiting := "● 动手前先确认几件事。\n\n  Waiting for permission…\n──────────\n❯ \n──────────\n  ⏸ manual mode on · esc to interrupt\n"
	if promptScreenDrawn(waiting, "question", false) {
		t.Fatal("the prompt line alone is not a question dialog")
	}
	if promptScreenDrawn(waiting, "permission", false) {
		t.Fatal("no permission dialog is drawn yet")
	}
	if !promptScreenDrawn(waiting, "permission", true) {
		t.Fatal("a permission card that parsed is drawn")
	}
	for _, f := range []string{"testdata/askq/claude-2.1.351-question.screen.txt", "testdata/askq/claude-2.1.351-review.screen.txt"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !promptScreenDrawn(string(raw), "question", false) {
			t.Fatalf("%s: the dialog is drawn", f)
		}
	}
}
