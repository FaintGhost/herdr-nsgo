package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// Machines reachable only through a relay are offered for a direct connection: the relay asks the
// machine where it can be reached, who runs its core, and its SSH host keys, so the phone can dial
// it and pin those keys before its first direct connection
// (docs/ryugi/specs/2026-12-01-fastest-route-design.md, 把经中继才能到的机器加成直连).

// Suggestion is a machine a connected core relays that the phone has no direct record of.
type Suggestion struct {
	Via     string // the relaying instance
	ViaName string
	Machine hc.MachineView
}

// suggestedMachines lists, once each, the machines relayed by online cores that no snapshot reaches
// directly and no saved host records.
func suggestedMachines(snaps []InstanceSnapshot, hosts []hc.Host) []Suggestion {
	known := map[string]bool{}
	for _, s := range snaps {
		if s.CoreID != "" {
			known[s.CoreID] = true
		}
	}
	for _, h := range hosts {
		if h.CoreID != "" {
			known[h.CoreID] = true
		}
	}
	var out []Suggestion
	for _, s := range snaps {
		if !s.Online {
			continue
		}
		for _, m := range s.Machines {
			if m.ID == "" || m.Name == "" || known[m.ID] {
				continue
			}
			known[m.ID] = true
			out = append(out, Suggestion{Via: s.InstanceID, ViaName: s.InstanceName, Machine: m})
		}
	}
	return out
}

// machineFacts is what a machine says of itself through the relay.
type machineFacts struct {
	User         string
	Port         int
	Addresses    []string // host:port, the likeliest first
	Fingerprints []string // SHA256 of each SSH host key
}

// factsScript prints key=value lines on macOS and Linux; anything it cannot find it leaves out.
const factsScript = `echo "user=$(id -un)"
echo "host=$(hostname)"
for ts in tailscale /Applications/Tailscale.app/Contents/MacOS/Tailscale; do
  if command -v "$ts" >/dev/null 2>&1; then "$ts" ip 2>/dev/null | sed 's/^/ts=/'; break; fi
done
{ hostname -I 2>/dev/null | tr ' ' '\n'; ifconfig 2>/dev/null | awk '/inet /{print $2}'; } | sed 's/^addr://' | grep -v '^$' | sed 's/^/ip=/'
p=$(sshd -T 2>/dev/null | awk '/^port /{print $2; exit}')
[ -n "$p" ] || p=$(awk 'tolower($1)=="port"{print $2; exit}' /etc/ssh/sshd_config 2>/dev/null)
[ -n "$p" ] && echo "port=$p"
for f in /etc/ssh/ssh_host_*_key.pub; do ssh-keygen -lf "$f" -E sha256 2>/dev/null | awk '{print "fp="$2}'; done
`

// maxSuggestedAddresses keeps the connections a machine holds open few: each address is one.
const maxSuggestedAddresses = 4

// parseMachineFacts reads factsScript's output and, from the relay, `ssh -G <alias>`'s.
func parseMachineFacts(out, relaySSH string) machineFacts {
	var f machineFacts
	var ts, ips []string
	host := ""
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || v == "" {
			continue
		}
		switch k {
		case "user":
			f.User = v
		case "host":
			host = v
		case "ts":
			ts = append(ts, v)
		case "ip":
			ips = append(ips, v)
		case "port":
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 65536 {
				f.Port = n
			}
		case "fp":
			if strings.HasPrefix(v, "SHA256:") {
				f.Fingerprints = append(f.Fingerprints, v)
			}
		}
	}
	relayHost, relayPort := "", 0
	for _, line := range strings.Split(relaySSH, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " ")
		switch {
		case !ok:
		case k == "hostname":
			relayHost = strings.TrimSpace(v)
		case k == "port":
			relayPort, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	if f.Port == 0 {
		f.Port = relayPort
	}
	if f.Port == 0 {
		f.Port = 22
	}
	seen := map[string]bool{}
	addHost := func(h string) {
		h = strings.TrimSpace(h)
		if h == "" || seen[h] || len(f.Addresses) >= maxSuggestedAddresses {
			return
		}
		seen[h] = true
		f.Addresses = append(f.Addresses, net.JoinHostPort(h, strconv.Itoa(f.Port)))
	}
	for _, a := range ts {
		addHost(a)
	}
	if relayHost != "" && !isLoopbackName(relayHost) {
		addHost(relayHost)
	}
	for _, a := range ips {
		if usableLANAddress(a) {
			addHost(a)
		}
	}
	if strings.Contains(host, ".") {
		addHost(host)
	}
	return f
}

