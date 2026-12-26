package cmd

import (
	"database/sql"
	"errors"
	"masanta-api/bs"
	"masanta-api/db"
	"masanta-api/xlsx"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	"github.com/lib/pq"
)

type IncomeItem struct {
	Source string  `json:"source" db:"source"`
	Amount float64 `json:"amount" db:"amount"`
}

type BudgetMonthDTO struct {
	ID                  string                 `json:"id" db:"id"`
	Name                string                 `json:"name" db:"name"`
	StartDate           string                 `json:"start_date" db:"start_date"`
	EndDate             string                 `json:"end_date" db:"end_date"`
	StartingBalance     float64                `json:"starting_balance" db:"starting_balance"`
	TotalNetIncome      float64                `json:"total_net_income" db:"total_net_income"`
	Budget              float64                `json:"budget" db:"budget"`
	GoalFundamentalsPct float64                `json:"goal_fundamentals_pct" db:"goal_fundamentals_pct"`
	GoalFunPct          float64                `json:"goal_fun_pct" db:"goal_fun_pct"`
	GoalFuturePct       float64                `json:"goal_future_pct" db:"goal_future_pct"`
	Incomes             []IncomeItem           `json:"incomes"`
	Expenses            []xlsx.CategoryExpense `json:"expenses"`
	Accounts            []xlsx.AccountBalance  `json:"accounts"`
	Days                int                    `json:"days"`            // length of this month
	DaysLeft            int                    `json:"days_left"`       // days remaining incl. today; 0 once the month is over
	IsCurrent           bool                   `json:"is_current"`      // today falls inside this month
	ClosingBalance      float64                `json:"closing_balance"` // starting balance + income - expenses - lent
	// NPR in the savings accounts when the month began and now. Both are part of the balances above, so
	// money to spend = starting_balance - set_aside_start, and money left = closing_balance - set_aside.
	SetAsideStart float64 `json:"set_aside_start"`
	SetAside      float64 `json:"set_aside"`
	// Lent is what left the cash as loans; below 0 more came in. Neither spending nor income.
	Lent float64 `json:"lent" db:"lent"`
}

// CreateMonthRequest adds a specific month. Both fields are optional:
// with neither, the month after the latest existing one is created.
type CreateMonthRequest struct {
	BSYear          int      `json:"bs_year"`
	BSMonth         int      `json:"bs_month"` // 1 = Baisakh or January
	StartingBalance *float64 `json:"starting_balance"`
	Budget          *float64 `json:"budget"`
	Calendar        string   `json:"calendar"` // the one BSYear and BSMonth are in; empty is Nepali
}

type UpdateMonthRequest struct {
	StartingBalance     float64                `json:"starting_balance"`
	TotalNetIncome      float64                `json:"total_net_income"`
	Budget              float64                `json:"budget"`
	GoalFundamentalsPct float64                `json:"goal_fundamentals_pct"`
	GoalFunPct          float64                `json:"goal_fun_pct"`
	GoalFuturePct       float64                `json:"goal_future_pct"`
	Incomes             []IncomeItem           `json:"incomes"`
	Expenses            []xlsx.CategoryExpense `json:"expenses"`
	Accounts            []xlsx.AccountBalance  `json:"accounts"`
}

