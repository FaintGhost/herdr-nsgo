package main

import (
	"strings"
	"testing"
	"time"
)

const codexListingFixture = "T\t1797507558\t02:21\n" +
	"M\t1797507439\t/h/.codex/sessions/2026/12/17/rollout-2026-12-17T11-37-08-01a283ca-b209-7ec1-94ca-a34b6fc851c7.jsonl\n" +
	"F\t/h/.codex/sessions/2026/12/17/rollout-2026-12-17T11-37-08-01a283ca-b209-7ec1-94ca-a34b6fc851c7.jsonl\twrite a haiku about rivers\n" +
	"N\t/h/.codex/sessions/2026/12/17/rollout-2026-12-17T11-37-08-01a283ca-b209-7ec1-94ca-a34b6fc851c7.jsonl\t{\"id\":\"01a283ca-b209-7ec1-94ca-a34b6fc851c7\",\"thread_name\":\"Rivers haiku\"}\n" +
	"M\t1797507436\t/h/.codex/sessions/2026/12/17/rollout-2026-12-17T11-37-08-01a283ca-b1bd-7070-a419-6a9110f302f9.jsonl\n" +
	"F\t/h/.codex/sessions/2026/12/17/rollout-2026-12-17T11-37-08-01a283ca-b1bd-7070-a419-6a9110f302f9.jsonl\tplease list the files in this folder\\nand say \\\"done\\\n" +
	"M\t1797507437\t/h/.codex/sessions/2026/12/17/rollout-sub.jsonl\n" +
	"X\t/h/.codex/sessions/2026/12/17/rollout-sub.jsonl\n"

const (
	cxRivers = "/h/.codex/sessions/2026/12/17/rollout-2026-12-17T11-37-08-01a283ca-b209-7ec1-94ca-a34b6fc851c7.jsonl"
	cxFiles  = "/h/.codex/sessions/2026/12/17/rollout-2026-12-17T11-37-08-01a283ca-b1bd-7070-a419-6a9110f302f9.jsonl"
)

func TestParseCodexListing(t *testing.T) {
	certain, rolls := parseCodexListing(codexListingFixture)
	if certain != "" || len(rolls) != 3 {
		t.Fatalf("certain=%q rolls=%d", certain, len(rolls))
	}
	if rolls[0].name != "Rivers haiku" || rolls[0].first != "write a haiku about rivers" {
		t.Fatalf("rivers: %+v", rolls[0])
	}
	if rolls[1].first != "please list the files in this folder\nand say \"done" {
		t.Fatalf("cut escape not decoded: %q", rolls[1].first)
	}
	if !rolls[2].sub {
		t.Fatal("sub-agent rollout not marked")
	}
	if c, _ := parseCodexListing("S\t/x.jsonl\n" + codexListingFixture); c != "/x.jsonl" {
		t.Fatalf("certain=%q", c)
	}
}