func isLoopbackName(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// usableLANAddress drops loopback, link-local and the container bridges (172.16.0.0/12) a phone
// never reaches.
func usableLANAddress(a string) bool {
	ip := net.ParseIP(a)
	if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 172 && v4[1]&0xf0 == 16 {
		return false
	}
	return true
}

// An alias handed to ssh as an argument: a name, never something that reads as an option.
var sshAliasRe = regexp.MustCompile(`^[A-Za-z0-9._@:][A-Za-z0-9._@:-]*$`)

// discoverMachine asks machine m, through the core c that relays it, for its facts, and reads how
// that core's ssh reaches it.
func discoverMachine(ctx context.Context, c *hc.Client, m hc.MachineView) (machineFacts, error) {
	if c == nil {
		return machineFacts{}, errors.New(tr().HomeRelayNotConnected())
	}
	res, err := c.MachineExec(ctx, hc.ExecParams{On: m.Name, Line: factsScript, Timeout: 15})
	if err != nil {
		return machineFacts{}, fmt.Errorf("%s%w", tr().HomeDiscoverFailed(m.Name), err)
	}
	relaySSH := ""
	if alias := m.Target; alias != "" && sshAliasRe.MatchString(alias) {
		if r, err := c.MachineExec(ctx, hc.ExecParams{Argv: []string{"ssh", "-G", alias}, Timeout: 10}); err == nil {
			relaySSH = r.StdoutText()
		}
	}
	f := parseMachineFacts(res.StdoutText(), relaySSH)
	if len(f.Addresses) == 0 {
		return f, errors.New(tr().HomeDiscoverNoAddr(m.Name))
	}
	return f, nil
}

// hostFromFacts is the add form's prefill for machine m.
func hostFromFacts(m hc.MachineView, f machineFacts) hc.Host {
	h := hc.Host{Label: m.Name, User: f.User, CoreID: m.ID, UseLocalKey: true, PinnedFP: strings.Join(f.Fingerprints, ",")}
	if len(f.Addresses) > 0 {
		h.Target = f.Addresses[0]
		h.AltTargets = strings.Join(f.Addresses[1:], ", ")
	}
	return h
}

// DiscoverHost looks machine m up through the instance via that relays it, for the add form.
func (a *App) DiscoverHost(via string, m hc.MachineView) (hc.Host, error) {
	if a.discover != nil {
		return a.discover(via, m)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	f, err := discoverMachine(ctx, a.pool.ClientFor(via), m)
	if err != nil {
		return hc.Host{}, err
	}
	return hostFromFacts(m, f), nil
}

// authorizeLine adds the public key it reads on stdin to the account's authorized_keys, once. The key
// never passes through the shell's quoting.
const authorizeLine = `k=$(cat) && ` + hc.AddKeyLine

// AuthorizeViaRelay adds this phone's public key to machine's authorized_keys through the instance
// via that relays it. The caller asks the person first.
func (a *App) AuthorizeViaRelay(via, machine string) error {
	pub := strings.TrimSpace(a.localPubKey.GetUntracked())
	if pub == "" {
		return errors.New(tr().HomeNoPhoneKey())
	}
	p := hc.ExecParams{On: machine, Line: authorizeLine, Input: base64.StdEncoding.EncodeToString([]byte(pub + "\n")), Timeout: 15}
	exec := a.relayExec
	if exec == nil {
		exec = func(via string, p hc.ExecParams) (hc.ExecResult, error) {
			c := a.pool.ClientFor(via)
			if c == nil {
				return hc.ExecResult{}, errors.New(tr().HomeRelayNotConnected())
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			return c.MachineExec(ctx, p)
		}
	}
	res, err := exec(via, p)
	if err != nil {
		return err
	}
	if res.Code == nil || *res.Code != 0 {
		msg := strings.TrimSpace(res.StderrText())
		if msg == "" {
			msg = tr().HomeCmdFailed()
		}
		return errors.New(tr().HomeAuthorizeFailed(machine, msg))
	}
	return nil
}

// learnCoreIDs writes each connected instance's CoreID onto its host record when the record lacks it.
func learnCoreIDs(hosts []hc.Host, snaps []InstanceSnapshot) ([]hc.Host, bool) {
	ids := make(map[string]string, len(snaps))
	for _, s := range snaps {
		if s.Online && s.CoreID != "" {
			ids[s.InstanceID] = s.CoreID
		}
	}
	changed := false
	out := append([]hc.Host(nil), hosts...)
	for i, h := range out {
		if id := ids[h.EffectiveID()]; id != "" && h.CoreID != id {
			out[i].CoreID = id
			changed = true
		}
	}
	return out, changed
}