// GetBudgetWorkspaceHandler returns all budget months, expenses, accounts, savings plans, and next-month prediction.
func GetBudgetWorkspaceHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	now := time.Now()
	cal, err := EnsureCurrentMonths(userID, now)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "could not prepare current month: " + err.Error()})
	}

	var months []BudgetMonthDTO
	err = db.DB.Select(&months, `
		SELECT id, name, to_char(start_date, 'YYYY-MM-DD') as start_date, to_char(end_date, 'YYYY-MM-DD') as end_date,
		       starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct, lent
		FROM budget_months
		WHERE user_id = $1
		ORDER BY start_date DESC, created_at DESC`, userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	planned, err := loadPlanned(userID, cal, now)
	if err != nil {
		return fail(c, err)
	}
	oneOffs, err := loadOneOffs(userID)
	if err != nil {
		return fail(c, err)
	}
	var wbMonths []xlsx.MonthlySheet
	if err := populateMonths(months, now); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	for i := range months {
		var totalExp float64
		for _, e := range months[i].Expenses {
			totalExp += e.Amount
		}
		// What came out of savings matters while the month runs; it says nothing about later months.
		expenses := months[i].Expenses
		if !months[i].IsCurrent {
			expenses = nil
			for _, e := range months[i].Expenses {
				if e.Amount > 0 {
					expenses = append(expenses, e)
				}
			}
		}
		bySource := make(map[string]float64, len(months[i].Incomes))
		for _, in := range months[i].Incomes {
			bySource[strings.ToLower(in.Source)] += in.Amount
		}
		var festive float64
		if start, err := time.Parse(dateLayout, months[i].StartDate); err == nil {
			festive, _ = bs.Containing(cal, start).Festival()
		}
		wbMonths = append(wbMonths, xlsx.MonthlySheet{
			Festive:         festive,
			OneOffs:         oneOffs[months[i].ID],
			Month:           months[i].Name,
			StartingBalance: months[i].StartingBalance - months[i].SetAsideStart - months[i].Lent,
			SetAside:        months[i].SetAside - months[i].SetAsideStart,
			TotalNetIncome:  months[i].TotalNetIncome,
			Budget:          months[i].Budget,
			TotalExpense:    totalExp,
			Remaining:       months[i].TotalNetIncome - totalExp,
			Expenses:        expenses,
			Accounts:        months[i].Accounts,
			Incomes:         bySource,
		})
	}

	var plans []xlsx.SavingsPlanItem
	_ = db.DB.Select(&plans, `SELECT name, target_amount, collected_total, type, remarks FROM savings_plans WHERE user_id = $1 ORDER BY name`, userID)
	if plans == nil {
		plans = []xlsx.SavingsPlanItem{}
	}

	fundPct, funPct, futurePct := 40.0, 40.0, 20.0
	if len(months) > 0 {
		fundPct = months[0].GoalFundamentalsPct
		funPct = months[0].GoalFunPct
		futurePct = months[0].GoalFuturePct
	}

	// A month still in progress holds only part of its spending and would drag the forecast down,
	// so it is left out once at least two finished months have data.
	var started, finished []xlsx.MonthlySheet
	for i := range months {
		isFuture := !months[i].IsCurrent && months[i].DaysLeft > 0
		if isFuture {
			continue // prepared in advance (e.g. recurring items only); not real spending yet
		}
		w := wbMonths[i]
		started = append(started, w)
		if !months[i].IsCurrent && (len(w.Expenses) > 0 || w.TotalNetIncome > 0) {
			finished = append(finished, w)
		}
	}
	forecastMonths := started
	if len(finished) >= 2 {
		forecastMonths = finished
	}
	var rules []RecurringItem
	if err := db.DB.Select(&rules, `SELECT `+recurringColumns+` FROM recurring_items WHERE user_id = $1`, userID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	current := bs.Containing(cal, now)
	var running *xlsx.MonthlySheet
	for i := range months {
		if months[i].IsCurrent {
			running = &wbMonths[i]
		}
	}
	forecast := func(target bs.Month) xlsx.BudgetPrediction {
		known := make([]xlsx.KnownItem, 0, len(rules))
		for _, r := range rules {
			known = append(known, xlsx.KnownItem{Name: r.Name, Bucket: r.Bucket, Income: r.Kind == "income", Amount: r.postingAmount(target)})
		}
		share, festival := target.Festival()
		return xlsx.Predict(&xlsx.WorkbookData{Months: forecastMonths, Plan: plans}, xlsx.Options{
			Target: target.Label(), FundPct: fundPct, FunPct: funPct, FuturePct: futurePct, Known: known, Current: running,
			Planned: plannedFor(planned, target), Festive: share, Festival: festival,
		})
	}
	prediction := forecast(current.Next())

	// How this month is likely to end: spent so far plus the usual rest.
	var outlook *xlsx.Outlook
	for i := range months {
		if !months[i].IsCurrent {
			continue
		}
		forecastMonths = finished // this month must not predict itself
		usual := forecast(current)
		o := xlsx.ProjectMonth(wbMonths[i], usual, months[i].Days, months[i].DaysLeft, months[i].GoalFuturePct)
		outlook = &o
	}

	looks, err := categoryLooks(userID)
	if err != nil {
		return fail(c, err)
	}

	// Rates are advisory here: if they cannot be loaded the page still works in NPR.
	rates := map[string]float64{baseCurrency: 1}
	if t, err := ensureRates(false); err == nil {
		rates = t.Rates
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"calendar":   cal.String(),
		"months":     months,
		"plan":       plans,
		"prediction": prediction,
		"outlook":    outlook,
		"rates":      rates,
		"looks":      looks,
		"planned":    planned,
	})
}

func parsePageLimit(c echo.Context, defaultLimit int) (int, int, int) {
	return pageArgs(c, defaultLimit)
}

