package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// fakeRemoteHC puts a stand-in for hc in a fresh home's ~/.local/bin and returns the home.
func fakeRemoteHC(t *testing.T, script string) string {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "hc"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}

// countingReader counts the bytes that crossed the network.
type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// startRemote runs the command the app sends over SSH, as sshd would, in home.
func startRemote(t *testing.T, home string) (io.WriteCloser, *countingReader, *bufio.Reader, *exec.Cmd) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", hc.SSHConnectCommand())
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	wire := &countingReader{r: out}
	return in, wire, bufio.NewReader(hc.NewLinkReader(wire)), cmd
}

// readLineWithin reads one line, or fails the test when none comes in d: a compressor that holds
// output back for more would leave a request's answer waiting on the far side.
func readLineWithin(t *testing.T, r *bufio.Reader, d time.Duration) string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		l, _ := r.ReadString('\n')
		got <- l
	}()
	select {
	case l := <-got:
		return l
	case <-time.After(d):
		t.Fatal("an answer stayed on the far side instead of crossing at once")
		return ""
	}
}

// On a host with Python, what hc writes crosses compressed, each answer at once, and reads back unchanged.
func TestLinkCompressesWhatHCWrites(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not here")
	}
	in, wire, r, _ := startRemote(t, fakeRemoteHC(t, `exec cat`))
	for i, msg := range []string{`{"id":1,"result":"hello"}`, `{"id":2,"result":"subscribe"}`} {
		if _, err := io.WriteString(in, msg+"\n"); err != nil {
			t.Fatal(err)
		}
		if got := readLineWithin(t, r, 3*time.Second); got != msg+"\n" {
			t.Fatalf("answer %d read back as %q, want %q", i, got, msg)
		}
	}
	// A transcript window: the same JSON keys line after line, as Claude writes them.
	var big strings.Builder
	for i := 0; i < 400; i++ {
		big.WriteString(`{"parentUuid":"9ff0d7fb-27ea","isSidechain":false,"cwd":"/repo","sessionId":"s1","version":"2.0.31","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"line `)
		big.WriteString(strings.Repeat("x", i%37))
		big.WriteString(`"}]}}` + "\n")
	}
	before := wire.n.Load()
	go func() { _, _ = io.WriteString(in, big.String()) }()
	var back strings.Builder
	for back.Len() < big.Len() {
		back.WriteString(readLineWithin(t, r, 5*time.Second))
	}
	if back.String() != big.String() {
		t.Fatal("a long answer did not read back unchanged")
	}
	if crossed := wire.n.Load() - before; crossed*4 > int64(big.Len()) {
		t.Errorf("%d bytes of transcript took %d bytes on the network, want under a quarter", big.Len(), crossed)
	}
}

// Where Python cannot start hc, the far side runs hc itself and the app reads it plain.
func TestLinkFallsBackToPlainWithoutPython(t *testing.T) {
	home := fakeRemoteHC(t, `echo "plain $*"`)
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", "python3"), []byte("#!/bin/sh\nexit 97\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, wire, r, cmd := startRemote(t, home)
	if got := readLineWithin(t, r, 3*time.Second); got != "plain connect\n" {
		t.Fatalf("read %q, want hc's own plain output", got)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the plain run did not end cleanly: %v", err)
	}
	if wire.n.Load() != int64(len("plain connect\n")) {
		t.Errorf("%d bytes crossed for a plain answer, want exactly hc's own", wire.n.Load())
	}
}

// When hc ends, the far side ends with its code, and hc is not started a second time.
func TestLinkKeepsHCExitCode(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not here")
	}
	home := fakeRemoteHC(t, `echo run >> "$HOME/runs"; echo bye; exit 3`)
	_, _, r, cmd := startRemote(t, home)
	if got := readLineWithin(t, r, 3*time.Second); got != "bye\n" {
		t.Fatalf("read %q, want bye", got)
	}
	err := cmd.Wait()
	var ee *exec.ExitError
	if !errorsAs(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("the far side ended with %v, want hc's code 3", err)
	}
	if runs, _ := os.ReadFile(filepath.Join(home, "runs")); string(runs) != "run\n" {
		t.Errorf("hc ran %d times, want once", bytes.Count(runs, []byte("run")))
	}
}

