package main

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// silentPeer accepts TCP connections and never says a word, as a hung sshd or a stalled route
// does. It counts the connections that came and the ones the phone hung up.
func silentPeer(t *testing.T) (addr string, accepted, hungUp *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted, hungUp = new(atomic.Int32), new(atomic.Int32)
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			accepted.Add(1)
			go func() {
				_, _ = io.Copy(io.Discard, c)
				hungUp.Add(1)
			}()
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	return ln.Addr().String(), accepted, hungUp
}

// An SSH dial to a peer that accepts and never answers ends at its deadline, hangs up its socket,
// and tells the person the connection timed out.
func TestSSHDialEndsAtItsDeadline(t *testing.T) {
	addr, _, hungUp := silentPeer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		rw, err := hc.DialWithTOFU(ctx, hc.Host{ID: "kr", Target: addr, User: "u", Password: "p"}, nil)
		if rw != nil {
			rw.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a dial to a silent peer succeeded")
		}
		if msg := explain(err); !strings.Contains(msg, "连接超时") {
			t.Fatalf("a timed-out dial reads %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a dial to a silent peer was still running 2s after its 300ms deadline")
	}
	waitUntil(t, time.Second, "the dial to hang up", func() bool { return hungUp.Load() == 1 })
}

// A dial hung on a silent peer must not hold the instance in "connecting": a wake once the dial
// has outrun its patience, a reconnect, and removing the instance each end it and hang up its
// socket, and the first two dial again.
func TestHungDialYieldsToWakeReconnectAndRemoval(t *testing.T) {
	addr, accepted, hungUp := silentPeer(t)
	pool := NewCorePool(func(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		return hc.DialWithTOFU(ctx, h, nil)
	}, nil)
	pool.dialPatience = 200 * time.Millisecond
	pool.probeLoopOff = true
	t.Cleanup(pool.Close)
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: addr, User: "u", Password: "p"}})
	dialing := func(n int32) func() bool {
		return func() bool { return accepted.Load() == n && hungUp.Load() == n-1 }
	}
	waitUntil(t, 2*time.Second, "the first dial", dialing(1))

	time.Sleep(300 * time.Millisecond) // past the dial's patience
	pool.WakeAll()
	waitUntil(t, 2*time.Second, "a wake to start the hung dial over", dialing(2))
	if s := instanceState(pool, "kr"); s != stateDialing {
		t.Fatalf("restarting a dial showed %q", s)
	}

	pool.ReconnectInstance("kr")
	waitUntil(t, 2*time.Second, "a reconnect to start the hung dial over", dialing(3))

	pool.SetHosts(nil)
	waitUntil(t, 2*time.Second, "removing the instance to hang up its dial", func() bool { return hungUp.Load() == 3 })
	time.Sleep(200 * time.Millisecond)
	if n := accepted.Load(); n != 3 {
		t.Fatalf("a removed instance dialed again: %d dials", n)
	}
}

// A wake while a slow dial is within its patience leaves the dial alone, so a flapping network or
// repeated pulls to refresh cannot keep a slow link from ever connecting.
func TestWakeLetsASlowDialFinish(t *testing.T) {
	var dials atomic.Int32
	pool := NewCorePool(func(ctx context.Context, h hc.Host) (io.ReadWriteCloser, error) {
		dials.Add(1)
		select {
		case <-time.After(600 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		cli, srv := net.Pipe()
		hcServer(t, srv, nil)
		return cli, nil
	}, nil)
	pool.probeLoopOff = true
	t.Cleanup(pool.Close)
	pool.SetHosts([]hc.Host{{ID: "kr", Label: "kr", Target: "kr:22", User: "root"}})
	for range 3 {
		time.Sleep(150 * time.Millisecond)
		pool.WakeAll()
	}
	waitUntil(t, 3*time.Second, "the slow dial to connect", func() bool { return instanceState(pool, "kr") == stateOnline })
	if n := dials.Load(); n != 1 {
		t.Fatalf("wakes restarted a dial that was getting there: %d dials", n)
	}
}
