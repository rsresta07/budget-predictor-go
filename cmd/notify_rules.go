package cmd

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"masanta-api/bs"
	"masanta-api/db"
	"masanta-api/notify"
)

// The kinds of notification a person can switch off.
var notifyCategories = []string{"bills", "budget", "idle", "summary"}

const (
	morningHour  = 8 // Nepal time, like every date in the app
	eveningHour  = 19
	quietHour    = 22
	billCatchUp  = 1
	maxUnusual   = 2 // the biggest surprises only, so an import does not set off a dozen pushes
	warnShare    = 0.8
	monthEndDays = 2
)

var (
	billOffsets = []int{2, 0} // two days before, and on the day
	idleDays    = []int{7, 3} // after a week it stops asking
)

// Texts never contain amounts: a push shows on the lock screen and passes through Google.
func notifyRules() []notify.Rule {
	return []notify.Rule{
		{Name: "bills", Find: findBills},
		{Name: "budget", Find: findBudgetAlerts},
		{Name: "idle", Find: findIdle},
		{Name: "summary", Find: findMonthEnd},
	}
}

func findBills(ctx context.Context, now time.Time) ([]notify.Candidate, error) {
	if now.Hour() < morningHour {
		return nil, nil
	}
	var rows []struct {
		UserID   string `db:"user_id"`
		Calendar string `db:"calendar"`
		RecurringItem
	}
	if err := db.DB.SelectContext(ctx, &rows, `SELECT r.*, u.budget_calendar AS calendar FROM users u JOIN
		(SELECT user_id, `+recurringColumns+` FROM recurring_items WHERE kind = 'expense') r ON r.user_id = u.id`); err != nil {
		return nil, err
	}
	var out []notify.Candidate
	for _, r := range rows {
		cal, _ := bs.ParseCalendar(r.Calendar)
		if c, ok := billReminder(r.UserID, r.RecurringItem, cal, now); ok {
			out = append(out, c)
		}
	}
	return out, nil
}

func billReminder(userID string, it RecurringItem, cal bs.Calendar, now time.Time) (notify.Candidate, bool) {
	next := it.nextDue(cal, now)
	due, err := time.Parse(dateLayout, next)
	if err != nil {
		return notify.Candidate{}, false
	}
	days := notify.DaysBetween(now, due)
	offset, ok := notify.DueOffset(days, billOffsets, billCatchUp)
	if !ok {
		return notify.Candidate{}, false
	}
	when := "today"
	switch {
	case days == 1:
		when = "tomorrow"
	case days > 1:
		when = fmt.Sprintf("in %d days", days)
	}
	return notify.Candidate{
		UserID: userID, Category: "bills",
		Key: fmt.Sprintf("bill:%s:%s:%d", it.ID, next, offset),
		Message: notify.Message{
			Title: fmt.Sprintf("%s is due %s", it.Name, when), Body: "Open the planner to see what else is coming up.",
			URL: "/planner", Tag: "bill:" + it.ID,
		},
	}, true
}

// monthFacts is the current month of one budget, as far as the rules need it.
type monthFacts struct {
	ID        string    `db:"id"`
	UserID    string    `db:"user_id"`
	Name      string    `db:"name"`
	End       time.Time `db:"end_date"`
	Budget    float64   `db:"budget"`
	NeedsPct  float64   `db:"goal_fundamentals_pct"`
	WantsPct  float64   `db:"goal_fun_pct"`
	NeedsUsed float64   `db:"needs"`
	WantsUsed float64   `db:"wants"`
	Calendar  string    `db:"calendar"`
}

// currentMonths lists the running month of everyone who has spending in it.
func currentMonths(ctx context.Context, now time.Time) ([]monthFacts, error) {
	var out []monthFacts
	err := db.DB.SelectContext(ctx, &out, `
		SELECT m.id, m.user_id, u.budget_calendar AS calendar, m.name, m.end_date, m.budget, m.goal_fundamentals_pct, m.goal_fun_pct,
		       COALESCE(SUM(e.amount) FILTER (WHERE e.bucket = 'Fundamentals'), 0) AS needs,
		       COALESCE(SUM(e.amount) FILTER (WHERE e.bucket = 'Fun Bucket'), 0) AS wants
		FROM budget_months m JOIN month_expenses e ON e.month_id = m.id JOIN users u ON u.id = m.user_id
		WHERE $1::date BETWEEN m.start_date AND m.end_date
		GROUP BY m.id, u.id`, now.Format(dateLayout))
	return out, err
}

func findBudgetAlerts(ctx context.Context, now time.Time) ([]notify.Candidate, error) {
	if now.Hour() < morningHour || now.Hour() >= quietHour {
		return nil, nil
	}
	months, err := currentMonths(ctx, now)
	if err != nil {
		return nil, err
	}
	var out []notify.Candidate
	for _, m := range months {
		cal, _ := bs.ParseCalendar(m.Calendar)
		limits, err := loadAllowances(m.UserID, cal, now)
		if err != nil {
			return nil, err
		}
		insights, err := loadInsights(m.UserID, cal, now)
		if err != nil {
			return nil, err
		}
		out = append(out, budgetAlerts(m, limits, insights)...)
	}
	return out, nil
}

