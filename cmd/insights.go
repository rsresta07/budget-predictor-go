package cmd

import (
	"masanta-api/bs"
	"masanta-api/db"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

// ---- per-category allowances with optional rollover ----

type Allowance struct {
	Category  string    `json:"category" db:"category"`
	Amount    float64   `json:"amount" db:"amount"`
	Rollover  bool      `json:"rollover" db:"rollover"`
	CreatedAt time.Time `json:"-" db:"created_at"`
	// Derived for the current month.
	CarryIn   float64 `json:"carry_in" db:"-"`
	Spent     float64 `json:"spent" db:"-"`
	Available float64 `json:"available" db:"-"`
	Remaining float64 `json:"remaining" db:"-"`
}

// rollForward walks the monthly spend (oldest first, newest last) and returns the carry into the
// final month. With rollover, unspent money carries forward; overspending never carries as debt.
func rollForward(amount float64, rollover bool, spent []float64) (carryIn float64) {
	if !rollover || len(spent) == 0 {
		return 0
	}
	carry := 0.0
	for _, s := range spent[:len(spent)-1] {
		carry = math.Max(0, amount+carry-s)
	}
	return carry
}

// AllowanceSummary covers every limit, not just the page.
type AllowanceSummary struct {
	OverCount int `json:"over_count"`
	NearCount int `json:"near_count"` // at 80% or more but not over
}

// loadAllowances returns every limit with what is spent and left this month.
func loadAllowances(userID string, cal bs.Calendar, now time.Time) ([]Allowance, error) {
	list := []Allowance{}
	if err := db.DB.Select(&list, `SELECT category, amount, rollover, created_at FROM category_allowances WHERE user_id = $1 ORDER BY category`, userID); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return list, nil
	}

	var months []struct {
		ID    string    `db:"id"`
		Start time.Time `db:"start_date"`
	}
	if err := db.DB.Select(&months, `SELECT id, start_date FROM budget_months WHERE user_id = $1 AND start_date <= $2 ORDER BY start_date`, userID, now.Format(dateLayout)); err != nil {
		return nil, err
	}
	var spentRows []struct {
		MonthID  string  `db:"month_id"`
		Category string  `db:"cat"`
		Total    float64 `db:"total"`
	}
	if err := db.DB.Select(&spentRows, `
		SELECT e.month_id, LOWER(e.category) AS cat, SUM(e.amount) AS total
		FROM month_expenses e JOIN budget_months m ON m.id = e.month_id
		WHERE m.user_id = $1 GROUP BY e.month_id, LOWER(e.category)`, userID); err != nil {
		return nil, err
	}
	spent := map[string]map[string]float64{} // monthID -> category -> total
	for _, r := range spentRows {
		if spent[r.MonthID] == nil {
			spent[r.MonthID] = map[string]float64{}
		}
		spent[r.MonthID][r.Category] = r.Total
	}

	for i := range list {
		a := &list[i]
		key := strings.ToLower(a.Category)
		first := bs.Containing(cal, a.CreatedAt)
		var series []float64
		for _, m := range months {
			if bs.Containing(cal, m.Start).Before(first) {
				continue
			}
			series = append(series, spent[m.ID][key])
		}
		if len(series) == 0 {
			series = []float64{0}
		}
		a.Spent = series[len(series)-1]
		a.CarryIn = rollForward(a.Amount, a.Rollover, series)
		a.Available = a.Amount + a.CarryIn
		a.Remaining = a.Available - a.Spent
	}
	return list, nil
}

// GetAllowancesHandler lists category limits for the current month, one page at a time.
// Query: page, limit (max 20), search (category). Spend and carry are worked out for the whole
// list first (they chain across months), then the page is cut.
func GetAllowancesHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	now := time.Now()
	cal, err := EnsureCurrentMonths(userID, now)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	list, err := loadAllowances(userID, cal, now)
	if err != nil {
		return fail(c, err)
	}
	page, limit, _ := pageArgs(c, defaultPageSize)

	var summary AllowanceSummary
	for _, a := range list {
		switch {
		case a.Remaining < 0:
			summary.OverCount++
		case a.Available > 0 && a.Spent/a.Available >= 0.8:
			summary.NearCount++
		}
	}
	if term := strings.ToLower(searchTerm(c)); term != "" {
		filtered := list[:0:0]
		for _, a := range list {
			if strings.Contains(strings.ToLower(a.Category), term) {
				filtered = append(filtered, a)
			}
		}
		list = filtered
	}
	return c.JSON(http.StatusOK, makePage(slicePage(list, page, limit), len(list), page, limit, summary))
}

func SetAllowanceHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	var req Allowance
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	req.Category = trimLabel(req.Category)
	if req.Category == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "category is required"})
	}
	if req.Amount < 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "amount cannot be negative"})
	}
	// Match case-insensitively so "Food" and "food" are one allowance.
	res, err := db.DB.Exec(`UPDATE category_allowances SET amount = $3, rollover = $4 WHERE user_id = $1 AND LOWER(category) = LOWER($2)`,
		userID, req.Category, req.Amount, req.Rollover)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := db.DB.Exec(`INSERT INTO category_allowances (user_id, category, amount, rollover) VALUES ($1, $2, $3, $4)`,
			userID, req.Category, req.Amount, req.Rollover); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "saved"})
}

func DeleteAllowanceHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	res, err := db.DB.Exec(`DELETE FROM category_allowances WHERE user_id = $1 AND LOWER(category) = LOWER($2)`, userID, c.QueryParam("category"))
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "allowance not found"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}

// ---- anomaly detection ----

type Anomaly struct {
	Category string  `json:"category"`
	Bucket   string  `json:"bucket"`
	Current  float64 `json:"current"`
	Average  float64 `json:"average"`
	PctOver  float64 `json:"pct_over"`
}

type Pace struct {
	Projected float64 `json:"projected"`
	Average   float64 `json:"average"`
	PctOver   float64 `json:"pct_over"`
}

type InsightsResponse struct {
	Month     string    `json:"month"`
	Anomalies []Anomaly `json:"anomalies"`
	Pace      *Pace     `json:"pace"`
	History   int       `json:"history_months"`
}

const (
	anomalyRatio      = 1.3  // 30% above the usual
	anomalyMinExtra   = 500  // ignore small absolute differences (NPR)
	anomalyMinHistory = 2    // months of history needed
	paceRatio         = 1.15 // projected total 15% above usual
	paceMinDays       = 5
)

type catSpend struct {
	Name   string
	Bucket string
	Amount float64
}

// detectAnomalies compares this month's spend per category with its average over earlier months.
// A category needs to appear in at least two earlier months to have a meaningful "usual".
func detectAnomalies(current map[string]catSpend, history []map[string]catSpend) []Anomaly {
	out := []Anomaly{}
	if len(history) < anomalyMinHistory {
		return out
	}
	for cat, cur := range current {
		sum, seen := 0.0, 0
		for _, h := range history {
			if v, ok := h[cat]; ok && v.Amount > 0 {
				sum += v.Amount
				seen++
			}
		}
		if seen < 2 {
			continue
		}
		avg := sum / float64(seen)
		if cur.Amount >= avg*anomalyRatio && cur.Amount-avg >= anomalyMinExtra {
			out = append(out, Anomaly{Category: cur.Name, Bucket: cur.Bucket, Current: cur.Amount, Average: avg, PctOver: (cur.Amount/avg - 1) * 100})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Current-out[i].Average > out[j].Current-out[j].Average })
	return out
}

// projectPace extrapolates spending so far to the whole month and compares it with the usual total.
func projectPace(spent float64, daysElapsed, daysTotal int, historyTotals []float64) *Pace {
	if daysElapsed < paceMinDays || len(historyTotals) < anomalyMinHistory || daysTotal <= 0 {
		return nil
	}
	avg := 0.0
	for _, t := range historyTotals {
		avg += t
	}
	avg /= float64(len(historyTotals))
	if avg <= 0 {
		return nil
	}
	projected := spent / float64(daysElapsed) * float64(daysTotal)
	if projected < avg*paceRatio {
		return nil
	}
	return &Pace{Projected: projected, Average: avg, PctOver: (projected/avg - 1) * 100}
}

func GetInsightsHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	now := time.Now()
	cal, err := EnsureCurrentMonths(userID, now)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	resp, err := loadInsights(userID, cal, now)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

// loadInsights compares the current month with the finished ones before it.
func loadInsights(userID string, cal bs.Calendar, now time.Time) (InsightsResponse, error) {
	label := bs.Containing(cal, now).Label()
	resp := InsightsResponse{Month: label, Anomalies: []Anomaly{}}

	var months []struct {
		ID    string    `db:"id"`
		Name  string    `db:"name"`
		Start time.Time `db:"start_date"`
		End   time.Time `db:"end_date"`
	}
	if err := db.DB.Select(&months, `SELECT id, name, start_date, end_date FROM budget_months WHERE user_id = $1 AND start_date <= $2 ORDER BY start_date DESC LIMIT 5`, userID, now.Format(dateLayout)); err != nil {
		return resp, err
	}
	if len(months) == 0 || months[0].Name != label {
		return resp, nil
	}

	load := func(id string) (map[string]catSpend, float64, error) {
		var rows []struct {
			Category string  `db:"category"`
			Bucket   string  `db:"bucket"`
			Amount   float64 `db:"amount"`
		}
		if err := db.DB.Select(&rows, `SELECT category, bucket, amount FROM month_expenses WHERE month_id = $1 AND bucket <> 'Future You'`, id); err != nil {
			return nil, 0, err
		}
		m := map[string]catSpend{}
		total := 0.0
		for _, r := range rows {
			k := strings.ToLower(r.Category)
			cur := m[k]
			m[k] = catSpend{Name: r.Category, Bucket: r.Bucket, Amount: cur.Amount + r.Amount}
			total += r.Amount
		}
		return m, total, nil
	}

	current, curTotal, err := load(months[0].ID)
	if err != nil {
		return resp, err
	}
	var history []map[string]catSpend
	var totals []float64
	for _, m := range months[1:] {
		cs, total, err := load(m.ID)
		if err != nil {
			return resp, err
		}
		if total > 0 && len(history) < 3 {
			history = append(history, cs)
			totals = append(totals, total)
		}
	}
	resp.History = len(history)
	resp.Anomalies = detectAnomalies(current, history)
	total, left := periodInfo(months[0].Start, months[0].End, now)
	resp.Pace = projectPace(curTotal, total-left+1, total, totals)
	return resp, nil
}
