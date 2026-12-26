package cmd

import (
	"masanta-api/bs"
	"testing"
	"time"
)

func TestRecurringPosting(t *testing.T) {
	m := bs.Month{Year: 2083, Index: 7} // Mangsir 2083: 17 Nov - 15 Dec 2026
	monthly := RecurringItem{Frequency: "monthly", Amount: 100}
	if got := monthly.postingAmount(m); got != 100 {
		t.Fatalf("monthly = %v", got)
	}
	// Mangsir 2083 spans 29 days starting on Tuesday 17 Nov: Tuesdays 17, 24, 1, 8, 15 = 5.
	weekly := RecurringItem{Frequency: "weekly", Amount: 10, DueDay: 2}
	if got := weekly.postingAmount(m); got != 50 {
		t.Fatalf("weekly Tuesdays = %v, want 50", got)
	}
	yearly := RecurringItem{Frequency: "yearly", Amount: 1200, DueMonth: 8}
	if yearly.postingAmount(m) != 1200 || yearly.postingAmount(m.Next()) != 0 {
		t.Fatal("yearly should only post in its month")
	}
	q := RecurringItem{Frequency: "quarterly", Amount: 300, DueMonth: 2}
	for idx, want := range map[int]float64{1: 300, 2: 0, 3: 0, 4: 300, 7: 300, 0: 0, 10: 300} {
		if got := q.postingAmount(bs.Month{Year: 2083, Index: idx}); got != want {
			t.Fatalf("quarterly index %d = %v, want %v", idx, got, want)
		}
	}
}

func TestRecurringMonthlyCostAndNormalise(t *testing.T) {
	if got := (RecurringItem{Frequency: "yearly", Amount: 1200}).monthlyCost(); got != 100 {
		t.Fatalf("yearly cost = %v", got)
	}
	if got := (RecurringItem{Frequency: "quarterly", Amount: 300}).monthlyCost(); got != 100 {
		t.Fatalf("quarterly cost = %v", got)
	}
	it := RecurringItem{}
	if msg := it.normalise(); msg != "" || it.Frequency != "monthly" || it.DueDay != 1 {
		t.Fatalf("defaults: %q %+v", msg, it)
	}
	bad := RecurringItem{Frequency: "yearly", DueDay: 3}
	if bad.normalise() == "" {
		t.Fatal("yearly without due_month must fail")
	}
	if (&RecurringItem{Frequency: "weekly", DueDay: 9}).normalise() == "" {
		t.Fatal("weekday 9 must fail")
	}
	if (&RecurringItem{Frequency: "daily"}).normalise() == "" {
		t.Fatal("unknown frequency must fail")
	}
}

func TestNextDue(t *testing.T) {
	today := day(2026, 12, 5) // Saturday, inside Mangsir 2083
	w := RecurringItem{Frequency: "weekly", DueDay: 1}
	if got := w.nextDue(bs.Nepali, today); got != "2026-12-07" {
		t.Fatalf("weekly next Monday = %s", got)
	}
	// Day 10 of Mangsir 2083 = 26 Nov (passed) so the next monthly due is day 10 of Poush 2083.
	m := RecurringItem{Frequency: "monthly", DueDay: 10}
	start, _ := bs.Month{Year: 2083, Index: 8}.Range()
	if got := m.nextDue(bs.Nepali, today); got != start.AddDate(0, 0, 9).Format(dateLayout) {
		t.Fatalf("monthly next = %s", got)
	}
	y := RecurringItem{Frequency: "yearly", DueDay: 1, DueMonth: 1}
	if got := y.nextDue(bs.Nepali, today); got == "" || got < "2027-04-01" {
		t.Fatalf("yearly next = %q", got)
	}
}

func TestRollForward(t *testing.T) {
	// allowance 1000: spent 400 -> carry 600; month 2 has 1600, spent 1700 -> carry 0 (no debt carried).
	if got := rollForward(1000, true, []float64{400, 1700, 50}); got != 0 {
		t.Fatalf("carry = %v, want 0", got)
	}
	if got := rollForward(1000, true, []float64{400, 1700, 300, 50}); got != 700 {
		t.Fatalf("carry = %v, want 700", got)
	}
	if got := rollForward(1000, true, []float64{400, 100}); got != 600 {
		t.Fatalf("carry = %v, want 600", got)
	}
	if got := rollForward(1000, false, []float64{400, 100}); got != 0 {
		t.Fatalf("no rollover must not carry, got %v", got)
	}
	if got := rollForward(1000, true, []float64{400}); got != 0 {
		t.Fatalf("first month has no carry, got %v", got)
	}
}