// budgetAlerts are the warnings the Budget page shows: needs, wants and limits at 80% and 100%, unusual
// categories, and a month running ahead of the usual pace.
func budgetAlerts(m monthFacts, limits []Allowance, insights InsightsResponse) []notify.Candidate {
	var out []notify.Candidate
	add := func(topic, level, title, body string) {
		out = append(out, notify.Candidate{
			UserID: m.UserID, Category: "budget", Key: fmt.Sprintf("budget:%s:%s:%s", m.ID, topic, level),
			Message: notify.Message{Title: title, Body: body, URL: "/workbook", Tag: "budget:" + topic},
		})
	}
	used := func(topic, name, what string, spent, target float64) {
		switch {
		case spent <= 0 && target <= 0:
		case target <= 0 || spent >= target:
			add(topic, "100", fmt.Sprintf("%s is over its %s", name, what), "Open your budget to see by how much.")
		case spent >= target*warnShare:
			add(topic, "80", fmt.Sprintf("%s has used %.0f%% of its %s", name, math.Floor(spent/target*100), what), "Open your budget to see what is left for "+m.Name+".")
		}
	}
	// Same split as bucketTargets in the web app: needs and wants share the budget in the ratio of their percentages.
	if share := m.NeedsPct + m.WantsPct; m.Budget > 0 && share > 0 {
		if m.NeedsPct > 0 {
			used("needs", "Needs", "target", m.NeedsUsed, m.Budget*m.NeedsPct/share)
		}
		if m.WantsPct > 0 {
			used("wants", "Wants", "target", m.WantsUsed, m.Budget*m.WantsPct/share)
		}
	}
	limited := map[string]bool{}
	for _, a := range limits {
		key := strings.ToLower(a.Category)
		limited[key] = true
		used("limit:"+key, a.Category, "limit", a.Spent, a.Available)
	}
	unusual := 0
	for _, a := range insights.Anomalies {
		key := strings.ToLower(a.Category)
		if limited[key] || unusual == maxUnusual {
			continue // its limit already warns
		}
		unusual++
		add("unusual:"+key, "1", fmt.Sprintf("%s is %.0f%% above your usual", a.Category, a.PctOver), "It is higher than in your last few months.")
	}
	if insights.Pace != nil {
		add("pace", "1", "Spending is ahead of your usual pace",
			fmt.Sprintf("At this pace %s ends about %.0f%% above your usual.", m.Name, insights.Pace.PctOver))
	}
	return out
}

func findIdle(ctx context.Context, now time.Time) ([]notify.Candidate, error) {
	if now.Hour() < eveningHour || now.Hour() >= quietHour {
		return nil, nil
	}
	var rows []struct {
		UserID string    `db:"user_id"`
		Last   time.Time `db:"last"`
	}
	if err := db.DB.SelectContext(ctx, &rows, `SELECT user_id, MAX(created_at) AS last FROM transactions
		WHERE is_deleted = false AND user_id IS NOT NULL GROUP BY user_id`); err != nil {
		return nil, err
	}
	var out []notify.Candidate
	for _, r := range rows {
		if c, ok := idleReminder(r.UserID, r.Last.In(now.Location()), now); ok {
			out = append(out, c)
		}
	}
	return out, nil
}

func idleReminder(userID string, last, now time.Time) (notify.Candidate, bool) {
	days := notify.DaysBetween(last, now)
	if days >= 2*idleDays[0] {
		return notify.Candidate{}, false // stopped using it; do not nag
	}
	for _, d := range idleDays {
		if days >= d {
			return notify.Candidate{
				UserID: userID, Category: "idle", Key: fmt.Sprintf("idle:%s:%s:%d", userID, last.Format(dateLayout), d),
				Message: notify.Message{
					Title: fmt.Sprintf("Nothing added for %d days", days), Body: "Add what you spent so your prediction stays right.",
					URL: "/?add=1", Tag: "idle",
				},
			}, true
		}
	}
	return notify.Candidate{}, false
}

func findMonthEnd(ctx context.Context, now time.Time) ([]notify.Candidate, error) {
	if now.Hour() < morningHour {
		return nil, nil
	}
	if daysLeft(bs.Nepali, now) > monthEndDays && daysLeft(bs.English, now) > monthEndDays {
		return nil, nil
	}
	months, err := currentMonths(ctx, now)
	if err != nil {
		return nil, err
	}
	var out []notify.Candidate
	for _, m := range months {
		cal, _ := bs.ParseCalendar(m.Calendar)
		left, when := daysLeft(cal, now), "today"
		if left > monthEndDays {
			continue
		}
		if left == 2 {
			when = "tomorrow"
		}
		out = append(out, notify.Candidate{
			UserID: m.UserID, Category: "summary", Key: "summary:" + m.ID,
			Message: notify.Message{Title: fmt.Sprintf("%s ends %s", m.Name, when), Body: "See how the month went and what next month may cost.", URL: "/", Tag: "summary"},
		})
	}
	return out, nil
}

// daysLeft counts the days of the running month that are left, today included.
func daysLeft(cal bs.Calendar, now time.Time) int {
	_, end := bs.Containing(cal, now).Range()
	return notify.DaysBetween(now, end) + 1
}