// populateMonths loads incomes, expenses and accounts for all months in four queries, however many
// months there are: with a hosted database every query is a network round trip.
func populateMonths(months []BudgetMonthDTO, now time.Time) error {
	ids := make([]string, len(months))
	at := make(map[string]*BudgetMonthDTO, len(months))
	for i := range months {
		m := &months[i]
		ids[i], at[m.ID] = m.ID, m
		m.Incomes, m.Expenses, m.Accounts = []IncomeItem{}, []xlsx.CategoryExpense{}, []xlsx.AccountBalance{}
	}
	var incs []struct {
		MonthID string `db:"month_id"`
		IncomeItem
	}
	if err := db.DB.Select(&incs, `SELECT month_id, source, amount FROM month_incomes WHERE month_id = ANY($1) ORDER BY source`, pq.Array(ids)); err != nil {
		return err
	}
	for _, r := range incs {
		at[r.MonthID].Incomes = append(at[r.MonthID].Incomes, r.IncomeItem)
	}
	var exps []struct {
		MonthID string `db:"month_id"`
		xlsx.CategoryExpense
	}
	if err := db.DB.Select(&exps, `SELECT month_id, category, bucket, amount FROM month_expenses WHERE month_id = ANY($1) ORDER BY bucket, category`, pq.Array(ids)); err != nil {
		return err
	}
	for _, r := range exps {
		at[r.MonthID].Expenses = append(at[r.MonthID].Expenses, r.CategoryExpense)
	}
	var accs []struct {
		MonthID string `db:"month_id"`
		xlsx.AccountBalance
	}
	if err := db.DB.Select(&accs, `SELECT a.month_id, a.account, a.amount, a.currency,
		EXISTS (SELECT 1 FROM account_prefs p WHERE p.user_id = m.user_id AND p.savings AND LOWER(p.account) = LOWER(a.account)) AS savings,
		CASE WHEN $2::date BETWEEN m.start_date AND m.end_date THEN ROUND(COALESCE((SELECT SUM(g.amount) FROM goal_places g
			WHERE g.user_id = m.user_id AND LOWER(g.account) = LOWER(a.account)), 0) / COALESCE(r.npr_per_unit, 1), 2) ELSE 0 END AS in_goals
		FROM month_accounts a JOIN budget_months m ON m.id = a.month_id LEFT JOIN exchange_rates r ON r.currency = a.currency
		WHERE a.month_id = ANY($1) ORDER BY a.account`, pq.Array(ids), now.Format(dateLayout)); err != nil {
		return err
	}
	for _, r := range accs {
		at[r.MonthID].Accounts = append(at[r.MonthID].Accounts, r.AccountBalance)
	}
	aside, err := setAside(db.DB, ids)
	if err != nil {
		return err
	}
	for _, r := range aside {
		at[r.MonthID].SetAsideStart, at[r.MonthID].SetAside = r.Start, r.Now
	}
	for i := range months {
		finishMonth(&months[i], now)
	}
	return nil
}

// finishMonth fills the derived fields.
func finishMonth(m *BudgetMonthDTO, now time.Time) {
	var spent float64
	for _, e := range m.Expenses {
		spent += e.Amount
	}
	m.ClosingBalance = m.StartingBalance + m.TotalNetIncome - spent - m.Lent

	start, errS := time.Parse(dateLayout, m.StartDate)
	end, errE := time.Parse(dateLayout, m.EndDate)
	if errS == nil && errE == nil {
		m.Days, m.DaysLeft = periodInfo(start, end, now)
		today := dateOnly(now)
		m.IsCurrent = !today.Before(start) && !today.After(end)
	}
}

// GetBudgetHistoryHandler returns paginated budget months for /history (default limit 10).
func GetBudgetHistoryHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	page, limit, offset := parsePageLimit(c, 10)
	search := strings.TrimSpace(c.QueryParam("search"))
	bucket := strings.TrimSpace(c.QueryParam("bucket"))
	if bucket == "ALL" {
		bucket = ""
	}
	like := "%" + search + "%"

	where := `WHERE bm.user_id = $1`
	args := []interface{}{userID}
	argIdx := 2

	if search != "" && bucket != "" {
		where += ` AND (bm.name ILIKE $` + strconv.Itoa(argIdx) + ` OR EXISTS (SELECT 1 FROM month_expenses me WHERE me.month_id = bm.id AND me.bucket = $` + strconv.Itoa(argIdx+1) + ` AND (me.category ILIKE $` + strconv.Itoa(argIdx) + ` OR me.bucket ILIKE $` + strconv.Itoa(argIdx) + `)))`
		args = append(args, like, bucket)
		argIdx += 2
	} else if search != "" {
		where += ` AND (bm.name ILIKE $` + strconv.Itoa(argIdx) + ` OR EXISTS (SELECT 1 FROM month_expenses me WHERE me.month_id = bm.id AND (me.category ILIKE $` + strconv.Itoa(argIdx) + ` OR me.bucket ILIKE $` + strconv.Itoa(argIdx) + `)))`
		args = append(args, like)
		argIdx++
	} else if bucket != "" {
		where += ` AND EXISTS (SELECT 1 FROM month_expenses me WHERE me.month_id = bm.id AND me.bucket = $` + strconv.Itoa(argIdx) + `)`
		args = append(args, bucket)
		argIdx++
	}

	var total int
	if err := db.DB.Get(&total, `SELECT COUNT(*) FROM budget_months bm `+where, args...); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	query := `
		SELECT bm.id, bm.name, to_char(bm.start_date, 'YYYY-MM-DD') as start_date, to_char(bm.end_date, 'YYYY-MM-DD') as end_date,
		       bm.starting_balance, bm.total_net_income, bm.budget, bm.goal_fundamentals_pct, bm.goal_fun_pct, bm.goal_future_pct, bm.lent
		FROM budget_months bm
		` + where + `
		ORDER BY bm.start_date DESC, bm.created_at DESC
		LIMIT $` + strconv.Itoa(argIdx) + ` OFFSET $` + strconv.Itoa(argIdx+1)
	queryArgs := append(args, limit, offset)

	var months []BudgetMonthDTO
	if err := db.DB.Select(&months, query, queryArgs...); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if months == nil {
		months = []BudgetMonthDTO{}
	}
	if err := populateMonths(months, time.Now()); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"items":    months,
		"total":    total,
		"page":     page,
		"limit":    limit,
		"has_more": offset+len(months) < total,
	})
}

