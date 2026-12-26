package cmd

import (
	"database/sql"
	"errors"
	"masanta-api/bs"
	"masanta-api/db"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
)

var errNoRows = sql.ErrNoRows

const dateLayout = "2006-01-02"

// maxAutoBackfill caps how many missing months are auto-created in one go.
const maxAutoBackfill = 24

type monthRow struct {
	ID        string    `db:"id"`
	Name      string    `db:"name"`
	StartDate time.Time `db:"start_date"`
	EndDate   time.Time `db:"end_date"`
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// monthForRow resolves which month a stored row represents. For a Nepali budget a parseable
// name (with year) wins; otherwise the middle of the stored date range decides.
func monthForRow(cal bs.Calendar, r monthRow) bs.Month {
	mid := dateOnly(r.StartDate).AddDate(0, 0, int(dateOnly(r.EndDate).Sub(dateOnly(r.StartDate)).Hours()/48))
	if cal == bs.English {
		return bs.Containing(cal, mid)
	}
	if idx, year, ok := bs.Parse(r.Name); ok && year != 0 {
		return bs.Month{Year: year, Index: idx}
	}
	m := bs.Containing(cal, mid)
	if idx, _, ok := bs.Parse(r.Name); ok {
		m.Index = idx
	}
	return m
}

// normalizeLegacyMonths rewrites months created under the old fixed-English-day
// model (or typed by hand, e.g. "Asaar 2083") to the canonical Nepali label and
// the real Nepali calendar date range, so auto-created months never duplicate them.
// Only for budgets with Nepali months; an English month found there is left alone.
func normalizeLegacyMonths(userID string) error {
	var rows []monthRow
	if err := db.DB.Select(&rows, `SELECT id, name, start_date, end_date FROM budget_months WHERE user_id = $1`, userID); err != nil {
		return err
	}
	taken := make(map[string]bool, len(rows))
	for _, r := range rows {
		taken[r.Name] = true
	}
	for _, r := range rows {
		if _, english := bs.ParseEnglish(r.Name); english {
			continue // its totals belong to its own dates; a new name and dates would make them wrong
		}
		m := monthForRow(bs.Nepali, r)
		start, end := m.Range()
		label := m.Label()
		if r.Name != label && taken[label] {
			label = r.Name // canonical name already used by another row; only fix dates
		}
		if r.Name == label && dateOnly(r.StartDate).Equal(start) && dateOnly(r.EndDate).Equal(end) {
			continue
		}
		if _, err := db.DB.Exec(`UPDATE budget_months SET name = $1, start_date = $2, end_date = $3 WHERE id = $4`,
			label, start.Format(dateLayout), end.Format(dateLayout), r.ID); err != nil {
			return err
		}
		delete(taken, r.Name)
		taken[label] = true
	}
	return nil
}

// closingBalance is what is left of a month: opening balance + income - expenses - money lent.
func closingBalance(q sqlx.Queryer, monthID string) (float64, error) {
	var closing float64
	err := sqlx.Get(q, &closing, `
		SELECT bm.starting_balance + bm.total_net_income - bm.lent
		       - COALESCE((SELECT SUM(amount) FROM month_expenses WHERE month_id = bm.id), 0)
		FROM budget_months bm WHERE bm.id = $1`, monthID)
	return closing, err
}

type monthSeed struct {
	Month           bs.Month
	StartingBalance float64
	Budget          float64
	FundPct         float64
	FunPct          float64
	FuturePct       float64
	CarryFromID     string // previous month whose account balances are copied
}

// insertMonth creates a month row (plus carried-over accounts). It returns an
// empty id when the month already exists, and errOtherCalendar when the budget's calendar just changed.
func insertMonth(userID string, s monthSeed) (string, error) {
	if s.FundPct+s.FunPct+s.FuturePct <= 0 {
		s.FundPct, s.FunPct, s.FuturePct = 40, 40, 20
	}
	start, end := s.Month.Range()

	tx, cal, err := beginBudget(userID)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if cal != s.Month.Cal {
		return "", errOtherCalendar
	}

	var id string
	err = tx.Get(&id, `
		INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct)
		VALUES ($1, $2, $3, $4, $5, 0, $6, $7, $8, $9)
		ON CONFLICT (user_id, name) DO NOTHING
		RETURNING id`,
		userID, s.Month.Label(), start.Format(dateLayout), end.Format(dateLayout),
		s.StartingBalance, s.Budget, s.FundPct, s.FunPct, s.FuturePct)
	if err != nil {
		if errors.Is(err, errNoRows) {
			return "", nil
		}
		return "", err
	}

	if s.CarryFromID != "" {
		if _, err := tx.Exec(`
			INSERT INTO month_accounts (month_id, account, amount, currency)
			SELECT $1, account, amount, currency FROM month_accounts WHERE month_id = $2`, id, s.CarryFromID); err != nil {
			return "", err
		}
	}
	var accCount int
	if err := tx.Get(&accCount, `SELECT COUNT(*) FROM month_accounts WHERE month_id = $1`, id); err != nil {
		return "", err
	}
	if accCount == 0 {
		for _, acc := range defaultAccounts {
			if _, err := tx.Exec(`INSERT INTO month_accounts (month_id, account, amount) VALUES ($1, $2, 0) ON CONFLICT DO NOTHING`, id, acc); err != nil {
				return "", err
			}
		}
	}
	if err := applyRecurring(tx, userID, id, s.Month); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

var defaultAccounts = []string{"Cash", "eSewa", "LSL", "PCBL", "Khalti", "GFIL"}

// seedFromPrevious builds the carry-over seed for month m using the closest earlier month.
func seedFromPrevious(userID string, m bs.Month) (monthSeed, error) {
	seed := monthSeed{Month: m}
	start, _ := m.Range()

	var prev struct {
		ID        string  `db:"id"`
		Budget    float64 `db:"budget"`
		FundPct   float64 `db:"goal_fundamentals_pct"`
		FunPct    float64 `db:"goal_fun_pct"`
		FuturePct float64 `db:"goal_future_pct"`
	}
	err := db.DB.Get(&prev, `
		SELECT id, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct
		FROM budget_months
		WHERE user_id = $1 AND start_date < $2
		ORDER BY start_date DESC LIMIT 1`, userID, start.Format(dateLayout))
	if errors.Is(err, errNoRows) {
		return seed, nil
	}
	if err != nil {
		return seed, err
	}
	closing, err := closingBalance(db.DB, prev.ID)
	if err != nil {
		return seed, err
	}
	seed.StartingBalance = closing
	seed.Budget = prev.Budget
	seed.FundPct, seed.FunPct, seed.FuturePct = prev.FundPct, prev.FunPct, prev.FuturePct
	seed.CarryFromID = prev.ID
	return seed, nil
}

// EnsureCurrentMonths guarantees the user has a row for every month up to and including the current one,
// carrying balances forward from the last month. It returns the calendar the budget follows.
func EnsureCurrentMonths(userID string, now time.Time) (bs.Calendar, error) {
	cal, err := budgetCalendar(db.DB, userID)
	if err != nil {
		return cal, err
	}
	err = ensureMonths(userID, cal, now)
	if errors.Is(err, errOtherCalendar) { // changed on another device in this very moment
		if cal, err = budgetCalendar(db.DB, userID); err == nil {
			err = ensureMonths(userID, cal, now)
		}
	}
	return cal, err
}

func ensureMonths(userID string, cal bs.Calendar, now time.Time) error {
	if cal == bs.Nepali {
		if err := normalizeLegacyMonths(userID); err != nil {
			return err
		}
	}
	current := bs.Containing(cal, now)

	var rows []monthRow
	if err := db.DB.Select(&rows, `SELECT id, name, start_date, end_date FROM budget_months WHERE user_id = $1 ORDER BY start_date DESC LIMIT 1`, userID); err != nil {
		return err
	}

	next := current
	if len(rows) > 0 {
		next = monthForRow(cal, rows[0]).Next()
	}
	if earliest := current.Add(1 - maxAutoBackfill); next.Before(earliest) {
		next = earliest
	}

	for m := next; !current.Before(m); m = m.Next() {
		seed, err := seedFromPrevious(userID, m)
		if err != nil {
			return err
		}
		if _, err := insertMonth(userID, seed); err != nil {
			return err
		}
	}
	return nil
}

// periodInfo describes progress through a month for a given day.
func periodInfo(start, end, today time.Time) (daysTotal, daysLeft int) {
	start, end, today = dateOnly(start), dateOnly(end), dateOnly(today)
	daysTotal = int(end.Sub(start).Hours()/24) + 1
	switch {
	case today.Before(start):
		daysLeft = daysTotal
	case today.After(end):
		daysLeft = 0
	default:
		daysLeft = int(end.Sub(today).Hours()/24) + 1
	}
	return
}

func trimLabel(s string) string { return strings.Join(strings.Fields(s), " ") }
