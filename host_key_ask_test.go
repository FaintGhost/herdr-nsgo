package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"golang.org/x/crypto/ssh"
)

// A first connection through the app's store stops at the host key: nothing is pinned until the
// person has seen the fingerprint and said yes.
func TestFirstConnectionWaitsForFingerprint(t *testing.T) {
	addr := sshHostThatExits(t, hc.MissingNote, 127)
	store := hc.NewMemoryTOFUStore().AskFirst()
	h := hc.Host{ID: "box", Target: addr, User: "u", Password: "p"}

	_, err := hc.DialWithTOFU(context.Background(), h, store)
	var ask *hc.HostKeyUnknownError
	if !errors.As(err, &ask) {
		t.Fatalf("first dial = %v; want a HostKeyUnknownError", err)
	}
	if !strings.HasPrefix(ask.Fingerprint, "SHA256:") || ask.KeyType == "" || ask.HostID != "box" {
		t.Fatalf("asked about %+v", ask)
	}
	if _, ok := store.Get("box"); ok {
		t.Fatal("the key was pinned before anyone confirmed it")
	}
	if got := explain(err); got != tr().HomeHostKeyAskProblem() {
		t.Fatalf("explain = %q", got)
	}
	if dialFailureIsQuiet(err) {
		t.Fatal("a host key waiting on the person is shown at once")
	}

	store.Pin(hc.TOFURecord{HostID: "box", Address: ask.Address, Fingerprint: ask.Fingerprint, KeyType: ask.KeyType})
	rw, err := hc.DialWithTOFU(context.Background(), h, store)
	if err != nil {
		t.Fatalf("dial after confirming = %v", err)
	}
	rw.Close()
}

// A fingerprint typed into the host, or read through a relay, is the confirmation: a key that
// matches it is pinned without a question, one that does not is refused.
func TestTypedFingerprintNeedsNoQuestion(t *testing.T) {
	addr := sshHostThatExits(t, hc.MissingNote, 127)
	probe := hc.NewMemoryTOFUStore()
	h := hc.Host{ID: "box", Target: addr, User: "u", Password: "p"}
	rw, err := hc.DialWithTOFU(context.Background(), h, probe)
	if err != nil {
		t.Fatal(err)
	}
	rw.Close()
	seen, _ := probe.Get("box")

	store := hc.NewMemoryTOFUStore().AskFirst()
	h.PinnedFP = seen.Fingerprint
	rw, err = hc.DialWithTOFU(context.Background(), h, store)
	if err != nil {
		t.Fatalf("dial with the right fingerprint typed in = %v", err)
	}
	rw.Close()
	if rec, ok := store.Get("box"); !ok || rec.Fingerprint != seen.Fingerprint {
		t.Fatalf("pinned %+v, want the typed fingerprint", rec)
	}

	other := hc.NewMemoryTOFUStore().AskFirst()
	h.PinnedFP = "SHA256:not-this-one"
	_, err = hc.DialWithTOFU(context.Background(), h, other)
	var mismatch *hc.HostKeyMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("dial with another fingerprint typed in = %v; want a mismatch", err)
	}
}

// A connection test shows the key it saw, so it goes through even where the app's store asks.
func TestConnectionTestStillSeesAnUnknownKey(t *testing.T) {
	addr := sshHostThatExits(t, hc.MissingNote, 127)
	a := &App{secrets: newMemSecretStore(), tofu: hc.NewMemoryTOFUStore().AskFirst()}
	_, _, seen, _ := a.TestConnectionKey(context.Background(), hc.Host{ID: "kr", Target: addr, User: "u", Password: "p"})
	if !strings.HasPrefix(seen.Fingerprint, "SHA256:") {
		t.Fatalf("host key seen = %+v", seen)
	}
	if _, ok := a.tofu.Get("kr"); ok {
		t.Error("a test must not record the host key for good")
	}
}

