package cmd

import (
	"budget-predictor/db"
	"budget-predictor/xlsx"
	"database/sql"
	"errors"
	"github.com/lib/pq"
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

// SavingsGoal is a goal as the Savings page sees it, with how fast it has been growing.
type SavingsGoal struct {
	xlsx.SavingsPlanItem
	TargetDate string `json:"target_date" db:"target_date"`
	// MonthlyPace is the average deposit per month over the last finished months (or this month if none).
	MonthlyPace float64 `json:"monthly_pace" db:"-"`
	PaceMonths  int     `json:"pace_months" db:"-"`
}

const paceWindow = 3

// goalPace averages deposits over up to paceWindow months. months are newest first; a month
// with no deposit counts as zero, so a goal that was skipped lowers its pace.
func goalPace(deposits map[string]float64, months []string) (float64, int) {
	if len(months) > paceWindow {
		months = months[:paceWindow]
	}
	if len(months) == 0 {
		return 0, 0
	}
	var sum float64
	for _, m := range months {
		sum += deposits[m]
	}
	return math.Round(sum/float64(len(months))*100) / 100, len(months)
}

// fillGoalPace reads each goal's Future You deposits from the month sheets.
func fillGoalPace(userID string, goals []SavingsGoal, now time.Time) error {
	if len(goals) == 0 {
		return nil
	}
	var months []struct {
		ID  string    `db:"id"`
		End time.Time `db:"end_date"`
	}
	if err := db.DB.Select(&months, `SELECT id, end_date FROM budget_months WHERE user_id = $1 AND start_date <= $2 ORDER BY start_date DESC LIMIT 6`, userID, now.Format(dateLayout)); err != nil {
		return err
	}
	today := now.Format(dateLayout)
	var finished, all []string
	for _, m := range months {
		all = append(all, m.ID)
		if m.End.Format(dateLayout) < today {
			finished = append(finished, m.ID)
		}
	}
	use := finished
	if len(use) == 0 {
		use = all
	}
	var rows []struct {
		MonthID  string  `db:"month_id"`
		Category string  `db:"category"`
		Amount   float64 `db:"amount"`
	}
	if err := db.DB.Select(&rows, `SELECT month_id, category, amount FROM month_expenses WHERE bucket = 'Future You' AND month_id = ANY($1)`, pq.Array(all)); err != nil {
		return err
	}
	for i := range goals {
		dep := map[string]float64{}
		for _, r := range rows {
			if strings.EqualFold(r.Category, goals[i].Name) {
				dep[r.MonthID] += r.Amount
			}
		}
		goals[i].MonthlyPace, goals[i].PaceMonths = goalPace(dep, use)
	}
	return nil
}
