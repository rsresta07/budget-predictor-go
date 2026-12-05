package cmd

import (
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"budget-predictor/bs"

	"github.com/jmoiron/sqlx"
)

// futureBucketName is the savings bucket.
const futureBucketName = "Future You"

// moveGoal changes a savings goal's collected amount by delta (never below zero) and records
// the movement in the ledger against a Nepali month, so the goal has a history. A name with no
// goal is not an error: only goals named like the expense are touched.
func moveGoal(tx *sqlx.Tx, userID, name string, monthStart time.Time, delta float64, kind string) error {
	var cur struct {
		Name      string  `db:"name"`
		Collected float64 `db:"collected_total"`
	}
	err := tx.Get(&cur, `SELECT name, collected_total FROM savings_plans WHERE user_id = $1 AND LOWER(name) = LOWER($2) FOR UPDATE`, userID, strings.TrimSpace(name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	applied := math.Max(0, cur.Collected+delta) - cur.Collected
	if math.Abs(applied) < 0.005 {
		return nil
	}
	if _, err := tx.Exec(`UPDATE savings_plans SET collected_total = collected_total + $3 WHERE user_id = $1 AND name = $2`, userID, cur.Name, applied); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO savings_ledger (user_id, name, month_start, delta, kind) VALUES ($1, $2, $3, $4, $5)`,
		userID, cur.Name, monthStart.Format(dateLayout), applied, kind)
	return err
}

// monthStartOf returns the first day of a stored month.
func monthStartOf(q sqlx.Queryer, monthID string) (time.Time, error) {
	var start time.Time
	err := sqlx.Get(q, &start, `SELECT start_date FROM budget_months WHERE id = $1`, monthID)
	return start, err
}

// monthStartFor is the first day of the Nepali month containing now.
func monthStartFor(now time.Time) time.Time {
	start, _ := bs.Containing(now).Range()
	return start
}

// savingsAt rebuilds what the goals held at the start of a month: today's total minus every
// movement recorded after that month began.
func savingsAt(total float64, ledger []ledgerRow, monthStart time.Time) float64 {
	v := total
	for _, l := range ledger {
		if l.MonthStart.After(monthStart) {
			v -= l.Delta
		}
	}
	return math.Max(0, math.Round(v*100)/100)
}

type ledgerRow struct {
	MonthStart time.Time `db:"month_start"`
	Delta      float64   `db:"delta"`
}