func TestPickCodexRollout(t *testing.T) {
	_, rolls := parseCodexListing(codexListingFixture)
	opened := uint64(time.Unix(1797507417, 0).UnixMilli()) // both panes opened before either rollout was written
	noScreen := func() string { return "" }

	t.Run("title names the thread", func(t *testing.T) {
		got, _, miss := pickCodexRollout(rolls, opened, time.Time{}, nil, "⠼ please list the files in this folder | cxwork", noScreen)
		if got != cxFiles {
			t.Fatalf("got %q miss %+v", got, miss)
		}
		got, _, _ = pickCodexRollout(rolls, opened, time.Time{}, nil, "Rivers haiku | cxwork", noScreen)
		if got != cxRivers {
			t.Fatalf("by name: got %q", got)
		}
	})
	t.Run("cut-off title", func(t *testing.T) {
		got, _, _ := pickCodexRollout(rolls, opened, time.Time{}, nil, "⠋ please list the fil… | cxwork", noScreen)
		if got != cxFiles {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("screen shows what was typed", func(t *testing.T) {
		screen := func() string { return "› write a haiku\n  about rivers\n\n• Working (3s)" }
		got, _, _ := pickCodexRollout(rolls, opened, time.Time{}, nil, "cxwork", screen)
		if got != cxRivers {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("another pane already shows one", func(t *testing.T) {
		got, _, _ := pickCodexRollout(rolls, opened, time.Time{}, map[string]bool{cxRivers: true}, "cxwork", noScreen)
		if got != cxFiles {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("nothing tells them apart: the user picks", func(t *testing.T) {
		got, _, miss := pickCodexRollout(rolls, opened, time.Time{}, nil, "cxwork", noScreen)
		if got != "" || miss.Kind != MissAmbiguous || miss.Candidates != 2 || len(miss.Choices) != 2 {
			t.Fatalf("got %q miss %+v", got, miss)
		}
		if miss.Choices[0].Path != cxRivers || miss.Choices[0].Label != "Rivers haiku" || miss.Choices[0].Format != FormatCodex {
			t.Fatalf("newest first, named: %+v", miss.Choices[0])
		}
		if !strings.HasPrefix(miss.Choices[1].Label, "please list the files") {
			t.Fatalf("first message as label: %+v", miss.Choices[1])
		}
	})
	t.Run("only one written since the pane opened", func(t *testing.T) {
		late := uint64(time.Unix(1797507439, 0).UnixMilli())
		got, _, _ := pickCodexRollout(rolls, late, time.Time{}, nil, "cxwork", noScreen)
		if got != cxRivers {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("a resumed thread, older than the pane, named in the title", func(t *testing.T) {
		late := uint64(time.Unix(1797507439, 0).UnixMilli()) // only Rivers was written since
		got, sure, miss := pickCodexRollout(rolls, late, time.Time{}, map[string]bool{cxFiles: true}, "please list the files in this folder | cxwork", noScreen)
		if got != cxFiles || !sure {
			t.Fatalf("got %q sure=%v miss %+v", got, sure, miss)
		}
	})
	t.Run("the one fresh rollout is another thread than the title names", func(t *testing.T) {
		late := uint64(time.Unix(1797507439, 0).UnixMilli())
		got, _, miss := pickCodexRollout(rolls, late, time.Time{}, nil, "Some other thread | cxwork", noScreen)
		if got != "" || miss.Kind != MissAmbiguous || len(miss.Choices) != 2 {
			t.Fatalf("got %q miss %+v", got, miss)
		}
	})
	t.Run("a guess by times is not sure", func(t *testing.T) {
		late := uint64(time.Unix(1797507439, 0).UnixMilli())
		if got, sure, _ := pickCodexRollout(rolls, late, time.Time{}, nil, "cxwork", noScreen); got != cxRivers || sure {
			t.Fatalf("got %q sure=%v", got, sure)
		}
	})
	t.Run("text on screen that was not typed there does not count", func(t *testing.T) {
		screen := func() string { return "• spawned a helper: write a haiku about rivers\n› something else" }
		if got, _, _ := pickCodexRollout(rolls, opened, time.Time{}, nil, "cxwork", screen); got != "" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("sub-agent rollouts never count", func(t *testing.T) {
		only := []codexRollout{rolls[2]}
		if got, _, miss := pickCodexRollout(only, opened, time.Time{}, nil, "", noScreen); got != "" || miss.Kind != MissNotStarted {
			t.Fatalf("got %q miss %+v", got, miss)
		}
	})
}

func TestStableTitle(t *testing.T) {
	for in, want := range map[string]string{
		"⠼ please list | cxwork": "please list | cxwork",
		"✳ Fix the build":        "Fix the build",
		"cxwork":                 "cxwork",
		"":                       "",
	} {
		if got := stableTitle(in); got != want {
			t.Errorf("stableTitle(%q) = %q, want %q", in, got, want)
		}
	}
	if codexTitleTopic("⠸ write a haiku | my | dir") != "write a haiku | my" {
		t.Error("topic keeps everything before the folder")
	}
	if codexTitleTopic("cxwork") != "" {
		t.Error("a title of only the folder names no thread")
	}
}

func TestCodexInjectedContextHidden(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-12-18T00:44:29.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>\n  <cwd>/tmp/demo</cwd>\n  <shell>bash</shell>\n</environment_context>"}]}}`,
		`{"timestamp":"2026-12-18T00:44:29.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /tmp/demo\n\n<INSTRUCTIONS>be brief</INSTRUCTIONS>"}]}}`,
		`{"timestamp":"2026-12-18T00:44:30.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"整理一下发布说明"}]}}`,
	}
	var users []string
	for _, it := range parseCodexJSONLAt(lines, 1) {
		if it.Role == RoleUser {
			users = append(users, it.Text)
		}
	}
	if len(users) != 1 || users[0] != "整理一下发布说明" {
		t.Fatalf("users = %q", users)
	}
}
