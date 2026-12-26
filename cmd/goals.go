package cmd

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/lib/pq"
	"masanta-api/db"
	"masanta-api/xlsx"
	"math"
	"strings"
	"time"

	"masanta-api/bs"

	"github.com/jmoiron/sqlx"
)

// futureBucketName is the savings bucket.
const futureBucketName = "Future You"

// moveGoal changes a savings goal's collected amount by delta (never below zero) and records
// the movement in the ledger against a month, so the goal has a history. A name with no
// goal is not an error: only goals named like the expense are touched. account is where the money came from
// or went to, if known: it is where the goal's money is kept.
func moveGoal(tx *sqlx.Tx, userID, name string, monthStart time.Time, delta float64, kind, account string) error {
	if err := shiftGoal(tx, userID, name, monthStart, delta, kind, account, 0); err != nil {
		return err
	}
	return settleGoal(tx, userID, name, account)
}

// shiftGoal is moveGoal for entries: the goal may pass below zero on the way, down to lowest, because changing
// an entry takes the old version out before the new one goes in. Stopping at zero there would lose what the goal
// already paid for. Always call settleGoal afterwards, in the same transaction.
func shiftGoal(tx *sqlx.Tx, userID, name string, monthStart time.Time, delta float64, kind, account string, lowest float64) error {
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
	applied := math.Max(lowest, cur.Collected+delta) - cur.Collected
	if math.Abs(applied) < 0.005 {
		return nil
	}
	if _, err := tx.Exec(`UPDATE savings_plans SET collected_total = collected_total + $3 WHERE user_id = $1 AND name = $2`, userID, cur.Name, applied); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO savings_ledger (user_id, name, month_start, delta, kind) VALUES ($1, $2, $3, $4, $5)`,
		userID, cur.Name, monthStart.Format(dateLayout), applied, kind)
	if err != nil {
		return err
	}
	account = trimLabel(account)
	if account == "" {
		return nil
	}
	if applied > 0 {
		return addPlace(tx, userID, cur.Name, account, applied)
	}
	_, err = tx.Exec(`UPDATE goal_places SET amount = GREATEST(0, amount + $4::numeric) WHERE user_id = $1 AND LOWER(goal) = LOWER($2) AND LOWER(account) = LOWER($3)`,
		userID, cur.Name, account, applied)
	return err
}

// settleGoal finishes one or more shiftGoal calls: it refuses a goal that ends below zero, and keeps goal_places
// from adding up to more than the goal holds. What has to go leaves the named account first, then the fullest.
func settleGoal(tx *sqlx.Tx, userID, name, account string) error {
	name = strings.TrimSpace(name)
	var collected float64
	err := tx.Get(&collected, `SELECT collected_total FROM savings_plans WHERE user_id = $1 AND LOWER(name) = LOWER($2)`, userID, name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if collected < -0.004 {
		return entryError(fmt.Sprintf("There is not enough money in %s: NPR %.2f is missing. Some of it may already be used.", name, -collected))
	}
	var places []GoalMoney
	if err := tx.Select(&places, `SELECT account, amount FROM goal_places WHERE user_id = $1 AND LOWER(goal) = LOWER($2)
		ORDER BY LOWER(account) = LOWER($3) DESC, amount DESC`, userID, name, trimLabel(account)); err != nil {
		return err
	}
	need := -collected
	for _, p := range places {
		need += p.Amount
	}
	for _, p := range places {
		take := math.Min(need, p.Amount)
		if take < 0.005 {
			continue // an account that was just emptied; the next one may still hold too much
		}
		need -= take
		if _, err := tx.Exec(`UPDATE goal_places SET amount = amount - $4 WHERE user_id = $1 AND LOWER(goal) = LOWER($2) AND account = $3`, userID, name, p.Account, take); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`DELETE FROM goal_places WHERE user_id = $1 AND LOWER(goal) = LOWER($2) AND amount < 0.005`, userID, name)
	return err
}

// GoalMoney is NPR of a goal by account.
type GoalMoney struct {
	Account string  `json:"account" db:"account"`
	Amount  float64 `json:"amount" db:"amount"`
}

func addPlace(q sqlx.Execer, userID, goal, account string, amount float64) error {
	_, err := q.Exec(`INSERT INTO goal_places (user_id, goal, account, amount) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, LOWER(goal), LOWER(account)) DO UPDATE SET amount = goal_places.amount + EXCLUDED.amount`, userID, goal, account, amount)
	return err
}

// fillGoalMoney says where each goal's money is kept and where it came from.
func fillGoalMoney(userID string, goals []SavingsGoal) error {
	at := map[string]*SavingsGoal{}
	names := make([]string, len(goals))
	for i := range goals {
		names[i] = strings.ToLower(goals[i].Name)
		at[names[i]] = &goals[i]
		goals[i].Places, goals[i].Sources = []GoalMoney{}, []GoalMoney{}
	}
	var rows []struct {
		Goal string `db:"goal"`
		In   bool   `db:"came_in"`
		GoalMoney
	}
	if err := db.DB.Select(&rows, `
		SELECT LOWER(goal) AS goal, false AS came_in, account, amount FROM goal_places WHERE user_id = $1 AND LOWER(goal) = ANY($2)
		UNION ALL
		SELECT goal, true, account, SUM(amount) FROM (
			SELECT CASE WHEN t.kind = 'income' THEN LOWER(t.goal) ELSE LOWER(c.name) END AS goal,
			       CASE WHEN t.kind = 'income' THEN COALESCE(c.name, '') ELSE t.account END AS account, t.amount
			FROM transactions t LEFT JOIN categories c ON c.id = t.category_id
			WHERE t.user_id = $1 AND t.is_deleted = false AND t.linked AND t.amount > 0
			  AND (`+entryKind+` = 'saving' OR (t.kind = 'income' AND t.goal <> ''))) moves
		WHERE goal = ANY($2) GROUP BY goal, account
		ORDER BY amount DESC`, userID, pq.Array(names)); err != nil {
		return err
	}
	for _, r := range rows {
		if g := at[r.Goal]; r.In {
			g.Sources = append(g.Sources, r.GoalMoney)
		} else {
			g.Places = append(g.Places, r.GoalMoney)
		}
	}
	return nil
}

// monthStartOf returns the first day of a stored month.
func monthStartOf(q sqlx.Queryer, monthID string) (time.Time, error) {
	var start time.Time
	err := sqlx.Get(q, &start, `SELECT start_date FROM budget_months WHERE id = $1`, monthID)
	return start, err
}

// monthStartFor is the first day of the month containing now.
func monthStartFor(cal bs.Calendar, now time.Time) time.Time {
	start, _ := bs.Containing(cal, now).Range()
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
	// Places: the accounts that hold the money now. Sources: the accounts it was put in from, or the income
	// that went straight in; an empty account means it was not written down.
	Places  []GoalMoney `json:"places" db:"-"`
	Sources []GoalMoney `json:"sources" db:"-"`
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
