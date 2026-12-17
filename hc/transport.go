package hc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// conn is a transcript with a core: bytes out are requests, bytes in are
// answers and notifications.
type conn struct {
	io.ReadWriteCloser
	dialPreview func(context.Context, string, string) (net.Conn, error)
	closers     []func() error

	closeOnce sync.Once
	closeErr  error
}

// Close runs the closers first: over SSH the first is the client's, which closes the TCP socket.
// Closing stdin or the session first would queue behind a write stuck on a full socket buffer, as
// both go through the SSH transport's write lock.
//
// The pool's worker and its shutdown can both close one link; the closers (a process wait among
// them) run once, and a second Close returns what the first did.
func (c *conn) Close() error {
	c.closeOnce.Do(func() {
		var err error
		for _, f := range c.closers {
			if e := f(); e != nil && err == nil {
				err = e
			}
		}
		if e := c.ReadWriteCloser.Close(); e != nil && err == nil {
			err = e
		}
		c.closeErr = err
	})
	return c.closeErr
}

// SSHConnectCommand is the command line run on the host: it finds hc there and starts `hc connect`.
func SSHConnectCommand() string {
	return `sh -c 'export PATH="$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:$PATH"; p=$(command -v hc || command -v herdr-core) || { echo "` + MissingNote + `" >&2; exit 127; }; ` + linkCompressorShell() + `exec "$p" connect'`
}

// sshConnectTimeout bounds the TCP connect; sshSetupTimeout then bounds the handshake, the login
// and starting `hc connect`, which a peer that accepts and says nothing would hold forever.
const (
	sshConnectTimeout = 15 * time.Second
	sshSetupTimeout   = 20 * time.Second
)

// DialSSH runs `hc connect` on the far side using TOFU host key pinning. Cancelling ctx ends the
// dial at any point. Every dial leaves one log line with its phases' timings.
func DialSSH(ctx context.Context, h Host, tofu *TOFUStore) (io.ReadWriteCloser, error) {
	auth, err := authFor(h)
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ClientConfig{
		User:            h.User,
		Auth:            auth,
		HostKeyCallback: NewTOFUCallback(tofu, h.EffectiveID(), h.PinnedFP),
		// Ask for the pinned key's type: a host that has since gained a key of another type would
		// otherwise answer with that one and read as a changed host key.
		HostKeyAlgorithms: hostKeyAlgorithmsFor(tofu, h.EffectiveID()),
	}
	addr := withPort(h.Target)
	d := newDialLog(addr)
	nc, err := (&net.Dialer{Timeout: sshConnectTimeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, d.failed(ctx, fmt.Errorf("ssh %s: %w", addr, err))
	}
	d.next("ssh")
	_ = nc.SetDeadline(time.Now().Add(sshSetupTimeout))
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	defer stop()
	sc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		return nil, d.failed(ctx, fmt.Errorf("ssh %s: %w", addr, err))
	}
	client := ssh.NewClient(sc, chans, reqs)
	d.next("hc connect")
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, d.failed(ctx, fmt.Errorf("ssh session: %w", err))
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		client.Close()
		return nil, d.failed(ctx, err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		client.Close()
		return nil, d.failed(ctx, err)
	}
	// What the far side says when it cannot run hc goes to stderr: keep its end to say why the
	// link closed.
	said := &tailBuffer{max: 2048}
	sess.Stderr = said
	if err := sess.Start(SSHConnectCommand()); err != nil {
		client.Close()
		return nil, d.failed(ctx, fmt.Errorf("running `hc connect` on the host: %w", err))
	}
	exit := &remoteExit{said: said, done: make(chan struct{})}
	go func() {
		exit.waitErr = sess.Wait()
		close(exit.done)
	}()
	if !stop() {
		client.Close()
		return nil, d.failed(ctx, nil)
	}
	_ = nc.SetDeadline(time.Time{})
	d.done()
	return &conn{
		ReadWriteCloser: readWrite{NewLinkReader(exitReader{stdout, exit}), exitWriter{stdin, exit}},
		dialPreview:     client.DialContext,
		closers:         []func() error{client.Close, sess.Close},
	}, nil
}

// MissingNote is what SSHConnectCommand prints, with status 127, on a host without hc.
const MissingNote = "hc / herdr-core is not installed here"

// RemoteExitError is a link the far side's command ended by exiting with a failure: hc is not
// installed there, or `hc connect` gave up. It is still the end of the stream, so it unwraps to
// io.EOF.
type RemoteExitError struct {
	Status  int
	Said    string // the end of what the command wrote to stderr
	Missing bool   // the host has no hc
}

func (e *RemoteExitError) Error() string {
	if e.Missing {
		return "hc is not on the host's PATH"
	}
	if e.Said == "" {
		return fmt.Sprintf("hc connect exited with status %d", e.Status)
	}
	return fmt.Sprintf("hc connect exited with status %d: %s", e.Status, e.Said)
}

func (e *RemoteExitError) Unwrap() error { return io.EOF }

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append([]byte(nil), t.buf[over:]...)
	}
	t.mu.Unlock()
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(t.buf), ""))
}

// remoteExit is the remote command's end: done closes once its exit status and stderr are in.
type remoteExit struct {
	said    *tailBuffer
	done    chan struct{}
	waitErr error
}

// remoteExitWait is how long the end of stdout waits for the exit status that follows it.
const remoteExitWait = 500 * time.Millisecond

// err reports a command that exited with a failure, or nil for one that ended cleanly or whose
// status never came.
func (x *remoteExit) err() error {
	select {
	case <-x.done:
	case <-time.After(remoteExitWait):
		return nil
	}
	var ee *ssh.ExitError
	if !errors.As(x.waitErr, &ee) || ee.ExitStatus() == 0 {
		return nil
	}
	said := x.said.String()
	return &RemoteExitError{Status: ee.ExitStatus(), Said: said, Missing: ee.ExitStatus() == 127 && strings.Contains(said, MissingNote)}
}

