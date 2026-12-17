package main

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/herdr/herdr-nsgo/hc"
)

// RouteView is one route to a machine as the instances page and the session header show it.
type RouteView struct {
	ID       string // "direct:<instance>@<address>" or "relay:<instance>"
	Relayed  bool
	Instance string // the instance whose connection the route uses
	Address  string // a direct route's address
	MedianMS int64
	Alive    bool
	Current  bool
}

func directRoute(instanceID, addr string) string { return "direct:" + instanceID + "@" + addr }
func relayRoute(instanceID string) string        { return "relay:" + instanceID }

// routeInstance splits a route id into its kind and the instance it goes through.
func routeInstance(route string) (relayed bool, instanceID string) {
	relayed, instanceID, _ = routeParts(route)
	return relayed, instanceID
}

// routeParts is routeInstance with a direct route's address.
func routeParts(route string) (relayed bool, instanceID, addr string) {
	kind, rest, _ := strings.Cut(route, ":")
	if kind == "relay" {
		return true, rest, ""
	}
	instanceID, addr, _ = strings.Cut(rest, "@")
	return false, instanceID, addr
}

func (p *CorePool) probeLoop() {
	tick := time.NewTicker(routeProbeEvery)
	defer tick.Stop()
	if !isAway() {
		p.probeOnce(time.Now())
	}
	var lastAwayPing time.Time
	for {
		select {
		case <-p.stopProbe:
			return
		case at := <-tick.C:
			if !isAway() {
				p.probeOnce(at)
				lastAwayPing = time.Time{}
				continue
			}
			// Away: no route is measured, and each main link is only kept from going quiet.
			if awayPingDue(lastAwayPing, at) {
				lastAwayPing = at
				p.pingMainLinks()
			}
		}
	}
}

// awayPingDue reports whether, away, the main links are due a ping at the tick at: on the first
// tick once away, then every awayPingEvery.
func awayPingDue(last, at time.Time) bool {
	return last.IsZero() || at.Sub(last) >= awayPingEvery
}

// pingMainLinks asks each machine's main link for a byte. A link that does not answer is closed
// by its watchdog and the worker dials again.
func (p *CorePool) pingMainLinks() {
	p.mu.Lock()
	workers := make([]*coreWorker, 0, len(p.workers))
	for _, w := range p.workers {
		workers = append(workers, w)
	}
	p.mu.Unlock()
	for _, w := range workers {
		w.mu.Lock()
		c := w.client
		w.mu.Unlock()
		if c != nil {
			go c.Ping(routeProbeTimeout)
		}
	}
}

type routeProbe struct {
	core, route string
	run         func(ctx context.Context) (time.Duration, bool)
}

