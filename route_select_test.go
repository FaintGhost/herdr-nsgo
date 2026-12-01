package main

import (
	"testing"
	"time"
)

// feed observes rtt on route every 5 s from start for d, as the pool's probes would.
func feed(s *routeSelector, route string, start time.Time, d time.Duration, rtt time.Duration) time.Time {
	at := start
	for ; !at.After(start.Add(d)); at = at.Add(routeProbeEvery) {
		s.Observe(route, at, rtt, true)
	}
	return at
}

// feedAll probes several routes in step for d and asks for a choice after each round.
func feedAll(s *routeSelector, start time.Time, d time.Duration, rtts map[string]time.Duration) (time.Time, string) {
	at, chosen := start, ""
	for ; !at.After(start.Add(d)); at = at.Add(routeProbeEvery) {
		for r, rtt := range rtts {
			s.Observe(r, at, rtt, true)
		}
		chosen = s.Choose(at)
	}
	return at, chosen
}

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// A lone route is used at once, however young.
func TestRouteSelectorLoneRouteAtOnce(t *testing.T) {
	s := newRouteSelector()
	s.Observe("relay", t0, 80*time.Millisecond, true)
	if got := s.Choose(t0); got != "relay" {
		t.Fatalf("chose %q, want the only live route", got)
	}
}

// A clearly faster route takes over once it has 30 s of samples, has led for 15 s, and the
// current route has been in use for 60 s.
func TestRouteSelectorSwitchesToClearlyFaster(t *testing.T) {
	s := newRouteSelector()
	at, chosen := feedAll(s, t0, 20*time.Second, map[string]time.Duration{"relay": 80 * time.Millisecond})
	if chosen != "relay" {
		t.Fatalf("chose %q first", chosen)
	}
	// The direct route appears; it is much faster.
	rtts := map[string]time.Duration{"relay": 80 * time.Millisecond, "direct": 30 * time.Millisecond}
	at, chosen = feedAll(s, at, 25*time.Second, rtts)
	if chosen != "relay" {
		t.Fatalf("switched to %q before the new route had 30 s of samples", chosen)
	}
	at, chosen = feedAll(s, at, 45*time.Second, rtts)
	if chosen != "direct" {
		t.Fatalf("still on %q after the faster route led long enough", chosen)
	}
	_ = at
}

// A route only a little faster (under 25 %, or under 15 ms) never takes over.
func TestRouteSelectorIgnoresSmallLead(t *testing.T) {
	for name, rtts := range map[string]map[string]time.Duration{
		"under 25%":  {"a": 100 * time.Millisecond, "b": 80 * time.Millisecond},
		"under 15ms": {"a": 40 * time.Millisecond, "b": 28 * time.Millisecond},
	} {
		s := newRouteSelector()
		s.Observe("a", t0, rtts["a"], true)
		s.Choose(t0)
		_, chosen := feedAll(s, t0, 5*time.Minute, rtts)
		if chosen != "a" {
			t.Errorf("%s: switched to %q", name, chosen)
		}
	}
}

// A lead that does not hold for 15 s straight does not switch: two routes trading the lead never bounce.
func TestRouteSelectorNeedsSteadyLead(t *testing.T) {
	s := newRouteSelector()
	at, _ := feedAll(s, t0, 90*time.Second, map[string]time.Duration{"a": 60 * time.Millisecond, "b": 60 * time.Millisecond})
	if s.Choose(at) != "a" && s.Choose(at) != "b" {
		t.Fatal("no route chosen")
	}
	cur := s.Choose(at)
	other := map[string]string{"a": "b", "b": "a"}[cur]
	switches := 0
	for i := 0; i < 40; i++ {
		// The other route leads clearly for 10 s, then falls back for 10 s: its median follows a step at a time.
		lead := 20 * time.Millisecond
		if i%4 >= 2 {
			lead = 100 * time.Millisecond
		}
		s.Observe(cur, at, 60*time.Millisecond, true)
		s.Observe(other, at, lead, true)
		if got := s.Choose(at); got != cur {
			switches++
			cur, other = got, cur
		}
		at = at.Add(routeProbeEvery)
	}
	if switches > 1 {
		t.Fatalf("switched %d times between routes trading the lead", switches)
	}
}

// A route that misses two probes in a row is down: the selector leaves it at once, dwell or not.
func TestRouteSelectorLeavesDeadRouteAtOnce(t *testing.T) {
	s := newRouteSelector()
	at, chosen := feedAll(s, t0, 40*time.Second, map[string]time.Duration{"direct": 30 * time.Millisecond, "relay": 90 * time.Millisecond})
	if chosen != "direct" {
		t.Fatalf("chose %q", chosen)
	}
	s.Observe("direct", at, 0, false)
	s.Observe("relay", at, 90*time.Millisecond, true)
	if got := s.Choose(at); got != "direct" {
		t.Fatalf("left after one miss for %q", got)
	}
	at = at.Add(routeProbeEvery)
	s.Observe("direct", at, 0, false)
	if got := s.Choose(at); got != "relay" {
		t.Fatalf("stayed on a route that missed twice: %q", got)
	}
	// Back up, it must earn 30 s again and then lead 15 s before it returns, after the 60 s dwell.
	at, chosen = feedAll(s, at.Add(routeProbeEvery), 30*time.Second, map[string]time.Duration{"direct": 30 * time.Millisecond, "relay": 90 * time.Millisecond})
	if chosen != "relay" {
		t.Fatalf("came back to %q within the dwell", chosen)
	}
	_, chosen = feedAll(s, at, 60*time.Second, map[string]time.Duration{"direct": 30 * time.Millisecond, "relay": 90 * time.Millisecond})
	if chosen != "direct" {
		t.Fatalf("never came back to the faster route: %q", chosen)
	}
}

// The median ignores a single spike.
func TestRouteSelectorMedianIgnoresSpike(t *testing.T) {
	s := newRouteSelector()
	at := feed(s, "a", t0, 25*time.Second, 30*time.Millisecond)
	s.Observe("a", at, 900*time.Millisecond, true)
	if m, ok := s.Median("a", at); !ok || m != 30*time.Millisecond {
		t.Fatalf("median %v (ok=%v), want 30ms", m, ok)
	}
	if !s.Alive("a") {
		t.Fatal("a slow sample made the route dead")
	}
}

// When the current route dies, the machine goes to the fastest live route at once, even one too new
// to compete otherwise: failing over is not a choice between equals.
func TestRouteSelectorFailsOverToFastestLiveEvenIfNew(t *testing.T) {
	s := newRouteSelector()
	at, chosen := feedAll(s, t0, 60*time.Second, map[string]time.Duration{"mac": 290 * time.Millisecond, "kr": 490 * time.Millisecond})
	if chosen != "mac" {
		t.Fatalf("chose %q", chosen)
	}
	// A fast direct address appears, then mac goes away.
	s.Observe("direct", at, 310*time.Millisecond, true)
	s.Observe("kr", at, 490*time.Millisecond, true)
	s.Observe("mac", at, 0, false)
	s.Observe("mac", at, 0, false)
	if got := s.Choose(at); got != "direct" {
		t.Fatalf("failed over to %q, want the fastest live route", got)
	}
}
