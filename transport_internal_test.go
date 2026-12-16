package main

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"fmt"
	"net"
	"reflect"
	"testing"

	"golang.org/x/crypto/ssh"
)

func internalTestKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestTailBufferKeepsTheEnd(t *testing.T) {
	b := &tailBuffer{max: 8}
	fmt.Fprint(b, "0123456789")
	fmt.Fprint(b, "abc\n")
	if got := b.String(); got != "6789abc" {
		t.Fatalf("tail = %q", got)
	}
}

// With the local key enabled, the user's password must still be offered.
func TestAuthForOffersKeyAndPassword(t *testing.T) {
	priv, _, err := GenerateED25519Key()
	if err != nil {
		t.Fatal(err)
	}
	methods, err := authFor(Host{Key: priv, Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) != 2 {
		t.Fatalf("want public key + password auth methods, got %d", len(methods))
	}
	var _ ssh.AuthMethod = methods[1]
}

// A host is asked for the type of key that was pinned, so one that later gains a key of another
// type (a rebuilt sshd adding ECDSA beside its ed25519) still reads as the same host.
func TestPinnedHostIsAskedForItsKeyType(t *testing.T) {
	store := NewMemoryTOFUStore()
	if got := hostKeyAlgorithmsFor(store, "kr"); got != nil {
		t.Fatalf("an unknown host should get the library's own list, got %v", got)
	}
	ed := internalTestKey(t)
	addr := &net.TCPAddr{IP: net.ParseIP("100.97.151.80"), Port: 22}
	if err := NewTOFUCallback(store, "kr", "")("100.97.151.80:22", addr, ed); err != nil {
		t.Fatalf("first connect: %v", err)
	}
	if got, want := hostKeyAlgorithmsFor(store, "kr"), []string{ssh.KeyAlgoED25519}; !reflect.DeepEqual(got, want) {
		t.Fatalf("algorithms for a pinned ed25519 host = %v, want %v", got, want)
	}

	// A record from before key types were kept gets its type on the next matching connection.
	store.Pin(TOFURecord{HostID: "old", Address: "old:22", Fingerprint: ssh.FingerprintSHA256(ed)})
	if got := hostKeyAlgorithmsFor(store, "old"); got != nil {
		t.Fatalf("a record without a key type should not narrow the dial, got %v", got)
	}
	if err := NewTOFUCallback(store, "old", "")("old:22", addr, ed); err != nil {
		t.Fatalf("matching connect: %v", err)
	}
	if rec, _ := store.Get("old"); rec.KeyType != ssh.KeyAlgoED25519 {
		t.Fatalf("key type after a matching connect = %q, want %q", rec.KeyType, ssh.KeyAlgoED25519)
	}

	// RSA keys sign with any of three algorithms; all of them belong to the one pinned key.
	store.Pin(TOFURecord{HostID: "rsa", Fingerprint: "SHA256:x", KeyType: ssh.KeyAlgoRSA})
	if got := hostKeyAlgorithmsFor(store, "rsa"); len(got) != 3 || got[0] != ssh.KeyAlgoRSASHA512 {
		t.Fatalf("algorithms for a pinned RSA host = %v", got)
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	store.Pin(TOFURecord{HostID: "ec", Fingerprint: ssh.FingerprintSHA256(ec), KeyType: ec.Type()})
	if got, want := hostKeyAlgorithmsFor(store, "ec"), []string{ssh.KeyAlgoECDSA256}; !reflect.DeepEqual(got, want) {
		t.Fatalf("algorithms for a pinned ECDSA host = %v, want %v", got, want)
	}
}