type WorkbookBucketCategory struct {
	Category string  `json:"category" db:"category"`
	Bucket   string  `json:"bucket" db:"bucket"`
	Total    float64 `json:"total" db:"total"`
}

// GetWorkbookBucketCategoriesHandler returns paginated, searchable aggregated workbook bucket categories.
func GetWorkbookBucketCategoriesHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	page, limit, offset := parsePageLimit(c, 10)
	search := strings.TrimSpace(c.QueryParam("search"))

	where := `WHERE bm.user_id = $1`
	args := []interface{}{userID}
	argIdx := 2
	if search != "" {
		where += ` AND (me.category ILIKE $2 OR me.bucket ILIKE $2)`
		args = append(args, "%"+search+"%")
		argIdx++
	}

	var total int
	countQuery := `
		SELECT COUNT(*) FROM (
			SELECT 1
			FROM month_expenses me
			JOIN budget_months bm ON bm.id = me.month_id
			` + where + `
			GROUP BY me.category, me.bucket
		) sub`
	if err := db.DB.Get(&total, countQuery, args...); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	query := `
		SELECT me.category, me.bucket, COALESCE(SUM(me.amount), 0) AS total
		FROM month_expenses me
		JOIN budget_months bm ON bm.id = me.month_id
		` + where + `
		GROUP BY me.category, me.bucket
		ORDER BY me.bucket, me.category
		LIMIT $` + strconv.Itoa(argIdx) + ` OFFSET $` + strconv.Itoa(argIdx+1)
	queryArgs := append(args, limit, offset)

	var items []WorkbookBucketCategory
	if err := db.DB.Select(&items, query, queryArgs...); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if items == nil {
		items = []WorkbookBucketCategory{}
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"items":    items,
		"total":    total,
		"page":     page,
		"limit":    limit,
		"has_more": offset+len(items) < total,
	})
}

// GetMonthExpensesHandler returns paginated and searchable expenses for a single budget month.
func GetMonthExpensesHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	monthID := c.Param("id")
	if userID == "" || monthID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	var owns bool
	if err := db.DB.Get(&owns, `SELECT EXISTS(SELECT 1 FROM budget_months WHERE id = $1 AND user_id = $2)`, monthID, userID); err != nil || !owns {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "budget month not found"})
	}

	page, limit, offset := parsePageLimit(c, 10)
	search := strings.TrimSpace(c.QueryParam("search"))

	where := `WHERE month_id = $1`
	args := []interface{}{monthID}
	argIdx := 2
	if search != "" {
		where += ` AND (category ILIKE $2 OR bucket ILIKE $2)`
		args = append(args, "%"+search+"%")
		argIdx++
	}

	var total int
	if err := db.DB.Get(&total, `SELECT COUNT(*) FROM month_expenses `+where, args...); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	query := `SELECT category, bucket, amount FROM month_expenses ` + where + ` ORDER BY bucket, category LIMIT $` + strconv.Itoa(argIdx) + ` OFFSET $` + strconv.Itoa(argIdx+1)
	queryArgs := append(args, limit, offset)

	var items []xlsx.CategoryExpense
	if err := db.DB.Select(&items, query, queryArgs...); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if items == nil {
		items = []xlsx.CategoryExpense{}
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"items":    items,
		"total":    total,
		"page":     page,
		"limit":    limit,
		"has_more": offset+len(items) < total,
	})
}