func TestDetectAnomalies(t *testing.T) {
	hist := []map[string]catSpend{
		{"food": {Name: "Food", Amount: 5000}, "rent": {Name: "Rent", Amount: 9000}},
		{"food": {Name: "Food", Amount: 5200}, "rent": {Name: "Rent", Amount: 9000}},
	}
	cur := map[string]catSpend{
		"food": {Name: "Food", Bucket: "Fundamentals", Amount: 7500}, // +47%
		"rent": {Name: "Rent", Amount: 9000},
		"new":  {Name: "New", Amount: 99999}, // no history -> ignored
	}
	got := detectAnomalies(cur, hist)
	if len(got) != 1 || got[0].Category != "Food" || got[0].PctOver < 40 {
		t.Fatalf("anomalies = %+v", got)
	}
	if len(detectAnomalies(cur, hist[:1])) != 0 {
		t.Fatal("one month of history is not enough")
	}
	small := map[string]catSpend{"food": {Name: "Food", Amount: 5700}} // +10% and < 500 extra
	if len(detectAnomalies(small, hist)) != 0 {
		t.Fatal("small differences must not be flagged")
	}
}

func TestProjectPace(t *testing.T) {
	if p := projectPace(20000, 10, 30, []float64{40000, 40000}); p == nil || p.Projected != 60000 {
		t.Fatalf("pace = %+v", p)
	}
	if projectPace(12000, 10, 30, []float64{40000, 40000}) != nil {
		t.Fatal("on-track spending must not warn")
	}
	if projectPace(50000, 3, 30, []float64{40000, 40000}) != nil {
		t.Fatal("too early in the month")
	}
}