// exitReader reads the remote command's stdout and ends it with why the command exited, when it
// failed.
type exitReader struct {
	io.Reader
	exit *remoteExit
}

func (r exitReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n == 0 && err == io.EOF {
		if why := r.exit.err(); why != nil {
			return 0, why
		}
	}
	return n, err
}

// exitWriter writes the remote command's stdin. A write to a command that has gone fails first
// when a request is on its way out, so it too says why the command exited.
type exitWriter struct {
	io.WriteCloser
	exit *remoteExit
}

func (w exitWriter) Write(p []byte) (int, error) {
	n, err := w.WriteCloser.Write(p)
	if err != nil {
		if why := w.exit.err(); why != nil {
			return n, why
		}
	}
	return n, err
}

// dialLog times a dial's phases for the line it leaves in the log.
type dialLog struct {
	addr, phase string
	start, at   time.Time
	took        []string
}

func newDialLog(addr string) *dialLog {
	now := time.Now()
	return &dialLog{addr: addr, phase: "tcp", start: now, at: now}
}

func (d *dialLog) next(phase string) {
	now := time.Now()
	d.took = append(d.took, fmt.Sprintf("%s %dms", d.phase, now.Sub(d.at).Milliseconds()))
	d.phase, d.at = phase, now
}

func (d *dialLog) done() {
	d.next("")
	log.Printf("hc dial %s: %s", d.addr, strings.Join(d.took, ", "))
}

// failed logs where the dial stopped. A dial ended by its context says so, whatever error the
// closed socket gave.
func (d *dialLog) failed(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		err = fmt.Errorf("ssh %s: %w", d.addr, ctx.Err())
	}
	d.next(d.phase)
	log.Printf("hc dial %s failed in %s after %dms (%s): %v", d.addr, d.phase, time.Since(d.start).Milliseconds(), strings.Join(d.took, ", "), err)
	return err
}

// withPort adds SSH's port when a host names none, so "box" and
// "box.example.com" both work and "box:2222" keeps its port.
func withPort(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return target
	}
	if _, _, err := net.SplitHostPort(target); err == nil {
		return target
	}
	return net.JoinHostPort(strings.Trim(target, "[]"), "22")
}

// authFor returns all available SSH auth methods (public key first, then password fallback).
// Returning both ensures that when useLocalKey is enabled alongside a user-entered password,
// ssh.Dial tries the key and transparently falls back to password if the key isn't authorized yet.
func authFor(h Host) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if key := strings.TrimSpace(h.Key); key != "" {
		signer, err := ssh.ParsePrivateKey([]byte(normalizeKey(key)))
		if err != nil {
			if h.Password == "" || !h.UseLocalKey {
				return nil, &KeyUnreadableError{Err: err}
			}
		} else {
			methods = append(methods, ssh.PublicKeys(signer))
		}
	}
	if h.Password != "" {
		methods = append(methods, ssh.Password(h.Password))
	}
	if len(methods) == 0 {
		return nil, &NoCredentialsError{}
	}
	return methods, nil
}

// normalizeKey rebuilds a key whose newlines a paste or a form dropped:
// a bare base64 body gets its header, footer and 70-column lines back.
func normalizeKey(key string) string {
	key = strings.ReplaceAll(key, "\r\n", "\n")
	key = strings.ReplaceAll(key, "\r", "\n")
	if strings.Contains(key, "-----BEGIN") {
		lines := strings.Split(key, "\n")
		for i, l := range lines {
			if len(l) > 70 && !strings.Contains(l, "-----") {
				lines[i] = wrap70(l)
			}
		}
		return strings.Join(lines, "\n") + "\n"
	}
	body := strings.Join(strings.Fields(key), "")
	if body == "" {
		return key
	}
	const head = "-----BEGIN OPENSSH PRIVATE KEY-----"
	const foot = "-----END OPENSSH PRIVATE KEY-----"
	return head + "\n" + wrap70(body) + "\n" + foot + "\n"
}

func wrap70(s string) string {
	var b strings.Builder
	for len(s) > 70 {
		b.WriteString(s[:70])
		b.WriteString("\n")
		s = s[70:]
	}
	b.WriteString(s)
	return b.String()
}

// DialLocal runs `hc connect` here, for a desktop build or a dev loop.
func DialLocal() (io.ReadWriteCloser, error) {
	path, err := exec.LookPath("hc")
	if err != nil {
		return nil, errors.New("hc is not on this machine's PATH")
	}
	cmd := exec.Command(path, "connect")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &conn{
		ReadWriteCloser: readWrite{stdout, stdin},
		dialPreview:     (&net.Dialer{}).DialContext,
		closers:         []func() error{cmd.Process.Kill, func() error { return cmd.Wait() }},
	}, nil
}

// DialWithTOFU opens the transport a host names using tofu host-key verification.
func DialWithTOFU(ctx context.Context, h Host, tofu *TOFUStore) (io.ReadWriteCloser, error) {
	if h.Target == "" || h.Target == "local" {
		return DialLocal()
	}
	return DialSSH(ctx, h, tofu)
}

// Dial opens the transport a host names using an ephemeral TOFU store.
func Dial(h Host) (io.ReadWriteCloser, error) {
	return DialWithTOFU(context.Background(), h, nil)
}

// readWrite pairs a reader and a writer into one stream.
type readWrite struct {
	io.Reader
	io.Writer
}

// Close closes the writer, which is the half that carries the request.
func (r readWrite) Close() error {
	if c, ok := r.Writer.(io.Closer); ok {
		return c.Close()
	}
	return nil
}