// CalendarMonth is one selectable month in the calendar listing.
type CalendarMonth struct {
	BSYear    int    `json:"bs_year"`
	BSMonth   int    `json:"bs_month"` // 1 = Baisakh or January
	Name      string `json:"name"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Days      int    `json:"days"`
	Exists    bool   `json:"exists"`
	IsCurrent bool   `json:"is_current"`
}

// GetBudgetCalendarHandler lists months from 18 months back through next month,
// flagging which ones the user already has, so the UI can offer a pick-list instead of free text.
func GetBudgetCalendarHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	var names []string
	if err := db.DB.Select(&names, `SELECT name FROM budget_months WHERE user_id = $1`, userID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	have := make(map[string]bool, len(names))
	for _, n := range names {
		have[n] = true
	}

	cal, err := budgetCalendar(db.DB, userID)
	if err != nil {
		return fail(c, err)
	}
	current := bs.Containing(cal, time.Now())
	first := current.Add(-18)
	out := []CalendarMonth{}
	for m := current.Next(); !m.Before(first); m = m.Prev() {
		s, e := m.Range()
		out = append(out, CalendarMonth{
			BSYear: m.Year, BSMonth: m.Index + 1, Name: m.Label(),
			StartDate: s.Format(dateLayout), EndDate: e.Format(dateLayout),
			Days: m.Days(), Exists: have[m.Label()], IsCurrent: m == current,
		})
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"months": out})
}

// CreateBudgetMonthHandler adds a month. The name and dates come from the
// budget's calendar; balances carry over from the closest earlier month.
func CreateBudgetMonthHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	var req CreateMonthRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	cal, err := EnsureCurrentMonths(userID, time.Now())
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if !sameCalendar(req.Calendar, cal) {
		return otherCalendar(c, cal)
	}

	var target bs.Month
	switch {
	case req.BSYear != 0 || req.BSMonth != 0:
		if req.BSYear < 2000 || req.BSYear > 2200 || req.BSMonth < 1 || req.BSMonth > 12 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "bs_year and bs_month (1-12) are required together"})
		}
		target = bs.Month{Year: req.BSYear, Index: req.BSMonth - 1, Cal: cal}
	default:
		var latest monthRow
		if err := db.DB.Get(&latest, `SELECT id, name, start_date, end_date FROM budget_months WHERE user_id = $1 ORDER BY start_date DESC LIMIT 1`, userID); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		target = monthForRow(cal, latest).Next()
	}

	if bs.Containing(cal, time.Now()).Next().Before(target) {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "months more than one month ahead cannot be created yet"})
	}

	seed, err := seedFromPrevious(userID, target)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if req.StartingBalance != nil {
		seed.StartingBalance = *req.StartingBalance
	}
	if req.Budget != nil {
		if *req.Budget < 0 {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "budget must be non-negative"})
		}
		seed.Budget = *req.Budget
	}

	id, err := insertMonth(userID, seed)
	if errors.Is(err, errOtherCalendar) {
		return c.JSON(http.StatusConflict, map[string]string{"error": err.Error()})
	}
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if id == "" {
		return c.JSON(http.StatusConflict, map[string]string{"error": target.Label() + " already exists"})
	}
	s, e := target.Range()
	return c.JSON(http.StatusCreated, map[string]interface{}{
		"id": id, "name": target.Label(),
		"start_date": s.Format(dateLayout), "end_date": e.Format(dateLayout),
	})
}

// SyncCarryOverHandler resets a month's starting balance to the previous month's closing balance.
// Use it after correcting an earlier month; manual edits of the starting balance are never overwritten automatically.
func SyncCarryOverHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	monthID := c.Param("id")
	if userID == "" || monthID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	tx, _, err := beginBudget(userID)
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	var cur struct {
		StartDate time.Time `db:"start_date"`
	}
	if err := tx.Get(&cur, `SELECT start_date FROM budget_months WHERE id = $1 AND user_id = $2`, monthID, userID); err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "budget month not found"})
	}
	var prevID string
	err = tx.Get(&prevID, `SELECT id FROM budget_months WHERE user_id = $1 AND start_date < $2 ORDER BY start_date DESC LIMIT 1`,
		userID, cur.StartDate.Format(dateLayout))
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "there is no earlier month to carry over from"})
	}
	closing, err := closingBalance(tx, prevID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if _, err := tx.Exec(`UPDATE budget_months SET starting_balance = $1 WHERE id = $2 AND user_id = $3`, closing, monthID, userID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"starting_balance": closing})
}

func validateMonthUpdate(req *UpdateMonthRequest) string {
	if req.Budget < 0 {
		return "budget must be non-negative"
	}
	for _, p := range []float64{req.GoalFundamentalsPct, req.GoalFunPct, req.GoalFuturePct} {
		if p < 0 || p > 100 {
			return "bucket percentages must be between 0 and 100"
		}
	}
	if sum := req.GoalFundamentalsPct + req.GoalFunPct + req.GoalFuturePct; sum < 99.99 || sum > 100.01 {
		return "bucket percentages must add up to 100"
	}
	return ""
}

// UpdateBudgetMonthHandler updates income, budget, target %, expenses, and bank balances for a month.
func UpdateBudgetMonthHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	monthID := c.Param("id")
	if userID == "" || monthID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	var req UpdateMonthRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid body"})
	}
	if msg := validateMonthUpdate(&req); msg != "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": msg})
	}

	// Merge duplicate rows and drop blanks so the unique constraints can never silently drop money.
	incomes := map[string]*IncomeItem{}
	var incomeOrder []string
	for _, inc := range req.Incomes {
		src := trimLabel(inc.Source)
		if src == "" || inc.Amount < 0 {
			continue
		}
		key := strings.ToLower(src)
		if cur, ok := incomes[key]; ok {
			cur.Amount += inc.Amount
			continue
		}
		incomes[key] = &IncomeItem{Source: src, Amount: inc.Amount}
		incomeOrder = append(incomeOrder, key)
	}
	type expKey struct{ cat, bucket string }
	expenses := map[expKey]*xlsx.CategoryExpense{}
	var expenseOrder []expKey
	for _, exp := range req.Expenses {
		cat := trimLabel(exp.Category)
		if cat == "" || (exp.Amount < 0 && exp.Bucket != futureBucketName) || !validBucket(exp.Bucket) {
			continue
		}
		key := expKey{strings.ToLower(cat), exp.Bucket}
		if cur, ok := expenses[key]; ok {
			cur.Amount += exp.Amount
			continue
		}
		expenses[key] = &xlsx.CategoryExpense{Category: cat, Bucket: exp.Bucket, Amount: exp.Amount}
		expenseOrder = append(expenseOrder, key)
	}
	accounts := map[string]*xlsx.AccountBalance{}
	var accountOrder []string
	for _, acc := range req.Accounts {
		name := trimLabel(acc.Account)
		if !hasAlphanumeric(name) {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := accounts[key]; ok {
			continue
		}
		accounts[key] = &xlsx.AccountBalance{Account: name, Amount: acc.Amount, Currency: strings.ToUpper(strings.TrimSpace(acc.Currency))}
		accountOrder = append(accountOrder, key)
	}

	// A foreign currency must be one we hold a rate for, otherwise totals could not be converted.
	var rates map[string]float64
	for _, k := range accountOrder {
		cur := accounts[k].Currency
		if cur == "" || cur == baseCurrency {
			continue
		}
		if rates == nil {
			t, err := ensureRates(false)
			if err != nil {
				return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
			}
			rates = t.Rates
		}
		if _, ok := rates[cur]; !ok {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "unsupported or unavailable currency: " + cur})
		}
	}

	totalIncome := req.TotalNetIncome
	if len(incomeOrder) > 0 {
		totalIncome = 0
		for _, k := range incomeOrder {
			totalIncome += incomes[k].Amount
		}
	}
	if totalIncome < 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "income must be non-negative"})
	}

	tx, _, err := beginBudget(userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`
		UPDATE budget_months
		SET starting_balance = $1, total_net_income = $2, budget = $3,
		    goal_fundamentals_pct = $4, goal_fun_pct = $5, goal_future_pct = $6, source = ''
		WHERE id = $7 AND user_id = $8`,
		req.StartingBalance, totalIncome, req.Budget,
		req.GoalFundamentalsPct, req.GoalFunPct, req.GoalFuturePct,
		monthID, userID,
	)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	// Child rows are only touched after the month is proven to belong to this user.
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "budget month not found"})
	}

	fail := func(err error) error {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if _, err := tx.Exec(`DELETE FROM month_incomes WHERE month_id = $1`, monthID); err != nil {
		return fail(err)
	}
	for _, k := range incomeOrder {
		if _, err := tx.Exec(`INSERT INTO month_incomes (month_id, source, amount) VALUES ($1, $2, $3)`, monthID, incomes[k].Source, incomes[k].Amount); err != nil {
			return fail(err)
		}
	}
	// A Future You expense named like a savings goal is a deposit into it: move the goal by the change.
	newFuture := map[string]float64{}
	for _, k := range expenseOrder {
		if e := expenses[k]; e.Bucket == "Future You" {
			newFuture[strings.ToLower(e.Category)] += e.Amount
		}
	}
	if err := syncGoalDeposits(tx, userID, monthID, newFuture); err != nil {
		return fail(err)
	}
	incomingRows := make([]spendRow, 0, len(expenseOrder))
	for _, k := range expenseOrder {
		e := expenses[k]
		incomingRows = append(incomingRows, spendRow{e.Category, e.Bucket, e.Amount})
	}
	actorID, _ := c.Get("actor_id").(string)
	if actorID == "" {
		actorID = userID
	}
	if err := logEntries(tx, userID, actorID, monthID, incomingRows); err != nil {
		return fail(err)
	}
	if _, err := tx.Exec(`DELETE FROM month_expenses WHERE month_id = $1`, monthID); err != nil {
		return fail(err)
	}
	for _, k := range expenseOrder {
		e := expenses[k]
		if _, err := tx.Exec(`INSERT INTO month_expenses (month_id, category, bucket, amount) VALUES ($1, $2, $3, $4)`, monthID, e.Category, e.Bucket, e.Amount); err != nil {
			return fail(err)
		}
	}
	// An account sent without a currency keeps the one it already had, so older clients cannot reset it to NPR.
	var existing []struct {
		Account  string `db:"account"`
		Currency string `db:"currency"`
	}
	if err := tx.Select(&existing, `SELECT account, currency FROM month_accounts WHERE month_id = $1`, monthID); err != nil {
		return fail(err)
	}
	keptCurrency := map[string]string{}
	for _, e := range existing {
		keptCurrency[strings.ToLower(e.Account)] = e.Currency
	}
	if _, err := tx.Exec(`DELETE FROM month_accounts WHERE month_id = $1`, monthID); err != nil {
		return fail(err)
	}
	for _, k := range accountOrder {
		cur := accounts[k].Currency
		if cur == "" {
			cur = normaliseCurrency(keptCurrency[k])
		}
		if _, err := tx.Exec(`INSERT INTO month_accounts (month_id, account, amount, currency) VALUES ($1, $2, $3, $4)`, monthID, accounts[k].Account, accounts[k].Amount, cur); err != nil {
			return fail(err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "updated"})
}

// syncGoalDeposits compares the month's stored Future You rows with the incoming ones and applies the
// difference to savings goals of the same name (case-insensitive), so every way of saving a month
// keeps the Savings page in step. A goal never goes below zero.
func syncGoalDeposits(tx *sqlx.Tx, userID, monthID string, incoming map[string]float64) error {
	var old []struct {
		Category string  `db:"category"`
		Amount   float64 `db:"amount"`
	}
	if err := tx.Select(&old, `SELECT category, amount FROM month_expenses WHERE month_id = $1 AND bucket = 'Future You'`, monthID); err != nil {
		return err
	}
	delta := map[string]float64{}
	for _, o := range old {
		delta[strings.ToLower(o.Category)] -= o.Amount
	}
	for k, v := range incoming {
		delta[k] += v
	}
	start, err := monthStartOf(tx, monthID)
	if err != nil {
		return err
	}
	for name, d := range delta {
		if math.Abs(d) < 0.005 {
			continue
		}
		if err := moveGoal(tx, userID, name, start, d, "deposit", ""); err != nil {
			return err
		}
	}
	return nil
}

func hasAlphanumeric(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func validBucket(b string) bool {
	return b == "Fundamentals" || b == "Fun Bucket" || b == "Future You"
}

// nepaliMonthToDates maps a workbook sheet name such as "Asaar 2083" or "Poush" onto the real
// Nepali calendar. A missing year resolves to the latest such month that is not in the future.
// The returned label is canonical ("Ashadh 2083") so imports never duplicate auto-created months.
func nepaliMonthToDates(name string, now time.Time, fallback bs.Month) (label string, start, end time.Time) {
	idx, year, ok := bs.Parse(name)
	m := fallback
	if ok {
		current := bs.Containing(bs.Nepali, now)
		if year == 0 {
			year = current.Year
			if current.Before(bs.Month{Year: year, Index: idx}) {
				year--
			}
		}
		m = bs.Month{Year: year, Index: idx}
	}
	start, end = m.Range()
	return m.Label(), start, end
}

// ImportWorkbookToDBHandler imports an uploaded .xlsx workbook into budget_months, month_expenses, month_accounts, and savings_plans.
func ImportWorkbookToDBHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	file, err := c.FormFile("file")
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "file upload required"})
	}
	src, err := file.Open()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "could not open file"})
	}
	defer src.Close()

	wb, err := xlsx.ParseReader(src)
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid xlsx: " + err.Error()})
	}

	// Bring any legacy-named months onto the Nepali calendar first so the import updates them in place.
	if cal, err := budgetCalendar(db.DB, userID); err != nil {
		return fail(c, err)
	} else if cal == bs.Nepali {
		if err := normalizeLegacyMonths(userID); err != nil {
			return fail(c, err)
		}
	}

	tx, cal, err := beginBudget(userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	defer func() { _ = tx.Rollback() }()
	fail := func(err error) error {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "import failed: " + err.Error()})
	}
	if cal != bs.Nepali {
		return bad(c, "The workbook has Nepali months and your budget runs by English ones. Change Settings, Months to Nepali, import it, and change back.")
	}

	now := time.Now().UTC()
	current := bs.Containing(bs.Nepali, now)
	for idx, m := range wb.Months {
		// A sheet whose name is not a Nepali month is placed relative to today (newest first).
		fallback := current
		for i := 0; i < idx; i++ {
			fallback = fallback.Prev()
		}
		label, startDate, endDate := nepaliMonthToDates(m.Month, now, fallback)

		var monthID string
		err := tx.QueryRow(`
			INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (user_id, name) DO UPDATE
			SET start_date = EXCLUDED.start_date,
			    end_date = EXCLUDED.end_date,
			    starting_balance = EXCLUDED.starting_balance,
			    total_net_income = EXCLUDED.total_net_income,
			    budget = EXCLUDED.budget
			RETURNING id`,
			userID, label, startDate.Format(dateLayout), endDate.Format(dateLayout),
			m.StartingBalance, m.TotalNetIncome, m.Budget,
		).Scan(&monthID)
		if err != nil {
			return fail(err)
		}

		for _, exp := range m.Expenses {
			if _, err := tx.Exec(`
				INSERT INTO month_expenses (month_id, category, bucket, amount)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (month_id, category, bucket) DO UPDATE SET amount = EXCLUDED.amount`,
				monthID, exp.Category, exp.Bucket, exp.Amount,
			); err != nil {
				return fail(err)
			}
		}
		for _, acc := range m.Accounts {
			if !hasAlphanumeric(acc.Account) {
				continue
			}
			if _, err := tx.Exec(`
				INSERT INTO month_accounts (month_id, account, amount)
				VALUES ($1, $2, $3)
				ON CONFLICT (month_id, account) DO UPDATE SET amount = EXCLUDED.amount`,
				monthID, acc.Account, acc.Amount,
			); err != nil {
				return fail(err)
			}
		}
	}

	for _, p := range wb.Plan {
		if _, err := tx.Exec(`
			INSERT INTO savings_plans (user_id, name, target_amount, collected_total, type, remarks)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (user_id, name) DO UPDATE
			SET target_amount = EXCLUDED.target_amount,
			    collected_total = EXCLUDED.collected_total,
			    type = EXCLUDED.type,
			    remarks = EXCLUDED.remarks`,
			userID, p.Name, p.TargetAmount, p.CollectedTotal, p.Type, p.Remarks,
		); err != nil {
			return fail(err)
		}
	}

	if err := tx.Commit(); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"status":          "imported",
		"months_imported": len(wb.Months),
		"plans_imported":  len(wb.Plan),
	})
}

type UpsertSavingsPlanRequest struct {
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	TargetAmount   float64 `json:"target_amount"`
	CollectedTotal float64 `json:"collected_total"`
	Remarks        string  `json:"remarks"`
	TargetDate     string  `json:"target_date"` // YYYY-MM-DD or empty
}

// SavingsSummary covers every goal.
type SavingsSummary struct {
	TotalSaved  float64 `json:"total_saved"`
	TotalTarget float64 `json:"total_target"`
	// Saved money counted up to each goal's own target; a goal without a target adds nothing.
	TowardTarget float64 `json:"toward_target"`
}

// GetSavingsPlansHandler lists savings goals, one page at a time. Query: page, limit (max 20), search (name).
func GetSavingsPlansHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	page, limit, offset := pageArgs(c, defaultPageSize)
	term := searchTerm(c)
	var sum struct {
		Total  int     `db:"total"`
		Saved  float64 `db:"saved"`
		Target float64 `db:"target"`
		Toward float64 `db:"toward"`
	}
	if err := db.DB.Get(&sum, `SELECT COUNT(*) AS total, COALESCE(SUM(collected_total), 0) AS saved, COALESCE(SUM(target_amount), 0) AS target,
		COALESCE(SUM(LEAST(collected_total, target_amount)), 0) AS toward
		FROM savings_plans WHERE user_id = $1 AND ($2 = '' OR name ILIKE $3)`, userID, term, likePattern(term)); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	items := []SavingsGoal{}
	if err := db.DB.Select(&items, `SELECT name, target_amount, collected_total, type, remarks, COALESCE(TO_CHAR(target_date, 'YYYY-MM-DD'), '') AS target_date FROM savings_plans
		WHERE user_id = $1 AND ($2 = '' OR name ILIKE $3) ORDER BY name LIMIT $4 OFFSET $5`, userID, term, likePattern(term), limit, offset); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if err := fillGoalMoney(userID, items); err != nil {
		return fail(c, err)
	}
	if err := fillGoalPace(userID, items, time.Now()); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, makePage(items, sum.Total, page, limit, SavingsSummary{TotalSaved: sum.Saved, TotalTarget: sum.Target, TowardTarget: sum.Toward}))
}

// UpsertSavingsPlanHandler creates or updates a savings goal for the authenticated user.
func UpsertSavingsPlanHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	var req UpsertSavingsPlanRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	name := strings.TrimSpace(req.Name)
	planType := strings.TrimSpace(req.Type)
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}
	if planType == "" {
		planType = "Need"
	}
	if req.TargetAmount < 0 || req.CollectedTotal < 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "amounts must be non-negative"})
	}

	var targetDate interface{}
	if td := strings.TrimSpace(req.TargetDate); td != "" {
		if _, err := time.Parse(dateLayout, td); err != nil {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": "target_date must be YYYY-MM-DD"})
		}
		targetDate = td
	}

	tx, cal, err := beginBudget(userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	defer func() { _ = tx.Rollback() }()
	var before float64
	if err := tx.Get(&before, `SELECT collected_total FROM savings_plans WHERE user_id = $1 AND name = $2 FOR UPDATE`, userID, name); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if _, err := tx.Exec(`
		INSERT INTO savings_plans (user_id, name, target_amount, collected_total, type, remarks, target_date)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id, name) DO UPDATE
		SET target_amount = EXCLUDED.target_amount,
		    collected_total = EXCLUDED.collected_total,
		    type = EXCLUDED.type,
		    remarks = EXCLUDED.remarks,
		    target_date = EXCLUDED.target_date`,
		userID, name, req.TargetAmount, req.CollectedTotal, planType, strings.TrimSpace(req.Remarks), targetDate,
	); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	// A hand edit of the collected amount is a movement in the current month.
	if d := req.CollectedTotal - before; math.Abs(d) >= 0.005 {
		if _, err := tx.Exec(`INSERT INTO savings_ledger (user_id, name, month_start, delta, kind) VALUES ($1, $2, $3, $4, 'manual')`,
			userID, name, monthStartFor(cal, time.Now()).Format(dateLayout), d); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		if d < 0 {
			if err := settleGoal(tx, userID, name, ""); err != nil {
				return fail(c, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]string{"status": "saved"})
}

// DeleteSavingsPlanHandler removes a savings goal by name for the authenticated user.
func DeleteSavingsPlanHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	name := strings.TrimSpace(c.QueryParam("name"))
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}

	tx, _, err := beginBudget(userID)
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM goal_places WHERE user_id = $1 AND LOWER(goal) = LOWER($2)`, userID, name); err != nil {
		return fail(c, err)
	}
	if _, err := tx.Exec(`DELETE FROM savings_ledger WHERE user_id = $1 AND LOWER(name) = LOWER($2)`, userID, name); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if _, err := tx.Exec(`DELETE FROM savings_plans WHERE user_id = $1 AND name = $2`, userID, name); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}