// probeOnce measures every route to every machine once, as of at, and chooses each machine's route.
func (p *CorePool) probeOnce(at time.Time) {
	p.mu.Lock()
	workers := make([]*coreWorker, 0, len(p.workers))
	for _, id := range p.order {
		if w, ok := p.workers[id]; ok {
			workers = append(workers, w)
		}
	}
	p.mu.Unlock()

	var probes []routeProbe
	var misses []routeProbe
	present := make(map[string]map[string]bool) // core -> routes that exist now
	add := func(list *[]routeProbe, pr routeProbe) {
		if present[pr.core] == nil {
			present[pr.core] = make(map[string]bool)
		}
		present[pr.core][pr.route] = true
		*list = append(*list, pr)
	}
	for _, w := range workers {
		id := w.host.EffectiveID()
		w.mu.Lock()
		c, coreID, online, active := w.client, w.coreID, w.state == stateOnline, w.activeAddr
		machines := append([]hc.MachineView(nil), w.machines...)
		w.mu.Unlock()
		if coreID != "" {
			for _, addr := range w.host.Addresses() {
				if addr == active {
					continue
				}
				pr := routeProbe{core: coreID, route: directRoute(id, addr)}
				if alt := w.altClient(addr); online && alt != nil {
					pr.run = func(context.Context) (time.Duration, bool) {
						start := time.Now()
						if !alt.Ping(routeProbeTimeout) {
							return 0, false
						}
						return time.Since(start), true
					}
					add(&probes, pr)
				} else {
					add(&misses, pr)
				}
			}
			pr := routeProbe{core: coreID, route: directRoute(id, active)}
			if online && c != nil {
				pr.run = func(context.Context) (time.Duration, bool) {
					start := time.Now()
					if !c.Ping(routeProbeTimeout) {
						return 0, false
					}
					return time.Since(start), true
				}
				add(&probes, pr)
			} else {
				add(&misses, pr)
			}
		}
		p.mu.Lock()
		paused := p.pausedCores
		p.mu.Unlock()
		for _, m := range machines {
			if m.ID == "" || m.Name == "" || paused[m.ID] {
				continue
			}
			pr := routeProbe{core: m.ID, route: relayRoute(id)}
			if online && c != nil && (m.State == "" || m.State == "connected") {
				name := m.Name
				pr.run = func(ctx context.Context) (time.Duration, bool) {
					start := time.Now()
					res, err := c.MachineExec(ctx, hc.ExecParams{On: name, Argv: []string{"true"}})
					if err != nil || res.TimedOut {
						return 0, false
					}
					rtt := time.Since(start) - time.Duration(res.MS)*time.Millisecond
					if rtt < 0 {
						rtt = 0
					}
					return rtt, true
				}
				add(&probes, pr)
			} else {
				add(&misses, pr)
			}
		}
	}

	type result struct {
		pr  routeProbe
		rtt time.Duration
		ok  bool
	}
	results := make([]result, len(probes))
	var wg sync.WaitGroup
	for i, pr := range probes {
		wg.Add(1)
		go func(i int, pr routeProbe) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), routeProbeTimeout)
			defer cancel()
			rtt, ok := pr.run(ctx)
			results[i] = result{pr: pr, rtt: rtt, ok: ok}
		}(i, pr)
	}
	wg.Wait()

	p.routeMu.Lock()
	for _, r := range results {
		p.selectorLocked(r.pr.core).Observe(r.pr.route, at, r.rtt, r.ok)
	}
	for _, m := range misses {
		sel := p.selectorLocked(m.core)
		sel.Observe(m.route, at, 0, false)
		sel.Observe(m.route, at, 0, false) // a route whose connection is down is down now, not two probes later
	}
	changed := false
	for core, sel := range p.selectors {
		for route := range sel.routes {
			if !present[core][route] {
				sel.Remove(route)
			}
		}
		if len(sel.routes) == 0 {
			delete(p.selectors, core)
			if _, had := p.chosenRoute[core]; had {
				delete(p.chosenRoute, core)
				changed = true
			}
			continue
		}
		r := sel.Choose(at)
		if p.chosenRoute[core] != r {
			changed = true
			if r == "" {
				delete(p.chosenRoute, core)
			} else {
				p.chosenRoute[core] = r
			}
		}
	}
	moves := make(map[string]string) // instance -> address its machine should move to
	for _, r := range p.chosenRoute {
		if relayed, inst, addr := routeParts(r); !relayed && addr != "" {
			moves[inst] = addr
		}
	}
	onRoutes := p.onRoutes
	p.routeMu.Unlock()
	for _, w := range workers {
		if addr, ok := moves[w.host.EffectiveID()]; ok {
			w.requestMove(addr)
		}
	}
	if onRoutes != nil {
		onRoutes(p.AllRoutes())
	}
	if changed {
		p.emitChange()
	}
}

func (p *CorePool) selectorLocked(core string) *routeSelector {
	sel := p.selectors[core]
	if sel == nil {
		sel = newRouteSelector()
		p.selectors[core] = sel
	}
	return sel
}