func errorsAs(err error, target **exec.ExitError) bool {
	e, ok := err.(*exec.ExitError)
	if ok {
		*target = e
	}
	return ok
}

// A link whose first bytes are hc's own reads exactly as before.
func TestLinkReaderPassesPlainThrough(t *testing.T) {
	r := bufio.NewReader(hc.NewLinkReader(strings.NewReader("{\"id\":1}\n")))
	if l, _ := r.ReadString('\n'); l != "{\"id\":1}\n" {
		t.Fatalf("read %q", l)
	}
}

// pipelineCore is a fake core that answers hello late and notes whether requests came before its answer.
type pipelineCore struct {
	t     *testing.T
	early []bool
	mu    sync.Mutex
	conns []net.Conn
}

func (c *pipelineCore) dial(_ context.Context, _ hc.Host) (io.ReadWriteCloser, error) {
	cli, srv := net.Pipe()
	c.mu.Lock()
	c.conns = append(c.conns, cli)
	idx := len(c.early)
	c.early = append(c.early, false)
	c.mu.Unlock()
	go func() {
		defer srv.Close()
		br := bufio.NewReader(srv)
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var hello struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(line, &hello)
		frames := make(chan []byte, 8)
		go func() {
			defer close(frames)
			var hdr [9]byte
			for {
				if _, err := io.ReadFull(br, hdr[:]); err != nil {
					return
				}
				body := make([]byte, binary.LittleEndian.Uint32(hdr[5:9]))
				if _, err := io.ReadFull(br, body); err != nil {
					return
				}
				if binary.LittleEndian.Uint32(hdr[0:4]) == 0 {
					frames <- body
				}
			}
		}()
		var first []byte
		select {
		case first = <-frames:
			c.mu.Lock()
			c.early[idx] = true
			c.mu.Unlock()
		case <-time.After(300 * time.Millisecond):
		}
		resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": hello.ID, "result": map[string]any{"generation": 1, "framed": true, "core": map[string]any{"id": "core-kr", "name": "kr"}}})
		var wmu sync.Mutex
		write := func(b []byte) {
			wmu.Lock()
			defer wmu.Unlock()
			_, _ = srv.Write(b)
		}
		write(append(resp, '\n'))
		answer := func(body []byte) {
			var req struct {
				ID     int64  `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(body, &req) != nil {
				return
			}
			var res any = map[string]any{}
			switch req.Method {
			case "events.subscribe":
				ch := uint32(1)
				res = hc.SubscribeResult{Channel: &ch, Seq: 1, Terminals: []hc.Terminal{{Address: "t1", Name: "api-refactor", State: "idle"}}}
			case "machine.list":
				res = hc.MachineListResult{}
			}
			out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
			frame := make([]byte, 9+len(out))
			binary.LittleEndian.PutUint32(frame[5:9], uint32(len(out)))
			copy(frame[9:], out)
			write(frame)
		}
		if first != nil {
			answer(first)
		}
		for f := range frames {
			answer(f)
		}
	}()
	return cli, nil
}

// The first connect to a core waits for hello's answer; once it has answered framed, a reconnect
// sends its first requests with hello, so the session list comes one round trip sooner.
func TestReconnectSendsFirstRequestsWithHello(t *testing.T) {
	c := &pipelineCore{t: t}
	pool := NewCorePool(c.dial, func() {})
	pool.probeLoopOff = true
	defer pool.Close()
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: "kr:22"}})
	online := func() bool {
		for _, s := range pool.Snapshots() {
			if s.Online && len(s.Terminals) == 1 {
				return true
			}
		}
		return false
	}
	waitFor(t, online)
	c.mu.Lock()
	first := c.conns[0]
	c.mu.Unlock()
	_ = first.Close()
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.conns) == 2
	})
	waitFor(t, online)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.early[0] {
		t.Error("the first connect sent frames before the core said it speaks them")
	}
	if !c.early[1] {
		t.Error("the reconnect waited for hello's answer before asking for the session list")
	}
}
