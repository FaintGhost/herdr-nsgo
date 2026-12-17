package main

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// hostAt is h dialed at one of its addresses.
func hostAt(h hc.Host, addr string) hc.Host {
	h.Target = addr
	h.AltTargets = ""
	return h
}

// dialed is one address's dial in a race.
type dialed struct {
	rw   io.ReadWriteCloser
	addr string
	err  error
}

// dialRace dials every address of the host at once and keeps the first that answers; the others
// are closed as they come in. The keepAlts loop connects them again for measuring.
func (w *coreWorker) dialRace(ctx context.Context) (io.ReadWriteCloser, string, error) {
	addrs := w.host.Addresses()
	if len(addrs) <= 1 {
		rw, err := w.pool.dial(ctx, w.host)
		addr := w.host.Target
		if len(addrs) == 1 {
			addr = addrs[0]
		}
		return rw, addr, err
	}
	results := make(chan dialed, len(addrs))
	for _, a := range addrs {
		go func(a string) {
			rw, err := w.pool.dial(ctx, hostAt(w.host, a))
			results <- dialed{rw, a, err}
		}(a)
	}
	var lastErr error
	for i := 0; i < len(addrs); i++ {
		select {
		case <-ctx.Done():
			go drainDials(results, len(addrs)-i)
			return nil, "", ctx.Err()
		case d := <-results:
			if d.err != nil {
				// An address that reached the machine and waits on its host key says more than
				// one that did not answer.
				var ask *hc.HostKeyUnknownError
				if lastErr == nil || !errors.As(lastErr, &ask) {
					lastErr = d.err
				}
				continue
			}
			go drainDials(results, len(addrs)-i-1)
			return d.rw, d.addr, nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no address to dial")
	}
	return nil, "", lastErr
}

// drainDials closes the n dials still to come in after the race was decided.
func drainDials(results chan dialed, n int) {
	for i := 0; i < n; i++ {
		if d := <-results; d.rw != nil {
			_ = d.rw.Close()
		}
	}
}

// isActive reports whether c is the connection that carries the machine now.
func (w *coreWorker) isActive(c *hc.Client) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.client == c
}

// keepAlts keeps one connection to each of the host's other addresses while the worker runs, so
// the pool can measure them and move the machine to one without dialing first.
func (w *coreWorker) keepAlts(ctx context.Context) {
	if len(w.host.Addresses()) <= 1 {
		return
	}
	w.mu.Lock()
	if w.altDialing["*loop*"] {
		w.mu.Unlock()
		return
	}
	w.altDialing["*loop*"] = true
	w.mu.Unlock()
	tick := time.NewTicker(routeProbeEvery)
	defer tick.Stop()
	for {
		if isAway() {
			// Away, no route is measured, so the spare links only cost battery.
			w.closeAlts()
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			continue
		}
		w.mu.Lock()
		active := w.activeAddr
		var need []string
		for _, a := range w.host.Addresses() {
			if a == active || w.altDialing[a] {
				continue
			}
			if c := w.alts[a]; c != nil {
				select {
				case <-c.Closed():
					delete(w.alts, a)
				default:
					continue
				}
			}
			w.altDialing[a] = true
			need = append(need, a)
		}
		w.mu.Unlock()
		for _, a := range need {
			go w.dialAlt(ctx, a)
		}
		select {
		case <-ctx.Done():
			w.mu.Lock()
			for a, c := range w.alts {
				_ = c.Close()
				delete(w.alts, a)
			}
			w.mu.Unlock()
			return
		case <-tick.C:
		}
	}
}

// closeAlts closes the spare links to the host's other addresses.
func (w *coreWorker) closeAlts() {
	w.mu.Lock()
	alts := w.alts
	w.alts = make(map[string]*hc.Client)
	w.mu.Unlock()
	for _, c := range alts {
		_ = c.Close()
	}
}

func (w *coreWorker) dialAlt(ctx context.Context, addr string) {
	defer func() {
		w.mu.Lock()
		delete(w.altDialing, addr)
		w.mu.Unlock()
	}()
	rw, err := w.pool.dial(ctx, hostAt(w.host, addr))
	if err != nil {
		return
	}
	c := hc.NewClientDeadAfter(rw, w.pool.linkDeadAfter)
	c.OnEvent(func(ev hc.Event) {
		if w.isActive(c) {
			w.applyEvent(ctx, c, ev)
		}
	})
	hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err = c.HelloFramed(hctx)
	cancel()
	if err != nil || ctx.Err() != nil {
		_ = c.Close()
		return
	}
	w.mu.Lock()
	if old := w.alts[addr]; old != nil {
		_ = old.Close()
	}
	w.alts[addr] = c
	w.mu.Unlock()
}

// altClient is the measuring connection to addr, if it is up.
func (w *coreWorker) altClient(addr string) *hc.Client {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.alts[addr]
	if c == nil {
		return nil
	}
	select {
	case <-c.Closed():
		return nil
	default:
		return c
	}
}

// promote hands the machine to its connection at addr: that connection subscribes and its terminal
// list replaces the old one in one step, so sessions never vanish; the old connection is kept for
// measuring.
func (w *coreWorker) promote(ctx context.Context, addr string) (*hc.Client, hc.SubscribeResult, bool) {
	next := w.altClient(addr)
	if next == nil {
		return nil, hc.SubscribeResult{}, false
	}
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	sub, err := next.Subscribe(sctx)
	cancel()
	if err != nil {
		return nil, hc.SubscribeResult{}, false
	}
	w.mu.Lock()
	old, oldAddr := w.client, w.activeAddr
	w.client = next
	w.activeAddr = addr
	delete(w.alts, addr)
	if old != nil && oldAddr != "" {
		w.alts[oldAddr] = old
	}
	w.replaceTerminalsLocked(sub.Terminals)
	w.onlineAt = time.Now()
	w.mu.Unlock()
	return next, sub, true
}

// requestMove asks the worker to move its machine to addr, if it is not there already.
func (w *coreWorker) requestMove(addr string) {
	w.mu.Lock()
	same := w.activeAddr == addr
	w.mu.Unlock()
	if same {
		return
	}
	select {
	case w.moveCh <- addr:
	default:
	}
}
