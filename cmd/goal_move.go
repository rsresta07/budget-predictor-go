package cmd

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"masanta-api/bs"

	"github.com/labstack/echo/v4"
)

type MoveGoalRequest struct {
	Goal      string  `json:"goal"`
	Account   string  `json:"account"`
	Amount    float64 `json:"amount"`    // NPR
	Direction string  `json:"direction"` // "to_goal" | "to_account"
	// KeepIn is the account that holds the goal's money, or held it when it comes back. Empty means Account.
	KeepIn string `json:"keep_in"`
}

// MoveGoalMoneyHandler moves money between an account and a savings goal in the current month.
//
// It is saved as an entry like any other, so the account, the goal and the month sheet change together and
// the goal's history shows it. Net worth is unchanged by a move.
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
	if _, err := EnsureCurrentMonths(userID, now); err != nil {
		return fail(c, err)
	}
	tx, cal, err := beginBudget(userID)
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	var month struct {
		ID    string    `db:"id"`
		Start time.Time `db:"start_date"`
	}
	if err := tx.Get(&month, `SELECT id, start_date FROM budget_months WHERE user_id = $1 AND name = $2`, userID, bs.Containing(cal, now).Label()); err != nil {
		return fail(c, err)
	}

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

	amount := req.Amount
	if req.Direction == "to_goal" && inAccount > acc.Amount+0.004 {
		return bad(c, fmt.Sprintf("%s holds only %.2f %s", acc.Account, acc.Amount, normaliseCurrency(acc.Currency)))
	}
	if req.Direction == "to_account" {
		if req.Amount > goal.Collected+0.004 {
			return bad(c, fmt.Sprintf("%s holds only %.2f", goal.Name, goal.Collected))
		}
		amount = -amount // comes out of savings; it is not income
	}
	rates, err := entryRates()
	if err != nil {
		return fail(c, err)
	}
	move := Entry{Kind: "expense", Category: goal.Name, Name: goal.Name, Amount: amount, Date: now.Format(dateLayout), Account: acc.Account, ToAccount: req.KeepIn, Bucket: futureBucketName}
	if err := move.normalise(); err != nil {
		return entryFail(c, err)
	}
	if _, err := saveEntry(tx, userID, actorOf(c, userID), move, rates); err != nil {
		return entryFail(c, err)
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
