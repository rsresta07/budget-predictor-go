package cmd

import (
	"masanta-api/bs"
	"masanta-api/db"
	"net/http"
	"sort"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
)

// RecurringItem is a rent/salary/subscription that is added to every new month.
type RecurringItem struct {
	ID     string  `json:"id" db:"id"`
	Kind   string  `json:"kind" db:"kind"` // "expense" | "income"
	Name   string  `json:"name" db:"name"`
	Bucket string  `json:"bucket" db:"bucket"` // expenses only
	Amount float64 `json:"amount" db:"amount"`
	// Frequency is weekly, monthly, quarterly or yearly (default monthly).
	Frequency string `json:"frequency" db:"frequency"`
	// DueDay is the weekday (0 = Sunday) for weekly items, otherwise the day of the month (1-32).
	DueDay int `json:"due_day" db:"due_day"`
	// DueMonth is the month of the budget's calendar (1 = Baisakh or January) a quarterly/yearly item first falls due.
	DueMonth int `json:"due_month" db:"due_month"`
	// Derived, not stored.
	MonthlyCost float64 `json:"monthly_cost" db:"-"`
	NextDue     string  `json:"next_due" db:"-"`
}

const recurringColumns = `id, kind, name, bucket, amount, frequency, due_day, due_month`

// occursIn reports whether the item falls due at least once in the month.
func (it RecurringItem) occursIn(m bs.Month) bool {
	m = m.Normalize()
	switch it.Frequency {
	case "quarterly":
		return ((m.Index-(it.DueMonth-1))%3+3)%3 == 0
	case "yearly":
		return m.Index == it.DueMonth-1
	}
	return true
}

// weekdayCount counts how many times the weekday falls inside the month.
func weekdayCount(m bs.Month, weekday int) int {
	start, end := m.Range()
	n := 0
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		if int(d.Weekday()) == weekday {
			n++
		}
	}
	return n
}

// postingAmount is the amount to add to month m (0 when the item is not due in it).
func (it RecurringItem) postingAmount(m bs.Month) float64 {
	if it.Frequency == "weekly" {
		return it.Amount * float64(weekdayCount(m, it.DueDay))
	}
	if !it.occursIn(m) {
		return 0
	}
	return it.Amount
}

// monthlyCost normalises the item to a per-month figure for the subscription audit.
func (it RecurringItem) monthlyCost() float64 {
	switch it.Frequency {
	case "weekly":
		return it.Amount * 52 / 12
	case "quarterly":
		return it.Amount / 3
	case "yearly":
		return it.Amount / 12
	}
	return it.Amount
}

// nextDue is the first due date on or after today (empty if none within two years).
func (it RecurringItem) nextDue(cal bs.Calendar, today time.Time) string {
	today = dateOnly(today)
	if it.Frequency == "weekly" {
		for i := 0; i < 7; i++ {
			d := today.AddDate(0, 0, i)
			if int(d.Weekday()) == it.DueDay {
				return d.Format(dateLayout)
			}
		}
		return ""
	}
	m := bs.Containing(cal, today)
	for i := 0; i < 26; i++ {
		if it.occursIn(m) {
			start, _ := m.Range()
			day := it.DueDay
			if day < 1 {
				day = 1
			}
			if day > m.Days() {
				day = m.Days()
			}
			if d := start.AddDate(0, 0, day-1); !d.Before(today) {
				return d.Format(dateLayout)
			}
		}
		m = m.Next()
	}
	return ""
}

func (it *RecurringItem) fillDerived(cal bs.Calendar, now time.Time) {
	it.MonthlyCost = it.monthlyCost()
	it.NextDue = it.nextDue(cal, now)
}

// normalise validates frequency/due fields and fills defaults.
func (it *RecurringItem) normalise() string {
	if it.Frequency == "" {
		it.Frequency = "monthly"
	}
	switch it.Frequency {
	case "weekly":
		if it.DueDay < 0 || it.DueDay > 6 {
			return "weekday must be 0 (Sunday) to 6 (Saturday)"
		}
		it.DueMonth = 0
	case "monthly":
		if it.DueDay == 0 {
			it.DueDay = 1
		}
		it.DueMonth = 0
	case "quarterly", "yearly":
		if it.DueDay == 0 {
			it.DueDay = 1
		}
		if it.DueMonth < 1 || it.DueMonth > 12 {
			return "due_month must be 1 to 12"
		}
	default:
		return "frequency must be weekly, monthly, quarterly or yearly"
	}
	if it.Frequency != "weekly" && (it.DueDay < 1 || it.DueDay > 32) {
		return "due_day must be 1 to 32"
	}
	return ""
}

// applyRecurring adds every recurring item to a month, merging with rows already there.
func applyRecurring(tx *sqlx.Tx, userID, monthID string, m bs.Month) error {
	var items []RecurringItem
	if err := tx.Select(&items, `SELECT `+recurringColumns+` FROM recurring_items WHERE user_id = $1`, userID); err != nil {
		return err
	}
	return applyItems(tx, monthID, m, items)
}

