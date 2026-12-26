// Package bs implements the Bikram Sambat (Nepali) calendar for budget months.
//
// A Nepali month has 29–32 days and does not line up with English months,
// so budget periods are derived from this table instead of a fixed English
// start day. Month lengths are tabulated for BS 2078–2089; years outside the
// table reuse the nearest tabulated year (approximate, but never panics).
package bs

import (
	"strconv"
	"strings"
	"time"
)

// Names lists Nepali months in calendar order (index 0 = Baisakh).
var Names = [12]string{
	"Baisakh", "Jestha", "Ashadh", "Shrawan", "Bhadra", "Ashwin",
	"Kartik", "Mangsir", "Poush", "Magh", "Falgun", "Chaitra",
}

const (
	firstYear = 2078
	lastYear  = 2089
)

// 1 Baisakh 2078 = 14 April 2021.
var anchor = time.Date(2021, time.April, 14, 0, 0, 0, 0, time.UTC)

var monthLengths = map[int][12]int{
	2078: {31, 31, 31, 32, 31, 31, 30, 29, 30, 29, 30, 30},
	2079: {31, 31, 32, 31, 31, 31, 30, 29, 30, 29, 30, 30},
	2080: {31, 32, 31, 32, 31, 30, 30, 30, 29, 29, 30, 30},
	2081: {31, 32, 31, 32, 31, 30, 30, 30, 29, 30, 29, 31},
	2082: {31, 31, 32, 31, 31, 31, 30, 29, 30, 29, 30, 30},
	2083: {31, 31, 32, 31, 31, 31, 30, 29, 30, 29, 30, 30},
	2084: {31, 31, 32, 31, 31, 30, 30, 30, 29, 30, 30, 30},
	2085: {31, 32, 31, 32, 30, 31, 30, 30, 29, 30, 30, 30},
	2086: {30, 32, 31, 32, 31, 30, 30, 30, 29, 30, 30, 30},
	2087: {31, 31, 32, 31, 31, 31, 30, 30, 29, 30, 30, 30},
	2088: {30, 31, 32, 32, 30, 31, 30, 30, 29, 30, 30, 30},
	2089: {30, 32, 31, 32, 31, 30, 30, 30, 29, 30, 30, 30},
}

// Month identifies one Nepali month. Index is 0-based (0 = Baisakh).
type Month struct {
	Year  int
	Index int
}

func lengths(year int) [12]int {
	if year < firstYear {
		year = firstYear
	}
	if year > lastYear {
		year = lastYear
	}
	return monthLengths[year]
}

func yearDays(year int) int {
	total := 0
	for _, d := range lengths(year) {
		total += d
	}
	return total
}

func yearStart(year int) time.Time {
	t := anchor
	for y := firstYear; y < year; y++ {
		t = t.AddDate(0, 0, yearDays(y))
	}
	for y := firstYear - 1; y >= year; y-- {
		t = t.AddDate(0, 0, -yearDays(y))
	}
	return t
}

// Normalize folds an out-of-range Index (e.g. 12 or -1) into the adjacent year.
func (m Month) Normalize() Month {
	for m.Index > 11 {
		m.Index -= 12
		m.Year++
	}
	for m.Index < 0 {
		m.Index += 12
		m.Year--
	}
	return m
}

// Range returns the first and last day (inclusive, UTC midnight) of the month.
func (m Month) Range() (time.Time, time.Time) {
	m = m.Normalize()
	start := yearStart(m.Year)
	l := lengths(m.Year)
	for i := 0; i < m.Index; i++ {
		start = start.AddDate(0, 0, l[i])
	}
	return start, start.AddDate(0, 0, l[m.Index]-1)
}

// Days returns the number of days in the month.
func (m Month) Days() int {
	m = m.Normalize()
	return lengths(m.Year)[m.Index]
}

// Name returns the month name, e.g. "Mangsir".
func (m Month) Name() string { return Names[m.Normalize().Index] }

// Label returns the canonical unique label, e.g. "Mangsir 2083".
func (m Month) Label() string {
	m = m.Normalize()
	return Names[m.Index] + " " + strconv.Itoa(m.Year)
}

// Next returns the following month.
func (m Month) Next() Month { return Month{m.Year, m.Index + 1}.Normalize() }

// Prev returns the preceding month.
func (m Month) Prev() Month { return Month{m.Year, m.Index - 1}.Normalize() }

// Before reports whether m is earlier than o.
func (m Month) Before(o Month) bool {
	m, o = m.Normalize(), o.Normalize()
	return m.Year < o.Year || (m.Year == o.Year && m.Index < o.Index)
}

// Containing finds the Nepali month containing the date (time-of-day is ignored).
func Containing(t time.Time) Month {
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	year := firstYear
	// Walk forward or backward to the right year; years are ~365 days so this is a few steps.
	approx := d.Year() + 56
	if approx < firstYear-60 {
		approx = firstYear - 60
	}
	year = approx - 1
	for yearStart(year+1).Before(d) || yearStart(year+1).Equal(d) {
		year++
	}
	for yearStart(year).After(d) {
		year--
	}
	idx := 0
	start := yearStart(year)
	l := lengths(year)
	for idx < 11 {
		next := start.AddDate(0, 0, l[idx])
		if d.Before(next) {
			break
		}
		start = next
		idx++
	}
	return Month{year, idx}
}

var aliases = map[string]int{
	"baisakh": 0, "baishakh": 0, "vaisakh": 0, "baisak": 0, "baishak": 0,
	"jestha": 1, "jetha": 1, "jeth": 1, "jyestha": 1,
	"ashadh": 2, "ashad": 2, "asar": 2, "asaar": 2, "assar": 2, "asadh": 2,
	"shrawan": 3, "shawan": 3, "sawan": 3, "shravan": 3, "srawan": 3,
	"bhadra": 4, "bhadau": 4, "bhadra.": 4,
	"ashwin": 5, "asoj": 5, "ashoj": 5, "aswin": 5,
	"kartik": 6, "kattik": 6, "kartick": 6,
	"mangsir": 7, "marga": 7, "margasirsha": 7, "mangshir": 7,
	"poush": 8, "pus": 8, "paush": 8, "push": 8,
	"magh": 9, "mag": 9,
	"falgun": 10, "phalgun": 10, "fagun": 10, "falgoon": 10,
	"chaitra": 11, "chait": 11, "chaitra.": 11,
}

// Parse extracts a month from free-form text such as "Asaar 2083" or "Poush".
// Year is 0 when absent. ok is false when no month name is recognised.
func Parse(name string) (index int, year int, ok bool) {
	index = -1
	for _, f := range strings.Fields(strings.ToLower(strings.TrimSpace(name))) {
		if i, found := aliases[strings.Trim(f, ".,")]; found && index == -1 {
			index = i
			continue
		}
		if y, err := strconv.Atoi(f); err == nil && y >= 2000 && y <= 2200 {
			year = y
		}
	}
	return index, year, index >= 0
}

// IsEnglish reports whether label names an English month as the phone app writes it, e.g. "December 2026".
// Such months are not supported here yet: docs/adr/0002-nepali-or-english-months.md.
func IsEnglish(label string) bool {
	_, err := time.Parse("January 2006", strings.Join(strings.Fields(label), " "))
	return err == nil
}
