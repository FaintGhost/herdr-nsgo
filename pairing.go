package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"golang.org/x/crypto/ssh"
)

// GenerateED25519Key creates a fresh OpenSSH ed25519 keypair for passwordless auth.
func GenerateED25519Key() (privPEM, pubLine string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	block, err := ssh.MarshalPrivateKey(priv, "herdr-nsgo")
	if err != nil {
		return "", "", err
	}
	privPEM = string(pem.EncodeToMemory(block))
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", err
	}
	pubLine = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " herdr-nsgo"
	return privPEM, pubLine, nil
}

// addKeyLine adds the key in $k to the account's authorized_keys once. A key already there is left as
// it is, and a last line without its newline gets one first, so the new key never glues onto it.
const addKeyLine = `mkdir -p ~/.ssh && chmod 700 ~/.ssh && touch ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys && ` +
	`{ grep -qxF "$k" ~/.ssh/authorized_keys || { [ -z "$(tail -c1 ~/.ssh/authorized_keys)" ] || echo >> ~/.ssh/authorized_keys; printf '%s\n' "$k" >> ~/.ssh/authorized_keys; }; }`

// AuthorizedKeysCommand formats a single-line shell command that authorizes pubLine on a remote host.
func AuthorizedKeysCommand(pubLine string) string {
	clean := strings.TrimSpace(pubLine)
	return `k='` + strings.ReplaceAll(clean, `'`, `'\''`) + `' && ` + addKeyLine
}

// TOFURecord stores one pinned SSH host key fingerprint.
type TOFURecord struct {
	HostID      string `json:"host_id"`
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
	FirstSeenMS int64  `json:"first_seen_ms"`
}

// HostKeyMismatchError is returned when a host's SSH public key differs from its pinned fingerprint.
type HostKeyMismatchError struct {
	HostID   string
	Address  string
	Expected string
	Got      string
}

func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf("SSH 主机指纹变更（%s）：原 %s，现 %s。为防中间人攻击已阻断连接，请在设置中核实并撤销旧指纹后重连。", e.HostID, e.Expected, e.Got)
}

const tofuStorageKey = "herdr-nsgo.tofu.v1"

// TOFUStore persists trusted SSH host SHA256 fingerprints.
type TOFUStore struct {
	mu      sync.Mutex
	records map[string]TOFURecord
	save    func(map[string]TOFURecord)
	onEdit  func()
}

// NewMemoryTOFUStore returns an in-memory TOFUStore (useful for tests).
func NewMemoryTOFUStore() *TOFUStore {
	return &TOFUStore{records: make(map[string]TOFURecord)}
}

// NewStorageTOFUStore loads and persists TOFU fingerprints in NSGo's core.Storage.
func NewStorageTOFUStore(cx *core.Scope) *TOFUStore {
	s := NewMemoryTOFUStore()
	if cx == nil {
		return s
	}
	if raw, ok := cx.Storage().GetItem(tofuStorageKey); ok && raw != "" {
		var list []TOFURecord
		if json.Unmarshal([]byte(raw), &list) == nil {
			for _, rec := range list {
				s.records[rec.HostID] = rec
			}
		}
	}
	s.save = func(m map[string]TOFURecord) {
		list := make([]TOFURecord, 0, len(m))
		for _, rec := range m {
			list = append(list, rec)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].HostID < list[j].HostID })
		if raw, err := json.Marshal(list); err == nil {
			// Pins arrive on the SSH handshake goroutine; storage belongs to the UI thread.
			cx.Post(func() { cx.Storage().SetItem(tofuStorageKey, string(raw)) })
		}
	}
	return s
}

// OnChange sets a listener invoked after any record is pinned or revoked.
func (s *TOFUStore) OnChange(fn func()) {
	s.mu.Lock()
	s.onEdit = fn
	s.mu.Unlock()
}

// CloneTemporary returns an in-memory copy of all pinned records whose Pin/Revoke calls
// do not mutate persistent storage (used by TestConnection before the user saves).
func (s *TOFUStore) CloneTemporary() *TOFUStore {
	cp := NewMemoryTOFUStore()
	if s == nil {
		return cp
	}
	s.mu.Lock()
	for k, v := range s.records {
		cp.records[k] = v
	}
	s.mu.Unlock()
	return cp
}

// Get returns the pinned record for hostID, if present.
func (s *TOFUStore) Get(hostID string) (TOFURecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[hostID]
	return r, ok
}

// List returns all trusted host fingerprint records sorted by HostID.
func (s *TOFUStore) List() []TOFURecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]TOFURecord, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HostID < out[j].HostID })
	return out
}

// Pin saves a host fingerprint.
func (s *TOFUStore) Pin(rec TOFURecord) {
	s.mu.Lock()
	s.records[rec.HostID] = rec
	save := s.save
	onEdit := s.onEdit
	snapshot := make(map[string]TOFURecord, len(s.records))
	for k, v := range s.records {
		snapshot[k] = v
	}
	s.mu.Unlock()
	if save != nil {
		save(snapshot)
	}
	if onEdit != nil {
		onEdit()
	}
}

// Revoke deletes the trusted fingerprint for hostID so the next connect can re-pin.
func (s *TOFUStore) Revoke(hostID string) {
	s.mu.Lock()
	delete(s.records, hostID)
	save := s.save
	onEdit := s.onEdit
	snapshot := make(map[string]TOFURecord, len(s.records))
	for k, v := range s.records {
		snapshot[k] = v
	}
	s.mu.Unlock()
	if save != nil {
		save(snapshot)
	}
	if onEdit != nil {
		onEdit()
	}
}

// pinnedListed reports whether fp is one of pinned's comma-separated fingerprints: a machine has a
// key of each type, and the dial may settle on any of them.
func pinnedListed(pinned, fp string) bool {
	for _, p := range strings.Split(pinned, ",") {
		if strings.TrimSpace(p) == fp {
			return true
		}
	}
	return false
}

// NewTOFUCallback returns an ssh.HostKeyCallback enforcing silent first-connect TOFU,
// strict pre-pin verification when pinnedFP is provided (typed in, or read through a relay), and hard-block
// with *HostKeyMismatchError whenever a host's fingerprint changes.
func NewTOFUCallback(store *TOFUStore, hostID, pinnedFP string) ssh.HostKeyCallback {
	if store == nil {
		store = NewMemoryTOFUStore()
	}
	pinnedFP = strings.TrimSpace(pinnedFP)
	return func(hostname string, _ net.Addr, key ssh.PublicKey) error {
		gotFP := ssh.FingerprintSHA256(key)
		keyID := hostID
		if keyID == "" {
			keyID = hostname
		}
		if rec, ok := store.Get(keyID); ok {
			if rec.Fingerprint != gotFP {
				return &HostKeyMismatchError{
					HostID:   keyID,
					Address:  hostname,
					Expected: rec.Fingerprint,
					Got:      gotFP,
				}
			}
			return nil
		}
		if pinnedFP != "" && !pinnedListed(pinnedFP, gotFP) {
			return &HostKeyMismatchError{
				HostID:   keyID,
				Address:  hostname,
				Expected: pinnedFP,
				Got:      gotFP,
			}
		}
		store.Pin(TOFURecord{
			HostID:      keyID,
			Address:     hostname,
			Fingerprint: gotFP,
			FirstSeenMS: time.Now().UnixMilli(),
		})
		return nil
	}
}
