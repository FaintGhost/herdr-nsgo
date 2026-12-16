package hc

import (
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// A link is alive while bytes come back. hc answers every request, so a request we send leaves the
// link owing us a byte. A link that owes one and sends nothing for a whole window, while no write
// of ours moves either, is dead: its client closes it and the worker dials again. Halfway through
// the window the client asks hc for a byte, so an answer that is slow to come is not taken for a
// dead link. The window is counted in watchdog ticks, which stop while the app is suspended, so a
// reply waiting in the socket on resume is read before it can count against the link.

const (
	// DefaultLinkDeadAfter is the window NewClient gives its link.
	DefaultLinkDeadAfter = 10 * time.Second
	linkTicks            = 10       // watchdog ticks per window
	writePiece           = 16 << 10 // a write goes out in pieces this size, so its progress shows
)

// wire is the transport with the counts the watchdog reads.
type wire struct {
	rw      io.ReadWriteCloser
	reads   atomic.Uint64 // reads that brought bytes
	lastIn  atomic.Int64  // when the last of them came, in unix nanoseconds, for the log
	pieces  atomic.Uint64 // pieces written
	writing atomic.Bool
}

func (w *wire) Read(p []byte) (int, error) {
	n, err := w.rw.Read(p)
	if n > 0 {
		w.lastIn.Store(time.Now().UnixNano())
		w.reads.Add(1)
	}
	return n, err
}

func (w *wire) Write(p []byte) (int, error) {
	w.writing.Store(true)
	defer w.writing.Store(false)
	sent := 0
	for sent < len(p) {
		n, err := w.rw.Write(p[sent:min(len(p), sent+writePiece)])
		sent += n
		w.pieces.Add(1)
		if err != nil {
			return sent, err
		}
	}
	return sent, nil
}

// owe records that a request is about to go out, so the link owes us a byte from here. The oldest
// debt stands until a byte comes: requests that give up one after another do not reset it.
func (c *Client) owe() {
	reads := c.wire.reads.Load()
	if c.debt.Load() != reads+1 {
		c.debt.Store(reads + 1)
	}
}

// watch closes the client once its link is dead.
func (c *Client) watch(deadAfter time.Duration) {
	tick := time.NewTicker(deadAfter / linkTicks)
	defer tick.Stop()
	var silent int
	var debt, pieces uint64
	for {
		select {
		case <-c.closed:
			return
		case <-tick.C:
		}
		d, p := c.debt.Load(), c.wire.pieces.Load()
		switch {
		case d != c.wire.reads.Load()+1: // nothing owed
			silent = 0
		case d != debt: // a new debt
			silent = 0
		case c.wire.writing.Load() && p != pieces: // our bytes still leave
			silent = 0
		default:
			silent++
		}
		debt, pieces = d, p
		switch silent {
		case linkTicks / 2:
			go c.Ping(deadAfter)
		case linkTicks:
			why := "owed an answer"
			if c.wire.writing.Load() {
				why = "a write stuck"
			}
			_ = c.CloseFor(fmt.Sprintf("watchdog timeout: %s, nothing back for %s", why, deadAfter))
			return
		}
	}
}

// CloseFor ends the connection, naming why in the log line every closed link leaves.
func (c *Client) CloseFor(why string) error {
	c.fail(why, fmt.Errorf("closed: %s", why))
	return c.rw.Close()
}
