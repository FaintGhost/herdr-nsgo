package main

import (
	"strconv"
	"time"
)

// chatTimeLabel is how a message's time reads beside it: the clock for today, "yesterday" and
// the clock for the day before, the date and the clock before that, in the phone's time zone.
func chatTimeLabel(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	at, now = at.In(time.Local), now.In(time.Local)
	clock := at.Format("15:04")
	y, m, d := at.Date()
	if ny, nm, nd := now.Date(); y == ny && m == nm && d == nd {
		return clock
	}
	if py, pm, pd := now.AddDate(0, 0, -1).Date(); y == py && m == pm && d == pd {
		return tr().SessionMessageTimeYesterday(clock)
	}
	month, day := strconv.Itoa(int(m)), strconv.Itoa(d)
	if y == now.Year() {
		return tr().SessionMessageTimeThisYear(month, day, clock)
	}
	return tr().SessionMessageTimeOtherYear(strconv.Itoa(y), month, day, clock)
}
