package cmd

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"budget-predictor/bs"
	"budget-predictor/db"

	"github.com/labstack/echo/v4"
)

type MoveGoalRequest struct {
	Goal      string  `json:"goal"`
	Account   string  `json:"account"`
	Amount    float64 `json:"amount"`    // NPR
	Direction string  `json:"direction"` // "to_goal" | "to_account"
}

// MoveGoalMoneyHandler moves money between an account and a savings goal in the current Nepali month.
//
// One step changes all three places that hold the figure, so nothing is counted twice:
// the account balance, the goal's collected amount (with a ledger row), and the month sheet
// (a Future You row named like the goal). Net worth is unchanged by a move.
func MoveGoalMoneyHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req MoveGoalRequest
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	req.Amount = math.Round(req.Amount*100) / 100
	if !(req.Amount > 0) {
		return bad(c, "amount must be greater than zero")
	}
	if req.Direction != "to_goal" && req.Direction != "to_account" {
		return bad(c, "direction must be to_goal or to_account")
	}
	if strings.TrimSpace(req.Goal) == "" || strings.TrimSpace(req.Account) == "" {
		return bad(c, "goal and account are required")
	}

	now := time.Now()
	if err := EnsureCurrentMonths(userID, now); err != nil {
		return fail(c, err)
	}
	var month struct {
		ID    string    `db:"id"`
		Start time.Time `db:"start_date"`
	}
	if err := db.DB.Get(&month, `SELECT id, start_date FROM budget_months WHERE user_id = $1 AND name = $2`, userID, bs.Containing(now).Label()); err != nil {
		return fail(c, err)
	}

	tx, err := db.DB.Beginx()
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()

	var acc struct {
		Account  string  `db:"account"`
		Amount   float64 `db:"amount"`
		Currency string  `db:"currency"`
	}
	if err := tx.Get(&acc, `SELECT account, amount, currency FROM month_accounts WHERE month_id = $1 AND LOWER(account) = LOWER($2) FOR UPDATE`, month.ID, strings.TrimSpace(req.Account)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "account not found in this month"})
		}
		return fail(c, err)
	}
	// Amounts are in NPR; the account may hold another currency.
	ratePerUnit := 1.0
	if cur := normaliseCurrency(acc.Currency); cur != baseCurrency {
		t, err := ensureRates(false)
		if err != nil {
			return fail(c, err)
		}
		r, ok := t.Rates[cur]
		if !ok || r <= 0 {
			return bad(c, "no exchange rate for "+cur+" yet; refresh rates in Settings")
		}
		ratePerUnit = r
	}
	inAccount := math.Round(req.Amount/ratePerUnit*100) / 100 // in the account's own currency

	var goal struct {
		Name      string  `db:"name"`
		Collected float64 `db:"collected_total"`
	}
	if err := tx.Get(&goal, `SELECT name, collected_total FROM savings_plans WHERE user_id = $1 AND LOWER(name) = LOWER($2) FOR UPDATE`, userID, strings.TrimSpace(req.Goal)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "savings goal not found"})
		}
		return fail(c, err)
	}

	if req.Direction == "to_goal" {
		if inAccount > acc.Amount+0.004 {
			return bad(c, fmt.Sprintf("%s holds only %.2f %s", acc.Account, acc.Amount, normaliseCurrency(acc.Currency)))
		}
		if err := moveGoal(tx, userID, goal.Name, month.Start, req.Amount, "transfer"); err != nil {
			return fail(c, err)
		}
		// The deposit appears on the month sheet like any other Future You deposit.
		res, err := tx.Exec(`UPDATE month_expenses SET amount = amount + $3 WHERE month_id = $1 AND bucket = 'Future You' AND LOWER(category) = LOWER($2)`, month.ID, goal.Name, req.Amount)
		if err != nil {
			return fail(c, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			if _, err := tx.Exec(`INSERT INTO month_expenses (month_id, category, bucket, amount) VALUES ($1, $2, 'Future You', $3)`, month.ID, goal.Name, req.Amount); err != nil {
				return fail(c, err)
			}
		}
		if _, err := tx.Exec(`UPDATE month_accounts SET amount = amount - $3 WHERE month_id = $1 AND account = $2`, month.ID, acc.Account, inAccount); err != nil {
			return fail(c, err)
		}
	} else {
		if req.Amount > goal.Collected+0.004 {
			return bad(c, fmt.Sprintf("%s holds only %.2f", goal.Name, goal.Collected))
		}
		if err := moveGoal(tx, userID, goal.Name, month.Start, -req.Amount, "transfer"); err != nil {
			return fail(c, err)
		}
		// Take it back off this month's deposit first; anything beyond that is money returning, so it is income.
		var deposited float64
		if err := tx.Get(&deposited, `SELECT COALESCE(SUM(amount), 0) FROM month_expenses WHERE month_id = $1 AND bucket = 'Future You' AND LOWER(category) = LOWER($2)`, month.ID, goal.Name); err != nil {
			return fail(c, err)
		}
		undo := math.Min(deposited, req.Amount)
		if undo > 0 {
			if _, err := tx.Exec(`UPDATE month_expenses SET amount = GREATEST(0, amount - $3) WHERE month_id = $1 AND bucket = 'Future You' AND LOWER(category) = LOWER($2)`, month.ID, goal.Name, undo); err != nil {
				return fail(c, err)
			}
			if _, err := tx.Exec(`DELETE FROM month_expenses WHERE month_id = $1 AND amount < 0.005`, month.ID); err != nil {
				return fail(c, err)
			}
		}
		if rest := math.Round((req.Amount-undo)*100) / 100; rest > 0.004 {
			if _, err := tx.Exec(`
				INSERT INTO month_incomes (month_id, source, amount) VALUES ($1, $2, $3)
				ON CONFLICT (month_id, source) DO UPDATE SET amount = month_incomes.amount + EXCLUDED.amount`,
				month.ID, "Withdrawn from "+goal.Name, rest); err != nil {
				return fail(c, err)
			}
			if _, err := tx.Exec(`UPDATE budget_months SET total_net_income = COALESCE((SELECT SUM(amount) FROM month_incomes WHERE month_id = $1), 0) WHERE id = $1`, month.ID); err != nil {
				return fail(c, err)
			}
		}
		if _, err := tx.Exec(`UPDATE month_accounts SET amount = amount + $3 WHERE month_id = $1 AND account = $2`, month.ID, acc.Account, inAccount); err != nil {
			return fail(c, err)
		}
	}

	var out struct {
		Goal    float64 `json:"goal_collected" db:"goal"`
		Account float64 `json:"account_amount" db:"account"`
	}
	if err := tx.Get(&out.Goal, `SELECT collected_total FROM savings_plans WHERE user_id = $1 AND name = $2`, userID, goal.Name); err != nil {
		return fail(c, err)
	}
	if err := tx.Get(&out.Account, `SELECT amount FROM month_accounts WHERE month_id = $1 AND account = $2`, month.ID, acc.Account); err != nil {
		return fail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"goal":             goal.Name,
		"account":          acc.Account,
		"goal_collected":   out.Goal,
		"account_amount":   out.Account,
		"account_currency": normaliseCurrency(acc.Currency),
	})
}
