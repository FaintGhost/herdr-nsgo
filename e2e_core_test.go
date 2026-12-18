package main

import (
	"testing"
	"time"
)

// These tests drive the app against the real core with plain shells: what they check does not
// depend on any agent.

// A terminal changes its title; the app's copy of the terminal follows.
func TestE2ETitleFollowsTerminal(t *testing.T) {
	knownIssue(t, "the app drops the core's title events (hc 0.1.23 sends {\"title\": \"…\"}, the app reads a bare string), so a title only changes in the app when some other event makes it read the terminal again")
	rig := e2eStart(t)
	e := rig.begin(t, 60*time.Second)
	addr := e.terminal("title", e.workdir("title"), 80, 24, "bash", "--norc")
	e.startApp()
	e.must(10*time.Second, "the home list shows the terminal", func() bool { return e.h.Exists("id:session-row-" + e2eKey(addr)) })
	if _, err := e.client.Send(e.ctx, addr, `printf '\033]0;first-title\007'`); err != nil {
		t.Fatal(err)
	}
	e.must(5*time.Second, "the core has the new title", func() bool { return e.term(addr).Title == "first-title" })
	if !e.wait(5*time.Second, func() bool { return e.appTerm(addr).Title == "first-title" }) {
		t.Fatalf("five seconds after the core had the title %q, the app still holds %q", "first-title", e.appTerm(addr).Title)
	}
}
