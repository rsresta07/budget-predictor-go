package bs

import (
	"math"
	"testing"
	"time"
)

// newMoonAge is the days since the last new moon, from the mean lunar month (good to about 0.6 day).
func newMoonAge(t time.Time) float64 {
	ref := time.Date(2000, 1, 6, 18, 14, 0, 0, time.UTC)
	const month = 29.530588853
	return math.Mod(t.Sub(ref).Hours()/24, month)
}

// The table is typed by hand, so check it against the moon: Laxmi Puja is at new moon, the tika is the
// tenth day of the waxing moon, and Tihar comes about 19 days later.
func TestFestivalsFollowTheMoon(t *testing.T) {
	for year := firstYear; year <= lastYear; year++ {
		d, ok := festivalDays[year]
		if !ok {
			t.Fatalf("no festivals for %d", year)
		}
		tika, err1 := time.Parse("2006-01-02", d[0])
		laxmi, err2 := time.Parse("2006-01-02", d[1])
		if err1 != nil || err2 != nil {
			t.Fatalf("%d: bad date", year)
		}
		noon := 7 * time.Hour // about midday in Nepal
		if a := newMoonAge(laxmi.Add(noon)); a > 1.8 && a < 27.7 {
			t.Errorf("%d: Laxmi Puja %s is %.1f days after new moon", year, d[1], a)
		}
		if a := newMoonAge(tika.Add(noon)); a < 7.9 || a > 11 {
			t.Errorf("%d: tika %s is %.1f days after new moon", year, d[0], a)
		}
		if gap := laxmi.Sub(tika).Hours() / 24; gap < 18 || gap > 21 {
			t.Errorf("%d: %v days between tika and Laxmi Puja", year, gap)
		}
		var total, english float64
		for i := 0; i < 12; i++ {
			s, _ := Month{Year: year, Index: i}.Festival()
			e, _ := Month{Year: year - 57, Index: i, Cal: English}.Festival()
			total, english = total+s, english+e
		}
		if math.Abs(total-1) > 1e-9 || math.Abs(english-1) > 1e-9 {
			t.Errorf("%d: the months hold %v and %v of the season", year, total, english)
		}
	}
}

func TestFestivalMovesBetweenMonths(t *testing.T) {
	if s, n := (Month{Year: 2083, Index: 6}).Festival(); n != "Dashain and Tihar" || s < 0.5 {
		t.Fatalf("Kartik 2083: %v %q", s, n)
	}
	if s, n := (Month{Year: 2084, Index: 5}).Festival(); n != "Dashain" || s < 0.6 {
		t.Fatalf("Ashwin 2084: %v %q", s, n)
	}
	if s, n := (Month{Year: 2083, Index: 9}).Festival(); n != "" || s != 0 {
		t.Fatalf("Magh 2083: %v %q", s, n)
	}
}

func TestFestivalInEnglishMonths(t *testing.T) {
	if s, n := (Month{Year: 2026, Index: 9, Cal: English}).Festival(); n != "Dashain" || s < 0.6 {
		t.Fatalf("October 2026: %v %q", s, n)
	}
	if _, n := (Month{Year: 2026, Index: 10, Cal: English}).Festival(); n != "Tihar" {
		t.Fatalf("November 2026: %q", n)
	}
}