func waitSnapshot(t *testing.T, pool *CorePool, id string, ok func(InstanceSnapshot) bool) InstanceSnapshot {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last InstanceSnapshot
	for time.Now().Before(deadline) {
		for _, s := range pool.Snapshots() {
			if s.InstanceID == id {
				last = s
				if ok(s) {
					return s
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("instance %s never got there; last %+v", id, last)
	return last
}

// The pool shows the key a machine is waiting on, and ConfirmHostKey pins exactly that key and
// dials again.
func TestPoolAsksThenConnectsOnConfirm(t *testing.T) {
	addr := sshHostThatExits(t, hc.MissingNote, 127)
	store := hc.NewMemoryTOFUStore().AskFirst()
	a := &App{secrets: newMemSecretStore(), tofu: store}
	a.pool = NewCorePool(func(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		return hc.DialWithTOFU(ctx, h, store)
	}, nil)
	defer a.pool.Close()
	a.pool.SetHosts([]hc.Host{{ID: "box", Target: addr, User: "u", Password: "p"}})

	s := waitSnapshot(t, a.pool, "box", func(s InstanceSnapshot) bool { return s.AskKey.Fingerprint != "" })
	if s.State != stateFailed || s.Problem != tr().HomeHostKeyAskProblem() {
		t.Fatalf("waiting instance shows %q / %q", s.State, s.Problem)
	}
	if a.ConfirmHostKey("box", "SHA256:something-else") {
		t.Fatal("confirmed a fingerprint the machine did not present")
	}
	if _, ok := store.Get("box"); ok {
		t.Fatal("a wrong fingerprint was pinned")
	}
	if !a.ConfirmHostKey("box", s.AskKey.Fingerprint) {
		t.Fatal("the presented fingerprint was not accepted")
	}
	rec, ok := store.Get("box")
	if !ok || rec.Fingerprint != s.AskKey.Fingerprint || rec.KeyType != s.AskKey.KeyType {
		t.Fatalf("pinned %+v", rec)
	}
	// The host has no hc: the next dial gets past the key and fails on that instead.
	after := waitSnapshot(t, a.pool, "box", func(s InstanceSnapshot) bool { return s.AskKey.Fingerprint == "" && s.Problem != "" })
	if after.Problem != tr().AppErrRemoteNoHc() {
		t.Fatalf("after confirming, problem = %q", after.Problem)
	}
}

// The question comes up by itself once per key, and stays on the machine's card for later.
func TestHostKeyQuestionShowsOnceAndStaysOnTheCard(t *testing.T) {
	var app *App
	h := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		a, root := testSeededApp(cx)
		app = a
		return root
	}, nsgotest.Size(390, 844), nsgotest.PendingAlerts())
	const fp = "SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"
	snaps := app.instances.Get()
	for i := range snaps {
		if snaps[i].InstanceID == "kr" {
			snaps[i].Online, snaps[i].State = false, stateFailed
			snaps[i].Problem = tr().HomeHostKeyAskProblem()
			snaps[i].AskKey = HostKeyAsk{Fingerprint: fp, KeyType: ssh.KeyAlgoED25519, Address: "100.97.151.80:22"}
		}
	}
	app.instances.Set(snaps)
	app.raiseHostKeyAsks(snaps)
	h.Settle()
	alerts := h.Alerts()
	if len(alerts) != 1 || alerts[0].Title != "确认 kr-prod 的主机指纹" {
		t.Fatalf("no question about the host key: %+v", alerts)
	}
	if !strings.Contains(alerts[0].Message, fp) || !strings.Contains(alerts[0].Message, "/etc/ssh/ssh_host_ed25519_key.pub") {
		t.Fatalf("the question leaves out the fingerprint or how to check it: %q", alerts[0].Message)
	}
	h.Answer(1) // 取消
	if _, ok := app.tofu.Get("kr"); ok {
		t.Fatal("cancelling pinned the key")
	}
	app.raiseHostKeyAsks(snaps)
	h.Settle()
	if n := len(h.Alerts()); n != 0 {
		t.Fatalf("asked %d more times about a key already asked about", n)
	}

	h.Press("id:tab-instances")
	h.ScrollIntoView("id:inst-hostkey-confirm-kr")
	h.Find("id:inst-hostkey-fp-kr")
	h.Press("id:inst-hostkey-confirm-kr")
	if alerts := h.Alerts(); len(alerts) != 1 {
		t.Fatalf("the card's button did not ask again: %+v", alerts)
	}
	h.Answer(1)
}
