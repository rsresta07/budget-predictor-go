package bs

import "time"

// Dashain and Tihar follow the moon, so they move between Ashwin and Kartik. festivalDays holds the main
// Dashain tika (Vijaya Dashami) and Laxmi Puja of each BS year. Years after 2083 are worked out ahead of
// the official calendar and can be a day off, which hardly changes how a month shares the season.
var festivalDays = map[int][2]string{
	2078: {"2021-10-15", "2021-11-04"},
	2079: {"2022-10-05", "2022-10-24"},
	2080: {"2023-10-24", "2023-11-12"},
	2081: {"2024-10-12", "2024-11-01"},
	2082: {"2025-10-02", "2025-10-20"},
	2083: {"2026-10-21", "2026-11-08"},
	2084: {"2027-10-10", "2027-10-29"},
	2085: {"2028-09-27", "2028-10-17"},
	2086: {"2029-10-16", "2029-11-05"},
	2087: {"2030-10-06", "2030-10-26"},
	2088: {"2031-10-25", "2031-11-14"},
	2089: {"2032-10-14", "2032-11-02"},
}

const (
	dashainDays = 10 // Ghatasthapana to the main tika
	tiharDays   = 5  // Laxmi Puja is the third
)

// Festival tells which share of the year's Dashain and Tihar days falls in this month (0 to 1) and what
// to call it. The name is empty when the month holds next to none of them.
func (m Month) Festival() (share float64, name string) {
	m = m.Normalize()
	year := m.Year
	if m.Cal == English {
		year += 57 // how far the Nepali year is ahead in autumn
	}
	days, ok := festivalDays[year]
	if !ok {
		return 0, ""
	}
	start, end := m.Range()
	within := func(first time.Time, n int) int {
		c := 0
		for i := 0; i < n; i++ {
			if d := first.AddDate(0, 0, i); !d.Before(start) && !d.After(end) {
				c++
			}
		}
		return c
	}
	tika, _ := time.Parse("2006-01-02", days[0])
	laxmi, _ := time.Parse("2006-01-02", days[1])
	dashain, tihar := within(tika.AddDate(0, 0, 1-dashainDays), dashainDays), within(laxmi.AddDate(0, 0, -2), tiharDays)
	switch {
	case dashain >= 3 && tihar >= 3:
		name = "Dashain and Tihar"
	case dashain >= 3:
		name = "Dashain"
	case tihar >= 3:
		name = "Tihar"
	}
	return float64(dashain+tihar) / (dashainDays + tiharDays), name
}
