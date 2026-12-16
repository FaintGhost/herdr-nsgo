package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/herdr/herdr-nsgo/hc"
	"golang.org/x/crypto/ssh"
)

// A pinned list of the machine's host keys accepts whichever of them it presents, and nothing else.
func TestTOFUPinnedAcceptsAnyListedKey(t *testing.T) {
	ed, ec := testSSHPublicKey(t), testSSHPublicKey(t)
	other := testSSHPublicKey(t)
	pinned := ssh.FingerprintSHA256(ed) + "," + ssh.FingerprintSHA256(ec)
	addr := &net.TCPAddr{IP: net.ParseIP("100.1.2.3"), Port: 22}
	for _, k := range []ssh.PublicKey{ed, ec} {
		cb := hc.NewTOFUCallback(hc.NewMemoryTOFUStore(), "kr", pinned)
		if err := cb("kr:22", addr, k); err != nil {
			t.Fatalf("a listed key was refused: %v", err)
		}
	}
	if err := hc.NewTOFUCallback(hc.NewMemoryTOFUStore(), "kr", pinned)("kr:22", addr, other); err == nil {
		t.Fatal("a key not on the list was accepted")
	}
}

const linuxFacts = `user=root
host=arm-chuncheon
ts=100.97.151.80
ts=fd7a:115c:a1e0::4001:9750
ip=10.0.0.12
ip=172.17.0.1
ip=127.0.0.1
port=2222
fp=SHA256:edKey
fp=SHA256:ecKey
`

const macFacts = `user=dev
host=mac-mini.local
ip=192.168.1.5
ip=169.254.10.2
fp=SHA256:macKey
`

// What a machine says of itself becomes addresses to try (Tailscale first, then the relay's view,
// then its own LAN addresses, never loopback, link-local or container bridges), its user, port and keys.
func TestDiscoverParsesMachineFacts(t *testing.T) {
	f := parseMachineFacts(linuxFacts, "hostname kr.example.com\nport 22\nuser root\n")
	if f.User != "root" || f.Port != 2222 {
		t.Fatalf("user %q port %d", f.User, f.Port)
	}
	want := "100.97.151.80:2222,[fd7a:115c:a1e0::4001:9750]:2222,kr.example.com:2222,10.0.0.12:2222"
	if got := strings.Join(f.Addresses, ","); got != want {
		t.Fatalf("addresses\n got %s\nwant %s", got, want)
	}
	if got := strings.Join(f.Fingerprints, ","); got != "SHA256:edKey,SHA256:ecKey" {
		t.Fatalf("fingerprints %s", got)
	}

	m := parseMachineFacts(macFacts, "")
	if got := strings.Join(m.Addresses, ","); got != "192.168.1.5:22,mac-mini.local:22" {
		t.Fatalf("mac addresses %s", got)
	}
	if m.User != "dev" || len(m.Fingerprints) != 1 {
		t.Fatalf("mac facts %+v", m)
	}
}

// Suggested: machines a connected core relays that the phone has no direct record of.
func TestSuggestedMachinesExcludeDirect(t *testing.T) {
	snaps := []InstanceSnapshot{
		{InstanceID: "mac", InstanceName: "mac", CoreID: "core-mac", Online: true, Machines: []hc.MachineView{
			{Name: "kr", ID: "core-kr"}, {Name: "us-contabo", ID: "core-us"}, {Name: "paused-box", ID: "core-p"}}},
		{InstanceID: "kr", InstanceName: "kr", CoreID: "core-kr", Online: true, Machines: []hc.MachineView{{Name: "us-contabo", ID: "core-us"}}},
	}
	hosts := []hc.Host{{ID: "kr"}, {ID: "p", CoreID: "core-p"}}
	got := suggestedMachines(snaps, hosts)
	if len(got) != 1 || got[0].Machine.ID != "core-us" || got[0].Via != "mac" {
		t.Fatalf("suggested %+v, want us-contabo once, via the first core that relays it", got)
	}
}

// A host learns its machine's CoreID from its live connection and keeps it, so the machine is still
// known (and not suggested again) while it is turned off.
func TestHostsLearnCoreIDs(t *testing.T) {
	hosts := []hc.Host{{ID: "mac", Target: "100.84.216.63:22"}, {ID: "kr", CoreID: "core-kr"}}
	snaps := []InstanceSnapshot{{InstanceID: "mac", CoreID: "core-mac", Online: true}, {InstanceID: "kr", CoreID: "core-kr"}}
	got, changed := learnCoreIDs(hosts, snaps)
	if !changed || got[0].CoreID != "core-mac" || got[1].CoreID != "core-kr" {
		t.Fatalf("learned %+v (changed=%v)", got, changed)
	}
	if _, again := learnCoreIDs(got, snaps); again {
		t.Fatal("learning the same ids again counts as a change")
	}
	paused := false
	got[0].Enabled = &paused
	if s := suggestedMachines([]InstanceSnapshot{{InstanceID: "kr", CoreID: "core-kr", Online: true, Machines: []hc.MachineView{{Name: "mac-mini", ID: "core-mac"}}}}, got); len(s) != 0 {
		t.Fatalf("a turned-off machine was suggested again: %+v", s)
	}
}

// Both authorize commands, run by a real shell: each adds the key once, and never glues it onto a
// last line that lacks its newline (that would break the key already there).
func TestAuthorizeCommandsInRealShell(t *testing.T) {
	key := `ssh-ed25519 AAAAphone herdr-nsgo 'q' "q" $x`
	viaRelay := func(home string) *exec.Cmd {
		cmd := exec.Command("sh", "-c", authorizeLine)
		cmd.Stdin = strings.NewReader(key + "\n")
		return cmd
	}
	pasted := func(home string) *exec.Cmd { return exec.Command("sh", "-c", hc.AuthorizedKeysCommand(key)) }
	for name, run := range map[string]func(string) *exec.Cmd{"relay": viaRelay, "copied": pasted} {
		for _, existing := range []string{"", "ssh-ed25519 AAAAexisting laptop", "ssh-ed25519 AAAAexisting laptop\n"} {
			home := t.TempDir()
			ak := filepath.Join(home, ".ssh", "authorized_keys")
			if existing != "" {
				if err := os.MkdirAll(filepath.Dir(ak), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(ak, []byte(existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				cmd := run(home)
				cmd.Env = append(os.Environ(), "HOME="+home)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s run %d: %v %s", name, i, err, out)
				}
			}
			want := key + "\n"
			if existing != "" {
				want = "ssh-ed25519 AAAAexisting laptop\n" + want
			}
			if raw, _ := os.ReadFile(ak); string(raw) != want {
				t.Fatalf("%s over %q: authorized_keys\n%q\nwant\n%q", name, existing, raw, want)
			}
		}
	}
}
