package main

import (
	"context"
	"strings"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"golang.org/x/crypto/ssh"
)

func TestHostKeyFileNamesTheKeyType(t *testing.T) {
	for typ, want := range map[string]string{
		ssh.KeyAlgoED25519:  "/etc/ssh/ssh_host_ed25519_key.pub",
		ssh.KeyAlgoECDSA256: "/etc/ssh/ssh_host_ecdsa_key.pub",
		ssh.KeyAlgoRSA:      "/etc/ssh/ssh_host_rsa_key.pub",
		"":                  "/etc/ssh/ssh_host_*_key.pub",
	} {
		if got := hostKeyFile(typ); got != want {
			t.Errorf("hostKeyFile(%q) = %q, want %q", typ, got, want)
		}
	}
}

// Forgetting one host's cache leaves the others', including a host whose id starts the same way.
func TestSnapshotStoreForgetsOneInstance(t *testing.T) {
	store := NewSnapshotStore(nil)
	gone := TermKey{InstanceID: "kr", Addr: "w1:1"}
	kept := TermKey{InstanceID: "kr2", Addr: "w1:1"}
	store.SaveChat(gone, chatSnap(3))
	store.SaveVT(gone, []byte("screen"))
	store.SaveChat(kept, chatSnap(5))
	store.SaveVT(kept, []byte("other"))
	store.SaveHome([]InstanceSnapshot{{InstanceID: "kr"}, {InstanceID: "kr2"}})

	store.ForgetInstance("kr")

	if _, ok := store.LoadChat(gone); ok {
		t.Error("the removed host's conversation is still cached")
	}
	if _, ok := store.LoadVT(gone); ok {
		t.Error("the removed host's terminal screen is still cached")
	}
	if snap, ok := store.LoadChat(kept); !ok || snap.LastLine != 5 {
		t.Errorf("another host's conversation was lost: %+v ok=%v", snap, ok)
	}
	if raw, ok := store.LoadVT(kept); !ok || string(raw) != "other" {
		t.Errorf("another host's terminal screen was lost: %q ok=%v", raw, ok)
	}
	home, _ := store.LoadHome()
	if len(home) != 1 || home[0].InstanceID != "kr2" {
		t.Errorf("cached session list after forgetting kr = %+v", home)
	}
}

func TestSnapshotStoreClear(t *testing.T) {
	store := NewSnapshotStore(nil)
	key := TermKey{InstanceID: "kr", Addr: "w1:1"}
	store.SaveChat(key, chatSnap(3))
	store.SaveVT(key, []byte("screen"))
	store.SaveHome([]InstanceSnapshot{{InstanceID: "kr"}})

	store.Clear()

	if _, ok := store.LoadChat(key); ok {
		t.Error("a conversation survived Clear")
	}
	if _, ok := store.LoadVT(key); ok {
		t.Error("a terminal screen survived Clear")
	}
	if home, ok := store.LoadHome(); ok && len(home) != 0 {
		t.Errorf("the cached session list survived Clear: %+v", home)
	}
	// The store still works afterwards.
	store.SaveChat(key, chatSnap(9))
	if snap, ok := store.LoadChat(key); !ok || snap.LastLine != 9 {
		t.Errorf("saving after Clear: %+v ok=%v", snap, ok)
	}
}

func chatSnap(lastLine int) ChatSnapshot {
	return ChatSnapshot{
		Source:   SourceJSONL,
		LastLine: lastLine,
		Items:    []ChatTurnItem{{ID: "a1", Role: RoleAssistant, Text: "cached"}},
	}
}

// The test dial reports the key that answered, whether or not hc then started, so the form can
// show it; a second test after this device has recorded the key says it is known.
func TestConnectionTestReportsTheHostKey(t *testing.T) {
	addr := sshHostThatExits(t, hc.MissingNote, 127)
	a := &App{secrets: newMemSecretStore(), tofu: hc.NewMemoryTOFUStore()}
	h := hc.Host{ID: "kr", Target: addr, User: "u", Password: "p"}

	_, _, seen, err := a.TestConnectionKey(context.Background(), h)
	if err == nil {
		t.Fatal("the host has no hc; the test should fail")
	}
	if !strings.HasPrefix(seen.Fingerprint, "SHA256:") || seen.KeyType != ssh.KeyAlgoED25519 {
		t.Fatalf("host key seen = %+v", seen)
	}
	if seen.Known {
		t.Error("a first test should not call the key known")
	}
	if _, ok := a.tofu.Get("kr"); ok {
		t.Error("a test must not record the host key for good")
	}

	a.tofu.Pin(hc.TOFURecord{HostID: "kr", Fingerprint: seen.Fingerprint, KeyType: seen.KeyType})
	_, _, again, _ := a.TestConnectionKey(context.Background(), h)
	if again.Fingerprint != seen.Fingerprint || !again.Known {
		t.Errorf("second test saw %+v, want the same key, known", again)
	}
}
