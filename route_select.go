package main

import (
	"sort"
	"time"
)

// The route rules (docs/ryugi/specs/2026-12-01-fastest-route-design.md): every route to a machine is
// probed every 5 s and compared by its median round trip over the last 30 s. A route that misses two
// probes in a row is down, and the machine leaves it at once. Otherwise another route must be at
// least 25 % and 15 ms faster for 15 s straight, a route must have 30 s of samples to compete, and a
// route keeps the machine for at least 60 s after it took over: two routes about as fast never bounce.
const (
	routeProbeEvery   = 5 * time.Second
	routeProbeTimeout = 3 * time.Second
	routeWindow       = 30 * time.Second
	routeMature       = 30 * time.Second
	routeLeadFor      = 15 * time.Second
	routeDwell        = 60 * time.Second
	routeMissesDown   = 2
	routeLeadRatio    = 0.75 // the challenger's median at most this share of the current one's
	routeLeadMin      = 15 * time.Millisecond
)

type routeSample struct {
	at  time.Time
	rtt time.Duration
}

type routeState struct {
	samples []routeSample
	misses  int
	upSince time.Time // the first good sample since the route last went down; zero while down
}

// routeSelector picks, for one machine, which of its routes carries it. It knows nothing of the
// network: the pool feeds it probe results and asks it for a choice.
type routeSelector struct {
	routes     map[string]*routeState
	current    string
	since      time.Time // when current took over
	challenger string
	leadSince  time.Time
}

func newRouteSelector() *routeSelector {
	return &routeSelector{routes: make(map[string]*routeState)}
}

// Observe records one probe of route at at: its round trip, or a miss when ok is false.
func (s *routeSelector) Observe(route string, at time.Time, rtt time.Duration, ok bool) {
	st := s.routes[route]
	if st == nil {
		st = &routeState{}
		s.routes[route] = st
	}
	if !ok {
		st.misses++
		if st.misses >= routeMissesDown {
			st.upSince = time.Time{}
			st.samples = nil
		}
		return
	}
	st.misses = 0
	if st.upSince.IsZero() {
		st.upSince = at
	}
	st.samples = append(st.samples, routeSample{at: at, rtt: rtt})
	cut := 0
	for cut < len(st.samples) && at.Sub(st.samples[cut].at) > routeWindow {
		cut++
	}
	st.samples = st.samples[cut:]
}

// Remove forgets a route that no longer exists (its machine or relay went away).
func (s *routeSelector) Remove(route string) {
	delete(s.routes, route)
	if s.current == route {
		s.current = ""
	}
	if s.challenger == route {
		s.challenger = ""
	}
}

// Alive reports whether route answered recently: it has a good sample and has not missed twice.
func (s *routeSelector) Alive(route string) bool {
	st := s.routes[route]
	return st != nil && !st.upSince.IsZero() && st.misses < routeMissesDown && len(st.samples) > 0
}

// Median is route's median round trip over the window ending at now.
func (s *routeSelector) Median(route string, now time.Time) (time.Duration, bool) {
	st := s.routes[route]
	if st == nil {
		return 0, false
	}
	var rtts []time.Duration
	for _, sm := range st.samples {
		if now.Sub(sm.at) <= routeWindow {
			rtts = append(rtts, sm.rtt)
		}
	}
	if len(rtts) == 0 {
		return 0, false
	}
	sort.Slice(rtts, func(i, j int) bool { return rtts[i] < rtts[j] })
	return rtts[len(rtts)/2], true
}

// Current is the route chosen last, without choosing again.
func (s *routeSelector) Current() string { return s.current }

// Choose applies the rules at now and returns the route that carries the machine, "" when none is alive.
func (s *routeSelector) Choose(now time.Time) string {
	best := func(mature bool) string {
		pick, pickRTT := "", time.Duration(0)
		names := make([]string, 0, len(s.routes))
		for r := range s.routes {
			names = append(names, r)
		}
		sort.Strings(names) // ties go the same way every time
		for _, r := range names {
			if !s.Alive(r) || mature && now.Sub(s.routes[r].upSince) < routeMature {
				continue
			}
			m, ok := s.Median(r, now)
			if ok && (pick == "" || m < pickRTT) {
				pick, pickRTT = r, m
			}
		}
		return pick
	}
	take := func(r string) string {
		if r != s.current {
			s.current, s.since = r, now
		}
		s.challenger, s.leadSince = "", time.Time{}
		return s.current
	}

	if s.current == "" || !s.Alive(s.current) {
		// No route yet, or the current one died: the fastest live route now, however new.
		return take(best(false))
	}
	if now.Sub(s.since) < routeDwell {
		s.challenger, s.leadSince = "", time.Time{}
		return s.current
	}
	c := best(true)
	if c == "" || c == s.current {
		s.challenger, s.leadSince = "", time.Time{}
		return s.current
	}
	cm, _ := s.Median(c, now)
	m, _ := s.Median(s.current, now)
	if float64(cm) > float64(m)*routeLeadRatio || m-cm < routeLeadMin {
		s.challenger, s.leadSince = "", time.Time{}
		return s.current
	}
	if s.challenger != c {
		s.challenger, s.leadSince = c, now
	}
	if now.Sub(s.leadSince) >= routeLeadFor {
		return take(c)
	}
	return s.current
}
