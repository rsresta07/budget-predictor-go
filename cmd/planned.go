package cmd

import (
	"errors"
	"math"
	"net/http"
	"time"

	"masanta-api/bs"
	"masanta-api/db"
	"masanta-api/xlsx"

	"github.com/labstack/echo/v4"
)

// PlannedCost is a one-time cost expected in one month: a trip, tax, a wedding gift.
type PlannedCost struct {
	ID         string  `json:"id" db:"id"`
	Name       string  `json:"name" db:"name"`
	Category   string  `json:"category" db:"category"`
	Bucket     string  `json:"bucket" db:"bucket"`
	Amount     float64 `json:"amount" db:"amount"`
	Month      string  `json:"month"`
	MonthStart string  `json:"month_start" db:"month_start"`
	Overdue    bool    `json:"overdue"` // its month is over and it was not paid; no longer counted
}

const maxPlanned = 100

// unpaid: deleting the entry that paid a cost brings the plan back.
const unpaid = `NOT EXISTS (SELECT 1 FROM transactions t WHERE t.id = p.entry_id AND t.is_deleted = false)`

func loadPlanned(userID string, cal bs.Calendar, now time.Time) ([]PlannedCost, error) {
	out := []PlannedCost{}
	err := db.DB.Select(&out, `SELECT p.id, p.name, p.category, p.bucket, p.amount, TO_CHAR(p.month_start, 'YYYY-MM-DD') AS month_start
		FROM planned_costs p WHERE p.user_id = $1 AND `+unpaid+` ORDER BY p.month_start, p.created_at`, userID)
	if err != nil {
		return nil, err
	}
	current := bs.Containing(cal, now)
	for i := range out {
		d, err := time.Parse(dateLayout, out[i].MonthStart)
		if err != nil {
			return nil, err
		}
		m := bs.Containing(cal, d)
		out[i].Month, out[i].Overdue = m.Label(), m.Before(current)
	}
	return out, nil
}

func plannedFor(all []PlannedCost, m bs.Month) []xlsx.PlannedItem {
	var out []xlsx.PlannedItem
	for _, p := range all {
		if p.Month == m.Label() {
			out = append(out, xlsx.PlannedItem{Category: p.Category, Bucket: p.Bucket, Amount: p.Amount})
		}
	}
	return out
}

// loadOneOffs returns planned costs that were paid, by the month they were paid in. The entry decides:
// it may have been corrected since.
func loadOneOffs(userID string) (map[string][]xlsx.CategoryExpense, error) {
	var rows []struct {
		MonthID string `db:"month_id"`
		xlsx.CategoryExpense
	}
	err := db.DB.Select(&rows, `SELECT m.id AS month_id, c.name AS category, t.bucket, t.amount
		FROM planned_costs p JOIN transactions t ON t.id = p.entry_id AND t.user_id = p.user_id
		JOIN categories c ON c.id = t.category_id
		JOIN budget_months m ON m.user_id = p.user_id AND t.transaction_date::date BETWEEN m.start_date AND m.end_date
		WHERE p.user_id = $1 AND t.is_deleted = false AND t.linked AND t.kind = 'expense' AND t.amount > 0`, userID)
	out := map[string][]xlsx.CategoryExpense{}
	for _, r := range rows {
		out[r.MonthID] = append(out[r.MonthID], r.CategoryExpense)
	}
	return out, err
}

// CreatePlannedHandler plans a cost for this month or one of the next twelve.
func CreatePlannedHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req struct {
		Name     string  `json:"name"`
		Category string  `json:"category"`
		Bucket   string  `json:"bucket"`
		Amount   float64 `json:"amount"`
		BSYear   int     `json:"bs_year"`
		BSMonth  int     `json:"bs_month"`
		Calendar string  `json:"calendar"`
	}
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	req.Name, req.Category = trimLabel(req.Name), trimLabel(req.Category)
	if req.Category == "" {
		return bad(c, "Choose a category.")
	}
	if req.Name == "" {
		req.Name = req.Category
	}
	if !validBucket(req.Bucket) || req.Bucket == futureBucketName {
		return bad(c, "Choose needs or wants.")
	}
	req.Amount = math.Round(req.Amount*100) / 100
	if !(req.Amount > 0) || req.Amount > maxEntryAmount {
		return bad(c, "Enter an amount greater than 0.")
	}
	if req.BSMonth < 1 || req.BSMonth > 12 {
		return bad(c, "Pick a month.")
	}
	tx, cal, err := beginBudget(userID)
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	if !sameCalendar(req.Calendar, cal) {
		return otherCalendar(c, cal)
	}
	month, current := bs.Month{Year: req.BSYear, Index: req.BSMonth - 1, Cal: cal}, bs.Containing(cal, time.Now())
	if month.Before(current) || current.Add(12).Before(month) {
		return bad(c, "Pick this month or one of the next twelve.")
	}
	start, _ := month.Range()

	var id string
	err = tx.Get(&id, `INSERT INTO planned_costs (user_id, name, category, bucket, amount, month_start)
		SELECT $1::uuid, $2::text, $3::text, $4::text, $5::numeric, $6::date
		WHERE (SELECT COUNT(*) FROM planned_costs p WHERE p.user_id = $1::uuid AND `+unpaid+`) < $7 RETURNING id`,
		userID, req.Name, req.Category, req.Bucket, req.Amount, start.Format(dateLayout), maxPlanned)
	if errors.Is(err, errNoRows) {
		return bad(c, "That is a lot of plans. Remove some first.")
	}
	if err != nil {
		return fail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusCreated, map[string]string{"id": id})
}

func DeletePlannedHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	res, err := db.DB.Exec(`DELETE FROM planned_costs p WHERE p.id::text = $1 AND p.user_id = $2 AND `+unpaid, c.Param("id"), userID)
	if err != nil {
		return fail(c, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "That plan no longer exists."})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}

// PayPlannedHandler records the cost as an entry, which takes it off the plan.
func PayPlannedHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req struct {
		Amount  float64 `json:"amount"`
		Date    string  `json:"date"`
		Account string  `json:"account"`
	}
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	if _, err := EnsureCurrentMonths(userID, time.Now()); err != nil {
		return fail(c, err)
	}
	rates, err := entryRates()
	if err != nil {
		return fail(c, err)
	}
	tx, _, err := beginBudget(userID)
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	var p PlannedCost
	err = tx.Get(&p, `SELECT p.id, p.name, p.category, p.bucket, p.amount, TO_CHAR(p.month_start, 'YYYY-MM-DD') AS month_start
		FROM planned_costs p WHERE p.id::text = $1 AND p.user_id = $2 AND `+unpaid+` FOR UPDATE OF p`, c.Param("id"), userID)
	if errors.Is(err, errNoRows) {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "That plan no longer exists."})
	}
	if err != nil {
		return fail(c, err)
	}
	if req.Amount == 0 {
		req.Amount = p.Amount
	}
	e := Entry{Kind: "expense", Category: p.Category, Name: p.Name, Amount: req.Amount, Date: req.Date, Account: req.Account, Bucket: p.Bucket}
	if e.Amount < 0 {
		return bad(c, "Enter an amount greater than 0.")
	}
	if err := e.normalise(); err != nil {
		return entryFail(c, err)
	}
	id, err := saveEntry(tx, userID, actorOf(c, userID), e, rates)
	if err != nil {
		return entryFail(c, err)
	}
	if _, err := tx.Exec(`UPDATE planned_costs SET entry_id = $2 WHERE id = $1`, p.ID, id); err != nil {
		return fail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusCreated, map[string]string{"entry_id": id})
}
