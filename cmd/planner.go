package cmd

import (
	"budget-predictor/bs"
	"budget-predictor/db"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

func uid(c echo.Context) (string, bool) {
	id, _ := c.Get("user_id").(string)
	if id == "" {
		_ = c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return "", false
	}
	return id, true
}

func fail(c echo.Context, err error) error {
	return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
}

func bad(c echo.Context, msg string) error {
	return c.JSON(http.StatusBadRequest, map[string]string{"error": msg})
}

// ---- debts ----

type Debt struct {
	ID         string  `json:"id" db:"id"`
	Name       string  `json:"name" db:"name"`
	Balance    float64 `json:"balance" db:"balance"`
	APR        float64 `json:"apr" db:"apr"`
	MinPayment float64 `json:"min_payment" db:"min_payment"`
}

// DebtSummary covers every debt, not just the page.
type DebtSummary struct {
	TotalBalance    float64 `json:"total_balance"`
	TotalMinPayment float64 `json:"total_min_payment"`
}

// GetDebtsHandler lists debts largest first, one page at a time. Query: page, limit (max 20), search.
func GetDebtsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	page, limit, offset := pageArgs(c, defaultPageSize)
	term := searchTerm(c)
	var sum struct {
		Total   int     `db:"total"`
		Balance float64 `db:"balance"`
		Min     float64 `db:"min"`
	}
	if err := db.DB.Get(&sum, `SELECT COUNT(*) AS total, COALESCE(SUM(balance), 0) AS balance, COALESCE(SUM(min_payment), 0) AS min
		FROM debts WHERE user_id = $1 AND ($2 = '' OR name ILIKE $3)`, userID, term, likePattern(term)); err != nil {
		return fail(c, err)
	}
	items := []Debt{}
	if err := db.DB.Select(&items, `SELECT id, name, balance, apr, min_payment FROM debts
		WHERE user_id = $1 AND ($2 = '' OR name ILIKE $3) ORDER BY balance DESC, name LIMIT $4 OFFSET $5`,
		userID, term, likePattern(term), limit, offset); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, makePage(items, sum.Total, page, limit, DebtSummary{TotalBalance: sum.Balance, TotalMinPayment: sum.Min}))
}

// SaveDebtHandler creates a debt or updates the one with the same name, and records its balance for the current Nepali month.
func SaveDebtHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req Debt
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	req.Name = trimLabel(req.Name)
	if req.Name == "" {
		return bad(c, "name is required")
	}
	if req.Balance < 0 || req.APR < 0 || req.MinPayment < 0 {
		return bad(c, "balance, interest rate and minimum payment cannot be negative")
	}
	if req.APR > 200 {
		return bad(c, "interest rate looks too high (annual %)")
	}
	tx, err := db.DB.Beginx()
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.Get(&req.ID, `
		INSERT INTO debts (user_id, name, balance, apr, min_payment) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id, name) DO UPDATE SET balance = EXCLUDED.balance, apr = EXCLUDED.apr, min_payment = EXCLUDED.min_payment
		RETURNING id`, userID, req.Name, req.Balance, req.APR, req.MinPayment); err != nil {
		return fail(c, err)
	}
	start, _ := bs.Containing(time.Now()).Range()
	if _, err := tx.Exec(`
		INSERT INTO debt_balances (debt_id, month_start, balance) VALUES ($1, $2, $3)
		ON CONFLICT (debt_id, month_start) DO UPDATE SET balance = EXCLUDED.balance`,
		req.ID, start.Format(dateLayout), req.Balance); err != nil {
		return fail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, req)
}

func DeleteDebtHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	res, err := db.DB.Exec(`DELETE FROM debts WHERE id = $1 AND user_id = $2`, c.Param("id"), userID)
	if err != nil {
		return fail(c, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "debt not found"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}

// ---- net worth ----

type NetWorthPoint struct {
	Month       string  `json:"month" db:"name"`
	StartDate   string  `json:"start_date" db:"start_date"`
	Assets      float64 `json:"assets" db:"assets"`
	Liabilities float64 `json:"liabilities" db:"liabilities"`
	// Savings is what the savings goals held at the start of that month, rebuilt from the savings ledger.
	Savings float64 `json:"savings" db:"-"`
	// Loans is what others owed you minus what you owed them at the end of that month.
	Loans float64 `json:"loans" db:"loans"`
	// Unassigned is income the month sheet holds that no account balance reflects yet (newest point only).
	Unassigned float64 `json:"unassigned" db:"-"`
	NetWorth   float64 `json:"net_worth" db:"-"`
	// Unconverted is true when an account is held in a currency with no known rate; it is left out of Assets.
	Unconverted bool `json:"unconverted" db:"unconverted"`
}

// GetNetWorthHandler returns assets (account balances) plus current savings-goal money, minus debts, for up to the last 12 started months, oldest first.
func GetNetWorthHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	now := time.Now()
	if err := EnsureCurrentMonths(userID, now); err != nil {
		return fail(c, err)
	}
	// Foreign balances are valued at today's rate; historical rates are not kept.
	if _, err := ensureRates(false); err != nil {
		return fail(c, err)
	}
	points := []NetWorthPoint{}
	if err := db.DB.Select(&points, `
		SELECT name, start_date, assets, liabilities, loans, unconverted FROM (
			SELECT m.name, TO_CHAR(m.start_date, 'YYYY-MM-DD') AS start_date, m.start_date AS sd,
			  COALESCE((SELECT SUM(a.amount * COALESCE(r.npr_per_unit, CASE WHEN a.currency = 'NPR' THEN 1 ELSE 0 END))
			     FROM month_accounts a LEFT JOIN exchange_rates r ON r.currency = a.currency WHERE a.month_id = m.id), 0) AS assets,
			  COALESCE((SELECT SUM(CASE t.kind WHEN 'lent' THEN t.amount ELSE -t.amount END) FROM transactions t
			     WHERE t.user_id = m.user_id AND t.is_deleted = false AND t.linked AND t.kind IN ('lent', 'borrowed') AND t.transaction_date <= m.end_date), 0) AS loans,
			  EXISTS (SELECT 1 FROM month_accounts a LEFT JOIN exchange_rates r ON r.currency = a.currency
			     WHERE a.month_id = m.id AND a.currency <> 'NPR' AND r.currency IS NULL) AS unconverted,
			  COALESCE((SELECT SUM(b.balance) FROM debts d
			     JOIN LATERAL (SELECT balance FROM debt_balances WHERE debt_id = d.id AND month_start <= m.start_date ORDER BY month_start DESC LIMIT 1) b ON true
			     WHERE d.user_id = m.user_id), 0) AS liabilities
			FROM budget_months m
			WHERE m.user_id = $1 AND m.start_date <= $2
			ORDER BY m.start_date DESC LIMIT 12
		) t ORDER BY sd`, userID, now.Format(dateLayout)); err != nil {
		return fail(c, err)
	}
	if n := len(points); n > 0 {
		var closing float64
		if err := db.DB.Get(&closing, `
			SELECT m.starting_balance + m.total_net_income - m.lent - COALESCE((SELECT SUM(e.amount) FROM month_expenses e WHERE e.month_id = m.id), 0)
			FROM budget_months m WHERE m.user_id = $1 AND m.start_date <= $2 ORDER BY m.start_date DESC LIMIT 1`,
			userID, now.Format(dateLayout)); err != nil {
			return fail(c, err)
		}
		if gap := closing - points[n-1].Assets; gap > 0 && !points[n-1].Unconverted {
			points[n-1].Unassigned = math.Round(gap*100) / 100
		}
		var total float64
		if err := db.DB.Get(&total, `SELECT COALESCE(SUM(collected_total), 0) FROM savings_plans WHERE user_id = $1`, userID); err != nil {
			return fail(c, err)
		}
		var ledger []ledgerRow
		if err := db.DB.Select(&ledger, `SELECT month_start, delta FROM savings_ledger WHERE user_id = $1`, userID); err != nil {
			return fail(c, err)
		}
		// Each month shows what the goals held then: today's total minus movements recorded since.
		for i := range points {
			start, err := time.Parse(dateLayout, points[i].StartDate)
			if err != nil {
				return fail(c, err)
			}
			points[i].Savings = savingsAt(total, ledger, start)
		}
	}
	for i := range points {
		points[i].NetWorth = points[i].Assets + points[i].Unassigned + points[i].Savings + points[i].Loans - points[i].Liabilities
	}
	return c.JSON(http.StatusOK, points)
}

// ---- tags ----

var tagPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,29}$`)

func normaliseTag(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "#"))
}

type TagEntry struct {
	ID       string  `json:"id" db:"id"`
	Tag      string  `json:"tag" db:"tag"`
	Amount   float64 `json:"amount" db:"amount"`
	Category string  `json:"category" db:"category"`
	Note     string  `json:"note" db:"note"`
	Date     string  `json:"date" db:"spent_on"`
}

type TagSummary struct {
	Tag   string  `json:"tag" db:"tag"`
	Total float64 `json:"total" db:"total"`
	Count int     `json:"count" db:"count"`
	First string  `json:"first" db:"first"`
	Last  string  `json:"last" db:"last"`
}

func AddTagEntryHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req TagEntry
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	req.Tag = normaliseTag(req.Tag)
	if !tagPattern.MatchString(req.Tag) {
		return bad(c, "tag must be 1-30 letters, numbers, - or _")
	}
	if !(req.Amount > 0) {
		return bad(c, "amount must be greater than zero")
	}
	req.Category, req.Note = trimLabel(req.Category), trimLabel(req.Note)
	if req.Date == "" {
		req.Date = time.Now().Format(dateLayout)
	}
	if _, err := time.Parse(dateLayout, req.Date); err != nil {
		return bad(c, "date must be YYYY-MM-DD")
	}
	if err := db.DB.Get(&req.ID, `
		INSERT INTO spend_tags (user_id, tag, amount, category, note, spent_on) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		userID, req.Tag, req.Amount, req.Category, req.Note, req.Date); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusCreated, req)
}

// TagsSummary covers every tag.
type TagsSummary struct {
	TotalAmount float64 `json:"total_amount"`
}

// GetTagsHandler lists tags with totals, biggest first, one page at a time. Query: page, limit (max 20), search.
func GetTagsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	page, limit, offset := pageArgs(c, defaultPageSize)
	term := normaliseTag(searchTerm(c))
	var sum struct {
		Total  int     `db:"total"`
		Amount float64 `db:"amount"`
	}
	if err := db.DB.Get(&sum, `SELECT COUNT(DISTINCT tag) AS total, COALESCE(SUM(amount), 0) AS amount FROM spend_tags
		WHERE user_id = $1 AND ($2 = '' OR tag ILIKE $3)`, userID, term, likePattern(term)); err != nil {
		return fail(c, err)
	}
	items := []TagSummary{}
	if err := db.DB.Select(&items, `
		SELECT tag, SUM(amount) AS total, COUNT(*) AS count,
		       TO_CHAR(MIN(spent_on), 'YYYY-MM-DD') AS first, TO_CHAR(MAX(spent_on), 'YYYY-MM-DD') AS last
		FROM spend_tags WHERE user_id = $1 AND ($2 = '' OR tag ILIKE $3)
		GROUP BY tag ORDER BY total DESC, tag LIMIT $4 OFFSET $5`, userID, term, likePattern(term), limit, offset); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, makePage(items, sum.Total, page, limit, TagsSummary{TotalAmount: sum.Amount}))
}

// GetTagEntriesHandler lists one tag's entries newest first, one page at a time.
func GetTagEntriesHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	page, limit, offset := pageArgs(c, defaultPageSize)
	tag := normaliseTag(c.Param("tag"))
	var total int
	if err := db.DB.Get(&total, `SELECT COUNT(*) FROM spend_tags WHERE user_id = $1 AND tag = $2`, userID, tag); err != nil {
		return fail(c, err)
	}
	items := []TagEntry{}
	if err := db.DB.Select(&items, `
		SELECT id, tag, amount, category, note, TO_CHAR(spent_on, 'YYYY-MM-DD') AS spent_on
		FROM spend_tags WHERE user_id = $1 AND tag = $2 ORDER BY spent_on DESC, created_at DESC, id LIMIT $3 OFFSET $4`,
		userID, tag, limit, offset); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, makePage(items, total, page, limit, nil))
}

func DeleteTagEntryHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	res, err := db.DB.Exec(`DELETE FROM spend_tags WHERE id = $1 AND user_id = $2`, c.Param("id"), userID)
	if err != nil {
		return fail(c, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "entry not found"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}

// ---- cash-flow calendar ----

type CashEvent struct {
	Date         string  `json:"date"`
	Name         string  `json:"name"`
	Kind         string  `json:"kind"`
	Amount       float64 `json:"amount"`
	BalanceAfter float64 `json:"balance_after"`
}

type CashFlowResponse struct {
	Total   int  `json:"total"` // events in the whole window
	Page    int  `json:"page"`
	Limit   int  `json:"limit"`
	HasMore bool `json:"has_more"`

	From           string      `json:"from"`
	To             string      `json:"to"`
	OpeningBalance float64     `json:"opening_balance"`
	Events         []CashEvent `json:"events"`
	LowestBalance  float64     `json:"lowest_balance"`
	LowestDate     string      `json:"lowest_date"`
	Shortfall      bool        `json:"shortfall"`
}

// occurrences lists every due date of the item inside [from, to] (inclusive, date-only).
func (it RecurringItem) occurrences(from, to time.Time) []time.Time {
	from, to = dateOnly(from), dateOnly(to)
	var out []time.Time
	if it.Frequency == "weekly" {
		for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
			if int(d.Weekday()) == it.DueDay {
				out = append(out, d)
			}
		}
		return out
	}
	last := bs.Containing(to)
	for m := bs.Containing(from); !last.Before(m); m = m.Next() {
		if !it.occursIn(m) {
			continue
		}
		start, _ := m.Range()
		day := it.DueDay
		if day < 1 {
			day = 1
		}
		if day > m.Days() {
			day = m.Days()
		}
		if d := start.AddDate(0, 0, day-1); !d.Before(from) && !d.After(to) {
			out = append(out, d)
		}
	}
	return out
}

// buildCashFlow lays recurring items on a timeline and tracks the running balance.
func buildCashFlow(opening float64, items []RecurringItem, from, to time.Time) CashFlowResponse {
	resp := CashFlowResponse{
		From: dateOnly(from).Format(dateLayout), To: dateOnly(to).Format(dateLayout),
		OpeningBalance: opening, Events: []CashEvent{}, LowestBalance: opening, LowestDate: dateOnly(from).Format(dateLayout),
	}
	var events []CashEvent
	for _, it := range items {
		for _, d := range it.occurrences(from, to) {
			events = append(events, CashEvent{Date: d.Format(dateLayout), Name: it.Name, Kind: it.Kind, Amount: it.Amount})
		}
	}
	// Same day: income first so a payday covers that day's bills.
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Date != events[j].Date {
			return events[i].Date < events[j].Date
		}
		return events[i].Kind == "income" && events[j].Kind != "income"
	})
	bal := opening
	for i := range events {
		if events[i].Kind == "income" {
			bal += events[i].Amount
		} else {
			bal -= events[i].Amount
		}
		events[i].BalanceAfter = bal
		if bal < resp.LowestBalance {
			resp.LowestBalance, resp.LowestDate = bal, events[i].Date
		}
	}
	resp.Shortfall = resp.LowestBalance < 0
	if events != nil {
		resp.Events = events
	}
	return resp
}

// GetCashFlowHandler projects recurring income and bills from today to the end of next month,
// starting from the balances of the current month's accounts that are for spending.
func GetCashFlowHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	now := time.Now()
	if err := EnsureCurrentMonths(userID, now); err != nil {
		return fail(c, err)
	}
	if _, err := ensureRates(false); err != nil {
		return fail(c, err)
	}
	var opening float64
	if err := db.DB.Get(&opening, `
		SELECT COALESCE(SUM(a.amount * COALESCE(r.npr_per_unit, CASE WHEN a.currency = 'NPR' THEN 1 ELSE 0 END)), 0)
		FROM month_accounts a JOIN budget_months m ON m.id = a.month_id
		LEFT JOIN exchange_rates r ON r.currency = a.currency
		WHERE m.user_id = $1 AND m.name = $2
		  AND NOT EXISTS (SELECT 1 FROM account_prefs p WHERE p.user_id = m.user_id AND p.savings AND LOWER(p.account) = LOWER(a.account))`, userID, bs.Containing(now).Label()); err != nil {
		return fail(c, err)
	}
	var items []RecurringItem
	if err := db.DB.Select(&items, `SELECT `+recurringColumns+` FROM recurring_items WHERE user_id = $1`, userID); err != nil {
		return fail(c, err)
	}
	_, end := bs.Containing(now).Next().Range()
	// Running balances depend on every earlier event, so the window is built whole and then paged.
	resp := buildCashFlow(opening, items, now, end)
	page, limit, _ := pageArgs(c, defaultPageSize)
	resp.Total, resp.Page, resp.Limit = len(resp.Events), page, limit
	resp.HasMore = page*limit < resp.Total
	resp.Events = slicePage(resp.Events, page, limit)
	return c.JSON(http.StatusOK, resp)
}

func currentMonthStart() (string, error) {
	start, _ := bs.Containing(time.Now()).Range()
	return start.Format(dateLayout), nil
}
