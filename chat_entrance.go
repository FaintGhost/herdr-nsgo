package main

import "time"

// Turns rise into a chat in two cases (the motion board's d-rise): on a first open without a cache,
// the newest turns, newest first; and later, turns that arrive below the last one already shown,
// in reading order, while the reader follows the conversation (decided as the UI mounts them). A cached chat shows as it was,
// history read in above stays still, and a turn rises once.
const (
	chatEntranceMax     = 8
	chatEntranceStagger = 50 * time.Millisecond
)

// planEntrancesLocked plans the entrances of turns c.mergedItems shows for the first time.
func (c *ChatSessionController) planEntrancesLocked() {
	if c.entranceSeen == nil {
		c.entranceSeen = make(map[string]bool)
		c.entrancePlan = make(map[string]time.Duration)
	}
	var shown []ChatTurnItem // the transcript's turns; a message still being sent rises on its own
	for _, it := range c.mergedItems {
		if !it.Optimistic {
			shown = append(shown, it)
		}
	}
	if len(shown) == 0 {
		return
	}
	defer func() {
		for _, it := range shown {
			c.entranceSeen[it.ID] = true
		}
	}()

	if !c.entranceStarted {
		c.entranceStarted = true
		if c.cachedSnapshot || c.source != SourceJSONL {
			return
		}
		for i, n := len(shown)-1, 0; i >= 0 && n < chatEntranceMax; i, n = i-1, n+1 {
			c.entrancePlan[shown[i].ID] = time.Duration(n) * chatEntranceStagger
		}
		return
	}

	lastSeen := -1
	for i, it := range shown {
		if c.entranceSeen[it.ID] {
			lastSeen = i
		}
	}
	if lastSeen < 0 {
		return // a transcript read anew: nothing travels
	}
	n := 0
	for _, it := range shown[lastSeen+1:] {
		if n == chatEntranceMax {
			break
		}
		if it.Role == RoleUser || c.entranceSeen[it.ID] {
			continue
		}
		c.entrancePlan[it.ID] = time.Duration(n) * chatEntranceStagger
		n++
	}
}

// claimEntranceDelay reports whether turn id is to rise, and after how long, and marks it risen. A
// turn mounted while the reader is scrolled up does not rise. Call it on the UI thread, where the
// reader's state lives; planning runs on whichever goroutine refreshed the transcript.
func (c *ChatSessionController) claimEntranceDelay(id string) (time.Duration, bool) {
	c.mu.Lock()
	d, ok := c.entrancePlan[id]
	if ok {
		delete(c.entrancePlan, id)
	}
	c.mu.Unlock()
	return d, ok && c.following()
}
