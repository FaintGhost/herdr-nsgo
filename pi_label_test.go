package main

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// claimingBackend is a fake backend that also knows the Pi sessions other terminals are labeled with.
type claimingBackend struct {
	*fakeTranscriptBackend
	claims map[string]bool
}

func (b claimingBackend) ClaimedSessions(TermKey) map[string]bool { return b.claims }

// piSessionsHome lays out a Pi sessions folder for cwd under a temp $HOME, one file per id written at its
// time, and returns the file paths by id and a backend that runs exec lines against it.
func piSessionsHome(t *testing.T, cwd string, written map[string]time.Time, claims map[string]bool) (map[string]string, TranscriptBackend) {
	t.Helper()
	home := t.TempDir()
	folder := filepath.Join(home, ".pi", "agent", "sessions", "--"+strings.ReplaceAll(cwd[1:], "/", "-")+"--")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for id, at := range written {
		p := filepath.Join(folder, "2026-11-30T01-41-19-197Z_"+id+".jsonl")
		if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		paths[id] = p
	}
	fake := &fakeTranscriptBackend{execHandler: func(_ string, p hc.ExecParams) (hc.ExecResult, error) {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", p.Line)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		for k, v := range p.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.Output()
		return hc.ExecResult{Stdout: base64.StdEncoding.EncodeToString(out)}, err
	}}
	return paths, claimingBackend{fake, claims}
}

func piTerm(cwd, labeled string, statusAt time.Time) hc.Terminal {
	ms := uint64(statusAt.UnixMilli())
	return hc.Terminal{
		Address: "t11f", Cwd: cwd, State: "live", Argv: []string{"pi"}, StatusMS: &ms,
		Labels: map[string]string{"alma.session": "pi:id:" + labeled},
		Status: &hc.Status{State: "done", App: "pi"},
	}
}

// A sub-session started in the same folder can leave its own session id on the parent's label. The parent
// then kept opening that sub-session: its file stopped hours before the parent last changed state, while the
// parent's real session file, claimed by no other terminal, kept being written.
func TestPiLabelLeftByASubSessionFallsBackToTheLiveFile(t *testing.T) {
	cwd := "/root/workspace/oms"
	now := time.Now()
	paths, backend := piSessionsHome(t, cwd, map[string]time.Time{
		"01a22a1d-child": now.Add(-8 * time.Hour), // the finished sub-session the label points at
		"01a216ff-main":  now.Add(-time.Minute),   // the parent's own session
		"01a22b69-busy":  now,                     // a live sub-session, labeled on its own terminal
	}, map[string]bool{"01a22b69-busy": true})

	got, err := NewTranscriptResolver().Resolve(t.Context(), TermKey{InstanceID: "kr", Addr: "t11f"}, piTerm(cwd, "01a22a1d-child", now.Add(-90*time.Minute)), backend)
	if err != nil || got.Path != paths["01a216ff-main"] {
		t.Fatalf("resolved %q, want the parent's own session %q", got.Path, paths["01a216ff-main"])
	}
}

// A label whose file was written when the session last changed state is the session's own, even with a newer
// unclaimed file beside it.
func TestPiLabelWrittenAtLastStatusIsTrusted(t *testing.T) {
	cwd := "/root/workspace/oms"
	now := time.Now()
	paths, backend := piSessionsHome(t, cwd, map[string]time.Time{
		"01a216ff-main": now.Add(-2 * time.Hour),
		"01a2ffff-solo": now,
	}, nil)

	got, err := NewTranscriptResolver().Resolve(t.Context(), TermKey{InstanceID: "kr", Addr: "t11f"}, piTerm(cwd, "01a216ff-main", now.Add(-2*time.Hour)), backend)
	if err != nil || got.Path != paths["01a216ff-main"] {
		t.Fatalf("resolved %q, want the labeled session %q", got.Path, paths["01a216ff-main"])
	}
}
