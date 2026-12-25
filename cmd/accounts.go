package cmd

import (
	"budget-predictor/db"
	"net/http"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	"github.com/lib/pq"
)

type setAsideRow struct {
	MonthID string  `db:"month_id"`
	Start   float64 `db:"start"`
	Now     float64 `db:"now"`
}

// setAside is the NPR each month's savings accounts held at its start and hold now. The start is the
// balance the month before ended with; an account that month did not have counts as unchanged. The earlier
// month is looked up here because a page of history does not hold it.
func setAside(q sqlx.Queryer, monthIDs []string) ([]setAsideRow, error) {
	var out []setAsideRow
	err := sqlx.Select(q, &out, `
		SELECT a.month_id, ROUND(SUM(a.amount * COALESCE(r.npr_per_unit, CASE WHEN a.currency = 'NPR' THEN 1 ELSE 0 END)), 2) AS now,
		       ROUND(SUM(COALESCE(p.amount * COALESCE(pr.npr_per_unit, CASE WHEN p.currency = 'NPR' THEN 1 ELSE 0 END),
		                          a.amount * COALESCE(r.npr_per_unit, CASE WHEN a.currency = 'NPR' THEN 1 ELSE 0 END))), 2) AS start
		FROM month_accounts a
		JOIN budget_months m ON m.id = a.month_id
		JOIN account_prefs ap ON ap.user_id = m.user_id AND ap.savings AND LOWER(ap.account) = LOWER(a.account)
		LEFT JOIN LATERAL (SELECT id FROM budget_months WHERE user_id = m.user_id AND start_date < m.start_date ORDER BY start_date DESC LIMIT 1) prev ON true
		LEFT JOIN month_accounts p ON p.month_id = prev.id AND LOWER(p.account) = LOWER(a.account)
		LEFT JOIN exchange_rates r ON r.currency = a.currency
		LEFT JOIN exchange_rates pr ON pr.currency = p.currency
		WHERE a.month_id = ANY($1) GROUP BY a.month_id`, pq.Array(monthIDs))
	return out, err
}

// saveAccountPref remembers whether an account is for savings. keep leaves an earlier choice alone.
func saveAccountPref(q sqlx.Execer, userID, account string, savings, keep bool) error {
	onConflict := `DO UPDATE SET savings = EXCLUDED.savings`
	if keep {
		onConflict = `DO NOTHING`
	}
	_, err := q.Exec(`INSERT INTO account_prefs (user_id, account, savings) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, LOWER(account)) `+onConflict, userID, account, savings)
	return err
}

type accountPref struct {
	Account string `json:"account" db:"account"`
	Savings bool   `json:"savings" db:"savings"`
}

func accountPrefs(q sqlx.Queryer, userID string) ([]accountPref, error) {
	out := []accountPref{}
	err := sqlx.Select(q, &out, `SELECT account, savings FROM account_prefs WHERE user_id = $1 ORDER BY account`, userID)
	return out, err
}

// SetAccountSavingsHandler chooses whether an account is money to spend or savings. It moves no money: only
// what the months show as started with, saved and left changes, in every month.
func SetAccountSavingsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req accountPref
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	req.Account = trimLabel(req.Account)
	var known bool
	if err := db.DB.Get(&known, `SELECT EXISTS (SELECT 1 FROM month_accounts a JOIN budget_months m ON m.id = a.month_id
		WHERE m.user_id = $1 AND LOWER(a.account) = LOWER($2))`, userID, req.Account); err != nil {
		return fail(c, err)
	}
	if !known {
		return bad(c, "you have no account with that name")
	}
	if err := saveAccountPref(db.DB, userID, req.Account, req.Savings, false); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, req)
}