func TestImportParsing(t *testing.T) {
	for in, want := range map[string]float64{"1,234.50": 1234.5, "NPR 500": 500, "(250)": 250, "-75": 75, "Rs. 1,00,000": 100000} {
		if got, ok := parseImportAmount(in); !ok || got != want {
			t.Fatalf("%q -> %v %v, want %v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "abc", "0"} {
		if _, ok := parseImportAmount(bad); ok {
			t.Fatalf("%q should be invalid", bad)
		}
	}
	for in, want := range map[string]string{"2026-12-05": "2026-12-05", "05/12/2026": "2026-12-05", "5 Dec 2026": "2026-12-05", "Dec 5, 2026": "2026-12-05"} {
		d, ok := parseImportDate(in)
		if !ok || d.Format(dateLayout) != want {
			t.Fatalf("%q -> %v %v", in, d, ok)
		}
	}
	if _, ok := parseImportDate("yesterday"); ok {
		t.Fatal("garbage date accepted")
	}
}

func TestGuessMapping(t *testing.T) {
	m := guessMapping([]string{"Txn Date", "Narration", "Withdrawal Amt", "Balance"})
	if m.DateCol != 0 || m.DescCol != 1 || m.AmountCol != 2 || !m.HasHeader {
		t.Fatalf("mapping = %+v", m)
	}
	m = guessMapping([]string{"coffee", "150"})
	if m.DateCol != -1 || m.DescCol != 0 || m.AmountCol != 1 {
		t.Fatalf("fallback mapping = %+v", m)
	}
	if detectDelimiter("a;b;c\n1;2;3") != ';' {
		t.Fatal("semicolon not detected")
	}
}

func TestOccurrencesAndCashFlow(t *testing.T) {
	from, to := day(2026, 12, 5), day(2026, 12, 31) // Mangsir 2083 ends 15 Dec; Poush starts 16 Dec
	weekly := RecurringItem{Name: "Tea", Kind: "expense", Frequency: "weekly", DueDay: 1, Amount: 100}
	if got := weekly.occurrences(bs.Nepali, from, to); len(got) != 4 { // Mondays: 7, 14, 21, 28 Dec
		t.Fatalf("weekly occurrences = %d, want 4", len(got))
	}
	monthly := RecurringItem{Name: "Rent", Kind: "expense", Frequency: "monthly", DueDay: 10, Amount: 9000}
	// Day 10 of Mangsir (26 Nov) is before `from`; day 10 of Poush (25 Dec) is inside.
	got := monthly.occurrences(bs.Nepali, from, to)
	if len(got) != 1 || got[0].Format(dateLayout) != "2026-12-25" {
		t.Fatalf("monthly occurrences = %v", got)
	}

	salary := RecurringItem{Name: "Salary", Kind: "income", Frequency: "monthly", DueDay: 10, Amount: 50000}
	cf := buildCashFlow(bs.Nepali, 1000, []RecurringItem{monthly, salary}, from, to)
	if len(cf.Events) != 2 || cf.Events[0].Name != "Salary" || cf.Events[0].BalanceAfter != 51000 || cf.Events[1].BalanceAfter != 42000 {
		t.Fatalf("events = %+v", cf.Events)
	}
	if cf.Shortfall {
		t.Fatal("balance never goes negative here")
	}

	// Rent due before payday on a thin balance: shortfall at the lowest point.
	rentFirst := RecurringItem{Name: "Rent", Kind: "expense", Frequency: "monthly", DueDay: 28, Amount: 9000} // 14 Dec
	late := RecurringItem{Name: "Salary", Kind: "income", Frequency: "monthly", DueDay: 29, Amount: 50000}    // 15 Dec
	cf = buildCashFlow(bs.Nepali, 1000, []RecurringItem{rentFirst, late}, from, to)
	if !cf.Shortfall || cf.LowestBalance != -8000 || cf.LowestDate != "2026-12-14" {
		t.Fatalf("shortfall = %+v", cf)
	}
}

func TestNormaliseTag(t *testing.T) {
	if got := normaliseTag(" #Dashain "); got != "dashain" || !tagPattern.MatchString(got) {
		t.Fatalf("tag = %q", got)
	}
	for _, bad := range []string{"", "has space", "-lead", "a/b"} {
		if tagPattern.MatchString(normaliseTag(bad)) {
			t.Fatalf("%q should be rejected", bad)
		}
	}
}

func TestPaging(t *testing.T) {
	all := []int{1, 2, 3, 4, 5}
	if got := slicePage(all, 2, 2); len(got) != 2 || got[0] != 3 {
		t.Fatalf("page 2 = %v", got)
	}
	if got := slicePage(all, 3, 2); len(got) != 1 || got[0] != 5 {
		t.Fatalf("last page = %v", got)
	}
	if got := slicePage(all, 9, 2); got == nil || len(got) != 0 {
		t.Fatalf("past the end must be an empty, non-nil slice, got %#v", got)
	}
	p := makePage([]int(nil), 5, 2, 2, nil)
	if p.Items == nil || !p.HasMore || makePage(all, 5, 3, 2, nil).HasMore {
		t.Fatalf("has_more wrong: %+v", p)
	}
	if got := likePattern(`50%_off\`); got != `%50\%\_off\\%` {
		t.Fatalf("likePattern = %q", got)
	}
}

func TestSavingsAtRebuildsHistory(t *testing.T) {
	d := func(day string) time.Time { v, _ := time.Parse("2006-01-02", day); return v }
	ledger := []ledgerRow{
		{MonthStart: d("2026-10-17"), Delta: 3000},
		{MonthStart: d("2026-11-17"), Delta: 5000},
	}
	total := 10000.0 // 2000 opening + 3000 + 5000
	cases := map[string]float64{
		"2026-09-17": 2000,  // before any movement
		"2026-10-17": 5000,  // opening + October
		"2026-11-17": 10000, // everything
	}
	for day, want := range cases {
		if got := savingsAt(total, ledger, d(day)); got != want {
			t.Errorf("savingsAt(%s) = %v, want %v", day, got, want)
		}
	}
}

func TestGoalPace(t *testing.T) {
	dep := map[string]float64{"a": 3000, "b": 0, "c": 6000, "d": 9999}
	// Newest first; only the last three months count, and a month with no deposit counts as zero.
	if got, n := goalPace(dep, []string{"a", "b", "c", "d"}); got != 3000 || n != 3 {
		t.Fatalf("pace = %v over %d months", got, n)
	}
	if got, n := goalPace(dep, nil); got != 0 || n != 0 {
		t.Fatalf("empty = %v %d", got, n)
	}
}

func TestDueForBackup(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	old := now.Add(-8 * 24 * time.Hour)
	fresh := now.Add(-2 * 24 * time.Hour)
	cases := []struct {
		name    string
		enabled bool
		last    *time.Time
		want    bool
	}{
		{"never backed up", true, nil, true},
		{"week old", true, &old, true},
		{"recent", true, &fresh, false},
		{"turned off, never backed up", false, nil, false},
		{"turned off, week old", false, &old, false},
	}
	for _, c := range cases {
		if got := dueForBackup(c.enabled, c.last, now); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	for _, bad := range []string{"../etc/passwd", "budget-1.json", "budget-20261205-120000.json.tmp", "x/budget-20261205-120000.json"} {
		if backupFilePattern.MatchString(bad) {
			t.Errorf("%q must not be accepted as a backup name", bad)
		}
	}
	if !backupFilePattern.MatchString("budget-20261205-120000.json") {
		t.Error("valid backup name rejected")
	}
}

func TestEntryDeltas(t *testing.T) {
	old := []spendRow{{"Food", "Fundamentals", 100}, {"Trip", "Fun Bucket", 50}}
	in := []spendRow{{"food", "Fundamentals", 160}, {"Trip", "Fun Bucket", 50}, {"Rent", "Fundamentals", 900}}
	got := entryDeltas(old, in)
	want := map[string]float64{"Food": 60, "Rent": 900}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for _, g := range got {
		if want[g.Category] != g.Amount {
			t.Fatalf("unexpected delta %v", g)
		}
	}
	if d := entryDeltas(in, nil); len(d) != 3 || d[0].Amount >= 0 {
		t.Fatalf("removing rows must log negative deltas: %v", d)
	}
}

func TestPersonalPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/settings/backup": true, "/import/backup": true, "/household/members": true, "/me": true,
		"/budget/months": false, "/export": false, "/settingsx": false,
	} {
		if personalPath(p) != want {
			t.Fatalf("%s want %v", p, want)
		}
	}
}
