package notify

import "time"

// DueOffset picks the reminder that belongs to today for something due in `days` days. offsets run from
// early to late, for example 2, 0. A reminder missed because the server was down may still go out up to
// catchUp days late, but never on or after the day of the next one.
func DueOffset(days int, offsets []int, catchUp int) (offset int, ok bool) {
	for i, off := range offsets {
		lowest := off - catchUp
		if i+1 < len(offsets) {
			lowest = max(lowest, offsets[i+1]+1)
		}
		if days <= off && days >= lowest {
			return off, true
		}
	}
	return 0, false
}

// DaysBetween counts calendar days from a to b, each read on its own clock.
func DaysBetween(a, b time.Time) int {
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	return int(day(b).Sub(day(a)).Hours() / 24)
}
