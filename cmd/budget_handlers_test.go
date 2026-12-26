package cmd

import (
	"masanta-api/bs"
	"testing"
	"time"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestPeriodInfo(t *testing.T) {
	start, end := bs.Month{Year: 2083, Index: 7}.Range() // Mangsir 2083: 17 Nov – 15 Dec (29 days)
	total, left := periodInfo(start, end, day(2026, 12, 5))
	if total != 29 || left != 11 {
		t.Fatalf("mid-month: total=%d left=%d, want 29/11", total, left)
	}
	if _, left := periodInfo(start, end, day(2026, 12, 15)); left != 1 {
		t.Fatalf("last day should have 1 day left, got %d", left)
	}
	if _, left := periodInfo(start, end, day(2026, 12, 16)); left != 0 {
		t.Fatalf("after the month ends nothing is left, got %d", left)
	}
}

func TestMonthForRowLegacyNames(t *testing.T) {
	// Rows created under the old "15th to 14th" model with hand-typed names.
	cases := []struct {
		name  string
		start time.Time
		end   time.Time
		want  string
	}{
		{"Asaar 2083", day(2026, 6, 15), day(2026, 7, 14), "Ashadh 2083"},
		{"Shawan 2083", day(2026, 7, 15), day(2026, 8, 14), "Shrawan 2083"},
		{"Ashoj 2083", day(2026, 9, 15), day(2026, 10, 14), "Ashwin 2083"},
		{"Mangsir 2083", day(2026, 11, 15), day(2026, 12, 14), "Mangsir 2083"},
		{"Poush", day(2026, 12, 15), day(2027, 1, 14), "Poush 2083"}, // year inferred from dates
	}
	for _, tc := range cases {
		got := monthForRow(bs.Nepali, monthRow{Name: tc.name, StartDate: tc.start, EndDate: tc.end}).Label()
		if got != tc.want {
			t.Errorf("%q -> %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNepaliMonthToDates(t *testing.T) {
	now := day(2026, 12, 5) // Mangsir 2083
	fallback := bs.Containing(bs.Nepali, now)

	label, s, e := nepaliMonthToDates("Asaar 2083", now, fallback)
	if label != "Ashadh 2083" || s != day(2026, 6, 15) || e != day(2026, 7, 16) {
		t.Fatalf("got %s %s..%s", label, s.Format(dateLayout), e.Format(dateLayout))
	}
	// No year: Baisakh is already past in 2083, Magh has not happened yet so it is 2082.
	if label, _, _ := nepaliMonthToDates("Baisakh", now, fallback); label != "Baisakh 2083" {
		t.Fatalf("got %s", label)
	}
	if label, _, _ := nepaliMonthToDates("Magh", now, fallback); label != "Magh 2082" {
		t.Fatalf("got %s", label)
	}
	// Unrecognised sheet names fall back to the supplied month.
	if label, _, _ := nepaliMonthToDates("Summary", now, fallback.Prev()); label != "Kartik 2083" {
		t.Fatalf("got %s", label)
	}
}

func TestValidateMonthUpdate(t *testing.T) {
	ok := UpdateMonthRequest{GoalFundamentalsPct: 40, GoalFunPct: 40, GoalFuturePct: 20}
	if msg := validateMonthUpdate(&ok); msg != "" {
		t.Fatalf("valid request rejected: %s", msg)
	}
	bad := ok
	bad.GoalFuturePct = 30
	if validateMonthUpdate(&bad) == "" {
		t.Fatal("percentages summing to 110 must be rejected")
	}
	neg := ok
	neg.Budget = -1
	if validateMonthUpdate(&neg) == "" {
		t.Fatal("negative budget must be rejected")
	}
}
