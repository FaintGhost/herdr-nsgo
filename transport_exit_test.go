package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// sshHostThatExits serves SSH logins whose command writes said to stderr and exits with status.
func sshHostThatExits(t *testing.T, said string, status uint32) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					ch, creqs, err := nch.Accept()
					if err != nil {
						return
					}
					go func() {
						for r := range creqs {
							if r.Type != "exec" {
								_ = r.Reply(false, nil)
								continue
							}
							_ = r.Reply(true, nil)
							fmt.Fprintln(ch.Stderr(), said)
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
							ch.Close()
							return
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func helloOver(t *testing.T, addr string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rw, err := dialSSH(ctx, Host{Target: addr, User: "u", Password: "p"}, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c := NewClient(rw)
	defer c.Close()
	_, err = c.HelloFramed(ctx)
	return err
}

// A host without hc used to read as a bare "EOF": what its shell said was thrown away.
func TestHostWithoutHcSaysSo(t *testing.T) {
	err := helloOver(t, sshHostThatExits(t, hcMissingNote, 127))
	var exit *RemoteExitError
	if !errors.As(err, &exit) || !exit.Missing {
		t.Fatalf("hello error = %v; want a RemoteExitError for a missing hc", err)
	}
	if !errors.Is(err, io.EOF) {
		t.Fatalf("%v no longer reads as the end of the link", err)
	}
	if got := explain(err); got != tr().AppErrRemoteNoHc() {
		t.Fatalf("explain = %q; want the install hint", got)
	}
	if dialFailureIsQuiet(err) {
		t.Fatal("a host without hc is an answer from the host: show it at once")
	}
}

func TestHcConnectFailureShowsWhatItSaid(t *testing.T) {
	err := helloOver(t, sshHostThatExits(t, "error: herdr server is not running", 1))
	var exit *RemoteExitError
	if !errors.As(err, &exit) || exit.Missing || exit.Status != 1 {
		t.Fatalf("hello error = %v; want a RemoteExitError with status 1", err)
	}
	if got := explain(err); !strings.Contains(got, "herdr server is not running") {
		t.Fatalf("explain = %q; want what hc connect said", got)
	}
}

func TestTailBufferKeepsTheEnd(t *testing.T) {
	b := &tailBuffer{max: 8}
	fmt.Fprint(b, "0123456789")
	fmt.Fprint(b, "abc\n")
	if got := b.String(); got != "6789abc" {
		t.Fatalf("tail = %q", got)
	}
}