func applyItems(tx *sqlx.Tx, monthID string, m bs.Month, items []RecurringItem) error {
	hasIncome := false
	var userID string
	var monthStart time.Time
	for _, it := range items {
		amount := it.postingAmount(m)
		if amount <= 0 {
			continue
		}
		it.Amount = amount
		if it.Kind == "income" {
			hasIncome = true
			if _, err := tx.Exec(`
				INSERT INTO month_incomes (month_id, source, amount) VALUES ($1, $2, $3)
				ON CONFLICT (month_id, source) DO UPDATE SET amount = month_incomes.amount + EXCLUDED.amount`,
				monthID, it.Name, it.Amount); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(`
			INSERT INTO month_expenses (month_id, category, bucket, amount) VALUES ($1, $2, $3, $4)
			ON CONFLICT (month_id, category, bucket) DO UPDATE SET amount = month_expenses.amount + EXCLUDED.amount`,
			monthID, it.Name, it.Bucket, it.Amount); err != nil {
			return err
		}
		// A recurring Future You deposit is a deposit into the goal of the same name.
		if it.Bucket == futureBucketName {
			if userID == "" {
				if err := tx.Get(&userID, `SELECT user_id FROM budget_months WHERE id = $1`, monthID); err != nil {
					return err
				}
				var err error
				if monthStart, err = monthStartOf(tx, monthID); err != nil {
					return err
				}
			}
			if err := moveGoal(tx, userID, it.Name, monthStart, it.Amount, "recurring", ""); err != nil {
				return err
			}
		}
	}
	if hasIncome {
		if _, err := tx.Exec(`
			UPDATE budget_months SET total_net_income = COALESCE((SELECT SUM(amount) FROM month_incomes WHERE month_id = $1), 0)
			WHERE id = $1`, monthID); err != nil {
			return err
		}
	}
	return nil
}

// RecurringSummary covers every rule, not just the page: the subscription audit totals.
type RecurringSummary struct {
	MonthlyExpense float64 `json:"monthly_expense"`
	YearlyExpense  float64 `json:"yearly_expense"`
	MonthlyIncome  float64 `json:"monthly_income"`
}

// GetRecurringHandler lists rules soonest-due first, one page at a time. Query: page, limit (max 20), search.
func GetRecurringHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	page, limit, _ := pageArgs(c, defaultPageSize)
	term := searchTerm(c)

	// Due dates are computed in Go, so sorting and slicing happen here; a user has few rules.
	var all []RecurringItem
	if err := db.DB.Select(&all, `SELECT `+recurringColumns+` FROM recurring_items WHERE user_id = $1 AND ($2 = '' OR name ILIKE $3) ORDER BY kind, name`, userID, term, likePattern(term)); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	cal, err := budgetCalendar(db.DB, userID)
	if err != nil {
		return fail(c, err)
	}
	now := time.Now()
	var summary RecurringSummary
	for i := range all {
		all[i].fillDerived(cal, now)
		if all[i].Kind == "income" {
			summary.MonthlyIncome += all[i].MonthlyCost
		} else {
			summary.MonthlyExpense += all[i].MonthlyCost
		}
	}
	summary.YearlyExpense = summary.MonthlyExpense * 12
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i].NextDue, all[j].NextDue
		if a == "" || b == "" {
			return a != "" // rules with no upcoming date go last
		}
		return a < b
	})
	return c.JSON(http.StatusOK, makePage(slicePage(all, page, limit), len(all), page, limit, summary))
}

// CreateRecurringHandler saves the rule and applies it once to the current month so it takes effect immediately.
func CreateRecurringHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	var req struct {
		RecurringItem
		Calendar string `json:"calendar"` // the one DueDay and DueMonth are in
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	req.Name = trimLabel(req.Name)
	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}
	if !(req.Amount > 0) {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "amount must be greater than zero"})
	}
	if msg := req.normalise(); msg != "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": msg})
	}
	switch req.Kind {
	case "income":
		req.Bucket = ""
	case "expense":
		if !validBucket(req.Bucket) {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "bucket must be Fundamentals, Fun Bucket or Future You"})
		}
	default:
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "kind must be expense or income"})
	}

	if _, err := EnsureCurrentMonths(userID, time.Now()); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	tx, cal, err := beginBudget(userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	defer func() { _ = tx.Rollback() }()
	if !sameCalendar(req.Calendar, cal) {
		return otherCalendar(c, cal)
	}

	err = tx.Get(&req.ID, `
		INSERT INTO recurring_items (user_id, kind, name, bucket, amount, frequency, due_day, due_month) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (user_id, kind, name, bucket) DO NOTHING RETURNING id`,
		userID, req.Kind, req.Name, req.Bucket, req.Amount, req.Frequency, req.DueDay, req.DueMonth)
	if err != nil {
		if err == errNoRows {
			return c.JSON(http.StatusConflict, map[string]string{"error": "a recurring item with that name already exists"})
		}
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	var monthID string
	current := bs.Containing(cal, time.Now())
	if err := tx.Get(&monthID, `SELECT id FROM budget_months WHERE user_id = $1 AND name = $2`, userID, current.Label()); err == nil {
		if err := applyItems(tx, monthID, current, []RecurringItem{req.RecurringItem}); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
	}
	if err := tx.Commit(); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	req.fillDerived(cal, time.Now())
	return c.JSON(http.StatusCreated, req.RecurringItem)
}

func DeleteRecurringHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	res, err := db.DB.Exec(`DELETE FROM recurring_items WHERE id = $1 AND user_id = $2`, c.Param("id"), userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "recurring item not found"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}
