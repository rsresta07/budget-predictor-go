package cmd

import (
	"strings"
	"testing"
	"time"

	"masanta-api/bs"
)

func TestBillReminder(t *testing.T) {
	start, _ := bs.Month{Year: 2083, Index: 8}.Range()
	rent := RecurringItem{ID: "r1", Kind: "expense", Name: "Rent", Frequency: "monthly", DueDay: 10}
	at := func(day int) time.Time { return start.AddDate(0, 0, day-1).Add(9 * time.Hour) }
	for _, c := range []struct {
		day   int
		title string
	}{{7, ""}, {8, "Rent is due in 2 days"}, {9, "Rent is due tomorrow"}, {10, "Rent is due today"}, {11, ""}} {
		got, ok := billReminder("u", rent, bs.Nepali, at(c.day))
		if ok != (c.title != "") || got.Message.Title != c.title {
			t.Errorf("day %d: %q", c.day, got.Message.Title)
		}
	}
	early, _ := billReminder("u", rent, bs.Nepali, at(8))
	late, _ := billReminder("u", rent, bs.Nepali, at(9))
	today, _ := billReminder("u", rent, bs.Nepali, at(10))
	if early.Key != late.Key || early.Key == today.Key {
		t.Errorf("keys: %q %q %q", early.Key, late.Key, today.Key)
	}
}

func TestIdleReminder(t *testing.T) {
	last := time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)
	keys := map[string]bool{}
	for d := 1; d <= 30; d++ {
		c, ok := idleReminder("u", last, last.AddDate(0, 0, d))
		if ok != (d >= 3 && d < 14) {
			t.Errorf("day %d: %v", d, ok)
		}
		if ok {
			keys[c.Key] = true
		}
	}
	if len(keys) != 2 {
		t.Errorf("want two reminders in all, got %v", keys)
	}
}

func TestBudgetAlerts(t *testing.T) {
	m := monthFacts{ID: "m", UserID: "u", Name: "Poush 2083", Budget: 10000, NeedsPct: 30, WantsPct: 30, NeedsUsed: 4100, WantsUsed: 5200}
	limits := []Allowance{{Category: "Food", Spent: 900, Available: 1000}, {Category: "Fuel", Spent: 10, Available: 1000}, {Category: "Unused"}}
	in := InsightsResponse{
		Anomalies: []Anomaly{{Category: "Food", PctOver: 90}, {Category: "Gifts", PctOver: 60}, {Category: "Taxi", PctOver: 50}, {Category: "Gym", PctOver: 40}},
		Pace:      &Pace{PctOver: 22},
	}
	want := []string{
		"Needs has used 82% of its target", "Wants is over its target", "Food has used 90% of its limit",
		"Gifts is 60% above your usual", "Taxi is 50% above your usual", "Spending is ahead of your usual pace",
	}
	got := budgetAlerts(m, limits, in)
	if len(got) != len(want) {
		t.Fatalf("got %d alerts: %+v", len(got), got)
	}
	for i, g := range got {
		if g.Message.Title != want[i] {
			t.Errorf("%d: %q, want %q", i, g.Message.Title, want[i])
		}
		if strings.Contains(g.Message.Title+g.Message.Body, "NPR") {
			t.Errorf("amounts must not leave the app: %+v", g.Message)
		}
	}
	if n := len(budgetAlerts(monthFacts{NeedsUsed: 500}, nil, InsightsResponse{})); n != 0 {
		t.Errorf("no budget set: %d alerts", n)
	}
}