// markCarriers writes each measured route choice onto the snapshots that can serve it. A choice whose
// connection is down right now is left out, so the old rule (direct first, else a relay) takes over
// at once instead of after the next probes.
func (p *CorePool) markCarriers(snaps []InstanceSnapshot) {
	p.routeMu.Lock()
	chosen := make(map[string]string, len(p.chosenRoute))
	for core, r := range p.chosenRoute {
		chosen[core] = r
	}
	p.routeMu.Unlock()
	if len(chosen) == 0 {
		return
	}
	byID := make(map[string]*InstanceSnapshot, len(snaps))
	for i := range snaps {
		byID[snaps[i].InstanceID] = &snaps[i]
	}
	for core, r := range chosen {
		relayed, inst := routeInstance(r)
		carrier := byID[inst]
		if carrier == nil || !carrier.Online {
			continue
		}
		if relayed && !servesMachine(*carrier, core) || !relayed && carrier.CoreID != core {
			continue
		}
		for i := range snaps {
			s := &snaps[i]
			direct := s.CoreID == core
			if !direct && !servesMachine(*s, core) {
				continue
			}
			if s.Carries == nil {
				s.Carries = make(map[string]bool)
			}
			s.Carries[core] = s.InstanceID == inst && relayed != direct
		}
	}
}

func servesMachine(s InstanceSnapshot, core string) bool {
	for _, m := range s.Machines {
		if m.ID == core {
			return true
		}
	}
	return false
}

// OnRoutes is called after each round of probes with every machine's routes.
func (p *CorePool) OnRoutes(fn func(map[string][]RouteView)) {
	p.routeMu.Lock()
	p.onRoutes = fn
	p.routeMu.Unlock()
}

// AllRoutes is RoutesFor every machine, by CoreID.
func (p *CorePool) AllRoutes() map[string][]RouteView {
	p.routeMu.Lock()
	cores := make([]string, 0, len(p.selectors))
	for core := range p.selectors {
		cores = append(cores, core)
	}
	p.routeMu.Unlock()
	out := make(map[string][]RouteView, len(cores))
	for _, core := range cores {
		out[core] = p.RoutesFor(core)
	}
	return out
}

// RoutesFor lists the routes to a machine, fastest first, with the one in use marked.
func (p *CorePool) RoutesFor(core string) []RouteView {
	p.routeMu.Lock()
	defer p.routeMu.Unlock()
	sel := p.selectors[core]
	if sel == nil {
		return nil
	}
	now := time.Now()
	var out []RouteView
	for route := range sel.routes {
		relayed, inst, addr := routeParts(route)
		v := RouteView{ID: route, Relayed: relayed, Instance: inst, Address: addr, Alive: sel.Alive(route), Current: route == p.chosenRoute[core]}
		if m, ok := sel.Median(route, now); ok {
			v.MedianMS = m.Milliseconds()
		} else if st := sel.routes[route]; st != nil && len(st.samples) > 0 {
			v.MedianMS = st.samples[len(st.samples)-1].rtt.Milliseconds()
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alive != out[j].Alive {
			return out[i].Alive
		}
		return out[i].MedianMS < out[j].MedianMS
	})
	return out
}

// withoutPaused drops from s the machines turned off for now and the terminals it relays from them.
func withoutPaused(s InstanceSnapshot, paused map[string]bool) InstanceSnapshot {
	if len(paused) == 0 || len(s.Machines) == 0 {
		return s
	}
	gone := map[string]bool{}
	var machines []hc.MachineView
	for _, m := range s.Machines {
		if paused[m.ID] {
			gone[m.Name] = true
			continue
		}
		machines = append(machines, m)
	}
	if len(gone) == 0 {
		return s
	}
	var terms []hc.Terminal
	for _, t := range s.Terminals {
		if prefix, _, relayed := strings.Cut(t.Address, "/"); relayed && gone[prefix] {
			continue
		}
		terms = append(terms, t)
	}
	s.Machines, s.Terminals = machines, terms
	return s
}
