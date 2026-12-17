package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// flakySecrets is a SecretBackend whose reads or writes can be made to fail.
type flakySecrets struct {
	*memSecretStore
	getErr, setErr error
}

func (f *flakySecrets) Get(account string) (string, bool, error) {
	if f.getErr != nil {
		return "", false, f.getErr
	}
	return f.memSecretStore.Get(account)
}

func (f *flakySecrets) Set(account, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	return f.memSecretStore.Set(account, value)
}

// keyApp is an App with only what ensureLocalKey touches, and cx's storage.
func keyApp(cx *core.Scope, secrets SecretBackend) *App {
	return &App{
		cx:              cx,
		secrets:         secrets,
		localPubKey:     core.NewSignal(cx, ""),
		localKeyTrouble: core.NewSignal(cx, ""),
	}
}

// inScope runs fn with a live scope.
func inScope(t *testing.T, fn func(cx *core.Scope)) {
	t.Helper()
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		fn(cx)
		return core.View{}
	})
}

// A store that fails to read is not a store without a key: every machine trusts the key in it.
func TestUnreadableSecretStoreKeepsTheDeviceKey(t *testing.T) {
	inScope(t, func(cx *core.Scope) {
		store := &flakySecrets{memSecretStore: newMemSecretStore()}
		a := keyApp(cx, store)
		a.ensureLocalKey()
		priv, ok, _ := store.Get(localPrivKeyID)
		pub := a.localPubKey.GetUntracked()
		if !ok || pub == "" || a.localKeyTrouble.GetUntracked() != "" {
			t.Fatalf("first start: key saved = %v, public = %q, trouble = %q", ok, pub, a.localKeyTrouble.GetUntracked())
		}

		store.getErr = errors.New("keystore busy")
		b := keyApp(cx, store)
		b.ensureLocalKey()
		store.getErr = nil
		if after, _, _ := store.Get(localPrivKeyID); after != priv {
			t.Fatal("a failed read replaced the device key")
		}
		if got := b.localKeyTrouble.GetUntracked(); got != localKeyUnreadable {
			t.Fatalf("trouble = %q, want %q", got, localKeyUnreadable)
		}
		if got := b.localPubKey.GetUntracked(); got != pub {
			t.Fatalf("public key = %q, want the one already authorized, %q", got, pub)
		}
	})
}

func TestDeviceKeyThatCannotBeSavedIsNotShown(t *testing.T) {
	inScope(t, func(cx *core.Scope) {
		store := &flakySecrets{memSecretStore: newMemSecretStore(), setErr: errors.New("disk full")}
		a := keyApp(cx, store)
		a.ensureLocalKey()
		if pub := a.localPubKey.GetUntracked(); pub != "" {
			t.Fatalf("showing %q, a key whose private half was never saved", pub)
		}
		if got := a.localKeyTrouble.GetUntracked(); got != localKeyUnsaved {
			t.Fatalf("trouble = %q, want %q", got, localKeyUnsaved)
		}
	})
}

func TestPublicKeyComesFromTheSavedPrivateKey(t *testing.T) {
	priv, pub, err := hc.GenerateED25519Key()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := hc.PublicKeyLine(priv); err != nil || got != pub || !strings.HasSuffix(pub, " herdr-nsgo") {
		t.Fatalf("PublicKeyLine = %q, %v; want %q", got, err, pub)
	}
	inScope(t, func(cx *core.Scope) {
		store := newMemSecretStore()
		_ = store.Set(localPrivKeyID, priv)
		a := keyApp(cx, store)
		a.ensureLocalKey()
		if a.localPubKey.GetUntracked() != pub {
			t.Fatalf("public key = %q, want the saved key's", a.localPubKey.GetUntracked())
		}
		if got, _, _ := store.Get(localPrivKeyID); got != priv {
			t.Fatal("a saved key was replaced")
		}
	})
}

// A device whose key is gone gets a new one and is told to authorize it again.
func TestLostDeviceKeyIsReplacedAndSaidSo(t *testing.T) {
	inScope(t, func(cx *core.Scope) {
		cx.Storage().SetItem(localPubKeyKey, "ssh-ed25519 AAAAold herdr-nsgo")
		a := keyApp(cx, newMemSecretStore())
		a.ensureLocalKey()
		if got := a.localKeyTrouble.GetUntracked(); got != localKeyReplaced {
			t.Fatalf("trouble = %q, want %q", got, localKeyReplaced)
		}
		if pub := a.localPubKey.GetUntracked(); pub == "" || strings.Contains(pub, "AAAAold") {
			t.Fatalf("public key = %q, want a new one", pub)
		}
	})
}

// A native store that fails is not an empty one, unless the platform has none at all.
func TestNativeSecretFailureIsNotAbsence(t *testing.T) {
	file := newMemSecretStore()
	s := newNsgoSecretStore(&flakySecrets{memSecretStore: newMemSecretStore(), getErr: errors.New("keystore locked"), setErr: errors.New("keystore locked")}, file)
	if _, ok, err := s.Get("k"); ok || err == nil {
		t.Fatalf("Get = %v, %v; want the store's failure", ok, err)
	}
	if s.Weak() {
		t.Fatal("a failing store is not a missing one")
	}
	_ = file.Set("k", "v")
	if v, ok, err := s.Get("k"); !ok || err != nil || v != "v" {
		t.Fatalf("Get = %q, %v, %v; want the value kept in the file", v, ok, err)
	}

	none := newNsgoSecretStore(core.Secrets{}, newMemSecretStore())
	if !none.Weak() {
		t.Fatal("a platform without a secure store keeps secrets in the file: Weak must say so")
	}
	if _, ok, err := none.Get("k"); ok || err != nil {
		t.Fatalf("Get = %v, %v; want plain absence where the file is the store", ok, err)
	}
	if err := none.Set("k", "v"); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := none.Get("k"); !ok || v != "v" {
		t.Fatalf("Get = %q, %v after Set", v, ok)
	}
}
