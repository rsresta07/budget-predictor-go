package bs

import (
	"testing"
	"time"
)

func d(y int, m time.Month, day int) time.Time {
	return time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
}

func TestKnownYearStarts(t *testing.T) {
	// Verified against an independent BS converter.
	cases := map[int]time.Time{
		2078: d(2021, 4, 14), 2079: d(2022, 4, 14), 2080: d(2023, 4, 14),
		2081: d(2024, 4, 13), 2082: d(2025, 4, 14), 2083: d(2026, 4, 14),
		2084: d(2027, 4, 14), 2085: d(2028, 4, 13), 2089: d(2032, 4, 14),
	}
	for y, want := range cases {
		got, _ := Month{Year: y, Index: 0}.Range()
		if !got.Equal(want) {
			t.Errorf("1 Baisakh %d = %s, want %s", y, got.Format("2006-01-02"), want.Format("2006-01-02"))
		}
	}
}

func TestMangsir2083(t *testing.T) {
	s, e := Month{Year: 2083, Index: 7}.Range()
	if s != d(2026, 11, 17) || e != d(2026, 12, 15) {
		t.Fatalf("Mangsir 2083 = %s..%s", s.Format("2006-01-02"), e.Format("2006-01-02"))
	}
	if (Month{Year: 2083, Index: 7}).Days() != 29 {
		t.Fatalf("Mangsir 2083 should have 29 days")
	}
}

func TestContainingRoundTrip(t *testing.T) {
	for day := d(2021, 4, 14); day.Before(d(2033, 4, 13)); day = day.AddDate(0, 0, 1) {
		m := Containing(Nepali, day)
		s, e := m.Range()
		if day.Before(s) || day.After(e) {
			t.Fatalf("%s mapped to %s (%s..%s)", day.Format("2006-01-02"), m.Label(), s.Format("2006-01-02"), e.Format("2006-01-02"))
		}
	}
}

func TestMonthsAreContiguous(t *testing.T) {
	m := Month{Year: 2078, Index: 0}
	_, prevEnd := m.Range()
	for i := 0; i < 12*11; i++ {
		m = m.Next()
		s, e := m.Range()
		if !s.Equal(prevEnd.AddDate(0, 0, 1)) {
			t.Fatalf("gap before %s", m.Label())
		}
		prevEnd = e
	}
}

func TestParseAliases(t *testing.T) {
	cases := map[string][2]int{"Asaar 2083": {2, 2083}, "Shawan 2083": {3, 2083}, "Ashoj 2083": {5, 2083}, "Poush": {8, 0}}
	for in, want := range cases {
		i, y, ok := Parse(in)
		if !ok || i != want[0] || y != want[1] {
			t.Errorf("Parse(%q) = %d %d %v", in, i, y, ok)
		}
	}
	if _, _, ok := Parse("hello"); ok {
		t.Error("unexpected parse")
	}
}

func TestLabelRollover(t *testing.T) {
	if got := (Month{Year: 2083, Index: 11}).Next().Label(); got != "Baisakh 2084" {
		t.Fatalf("got %s", got)
	}
	if got := (Month{Year: 2083, Index: 0}).Prev().Label(); got != "Chaitra 2082" {
		t.Fatalf("got %s", got)
	}
}

func TestParseEnglish(t *testing.T) {
	for label, want := range map[string]string{
		"December 2026": "December 2026", " may  2027 ": "May 2027", "Mangsir 2083": "", "Asaar 2083": "", "December": "", "": "", "My December 2026": "",
	} {
		m, ok := ParseEnglish(label)
		if ok != (want != "") || (ok && m.Label() != want) {
			t.Errorf("ParseEnglish(%q) = %v %v", label, m, ok)
		}
	}
}

func TestEnglishMonths(t *testing.T) {
	m := Containing(English, d(2028, 2, 29))
	first, last := m.Range()
	if m.Label() != "February 2028" || !first.Equal(d(2028, 2, 1)) || !last.Equal(d(2028, 2, 29)) || m.Days() != 29 {
		t.Fatalf("%s %s %s %d", m.Label(), first, last, m.Days())
	}
	if got := m.Add(11).Label(); got != "January 2029" {
		t.Fatalf("got %s", got)
	}
	if got := m.Prev().Prev(); got.Label() != "December 2027" || m.Since(got) != 2 || !got.Before(m) {
		t.Fatalf("got %s", got.Label())
	}
	if m == Containing(Nepali, d(2028, 2, 29)) {
		t.Fatal("months of different calendars must differ")
	}
}

func TestParseCalendar(t *testing.T) {
	for _, c := range []Calendar{Nepali, English} {
		if got, ok := ParseCalendar(c.String()); !ok || got != c {
			t.Errorf("%s = %v %v", c, got, ok)
		}
	}
	if c, ok := ParseCalendar(""); !ok || c != Nepali {
		t.Error("empty is Nepali")
	}
	if _, ok := ParseCalendar("lunar"); ok {
		t.Error("lunar is not a calendar")
	}
}
