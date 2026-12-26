package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"masanta-api/bs"
	"masanta-api/cashew"
	"masanta-api/db"
	"math"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
	"github.com/lib/pq"
)

const maxCashewBytes = 50 << 20

// readCashewUpload stores the upload in a private temp file (SQLite needs a path), reads it and removes it.
func readCashewUpload(c echo.Context, cal bs.Calendar) (*cashew.Result, int, error) {
	file, err := c.FormFile("file")
	if err != nil {
		return nil, 0, errors.New("choose a Cashew backup file first")
	}
	if file.Size > maxCashewBytes {
		return nil, 0, errors.New("the file is larger than 50 MB")
	}
	src, err := file.Open()
	if err != nil {
		return nil, 0, errors.New("could not open the file")
	}
	defer src.Close()
	tmp, err := os.CreateTemp("", "cashew-*.sqlite")
	if err != nil {
		return nil, 0, errors.New("the server could not store the file")
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, io.LimitReader(src, maxCashewBytes+1))
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return nil, 0, errors.New("the server could not store the file")
	}
	data, err := cashew.Read(tmp.Name(), time.Local)
	if err != nil {
		return nil, 0, err
	}
	res := data.Build(cal, time.Now())
	if len(res.Months) == 0 {
		return nil, 0, errors.New("this Cashew backup has no paid transactions to import")
	}
	return &res, data.Schema, nil
}

// bucketHints guesses a bucket for a category this account has not used before. First match wins.
var bucketHints = []struct {
	bucket string
	words  []string
}{
	{futureBucketName, []string{"invest", "saving", "emergency", "retire", "mutual fund", "sip", "share market"}},
	{"Fundamentals", []string{
		"grocer", "rent", "mortgage", "utilit", "bill", "fee", "internet", "phone", "sim", "electric", "water", "gas", "fuel",
		"transport", "transit", "bike", "health", "medic", "hospital", "insur", "tax", "school", "college", "educat", "tuition",
		"lunch", "dining", "food", "tea", "baker", "loan", "charge", "work", "book", "family", "child",
	}},
}

func guessBucket(category string) string {
	low := strings.ToLower(category)
	for _, h := range bucketHints {
		for _, w := range h.words {
			if strings.Contains(low, w) {
				return h.bucket
			}
		}
	}
	return "Fun Bucket"
}

// knownBuckets maps each category (lower case) to the bucket this account has used most for it.
func knownBuckets(userID string) (map[string]string, error) {
	var rows []struct {
		Category string `db:"category"`
		Bucket   string `db:"bucket"`
	}
	err := db.DB.Select(&rows, `SELECT LOWER(e.category) AS category, e.bucket FROM month_expenses e
		JOIN budget_months m ON m.id = e.month_id WHERE m.user_id = $1
		GROUP BY LOWER(e.category), e.bucket ORDER BY COUNT(*), e.bucket`, userID)
	out := map[string]string{}
	for _, r := range rows {
		out[r.Category] = r.Bucket // ordered by use, so the most used one lands last
	}
	return out, err
}

// existingMonths returns the account's months by canonical name; filled says whether anything was entered.
type existingMonth struct {
	ID     string `db:"id"`
	Name   string `db:"name"`
	Filled bool   `db:"filled"`
	// Imported: exactly as the last Cashew import wrote it, so a newer backup may refresh it.
	Imported bool `db:"imported"`
}

func existingMonths(q sqlx.Queryer, userID string) (map[string]existingMonth, error) {
	var list []existingMonth
	err := sqlx.Select(q, &list, `SELECT m.id, m.name,
		(m.total_net_income > 0 OR EXISTS (SELECT 1 FROM month_expenses WHERE month_id = m.id AND amount > 0)) AS filled, m.source = 'cashew' AS imported
		FROM budget_months m WHERE m.user_id = $1`, userID)
	out := make(map[string]existingMonth, len(list))
	for _, m := range list {
		out[m.Name] = m
	}
	return out, err
}

type cashewMonth struct {
	Name   string  `json:"name"`
	Income float64 `json:"income"`
	Spent  float64 `json:"spent"`
	Saved  float64 `json:"saved"`
	// InApp: this month already has figures here, so the person must choose which to keep.
	InApp bool `json:"in_app"`
}

type cashewCategory struct {
	Name    string  `json:"name"`
	Bucket  string  `json:"bucket"`
	Icon    string  `json:"icon"`
	Color   string  `json:"color"`
	Known   bool    `json:"known"` // bucket comes from this account's own history, not a guess
	Total   float64 `json:"total"`
	Monthly float64 `json:"monthly"` // average over the last six months
}

type cashewGoal struct {
	Name   string  `json:"name"`
	Target float64 `json:"target"`
	Saved  float64 `json:"saved"`
	InApp  bool    `json:"in_app"`
}

type cashewRule struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	Amount    float64 `json:"amount"`
	Frequency string  `json:"frequency"`
}

type cashewAccount struct {
	Name     string  `json:"name"`
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	// Savings is the choice made before or, for a new account, a suggestion.
	Savings bool `json:"savings"`
	// InGoals is goal money it holds on top of Amount (NPR).
	InGoals float64 `json:"in_goals"`
}

type cashewPreview struct {
	Schema       int              `json:"schema"`
	First        string           `json:"first_date"`
	Last         string           `json:"last_date"`
	Transactions int              `json:"transactions"`
	Months       []cashewMonth    `json:"months"`
	Categories   []cashewCategory `json:"categories"`
	Accounts     []cashewAccount  `json:"accounts"`
	Goals        []cashewGoal     `json:"goals"`
	Recurring    []cashewRule     `json:"recurring"`
	Limits       int              `json:"limits"`
	Budget       float64          `json:"budget"`
	Transfers    int              `json:"transfers"`
	Unpaid       int              `json:"unpaid"`
	Loans        int              `json:"loans"`
	LentOut      float64          `json:"lent_out"`
	Borrowed     float64          `json:"borrowed"`
	NoRate       []string         `json:"no_rate"`
}

func sumRows(rs []cashew.Row) float64 {
	t := 0.0
	for _, r := range rs {
		t += r.Amount
	}
	return math.Round(t*100) / 100
}

// PreviewCashewHandler reads a backup and says what an import would do. It changes no data.
func PreviewCashewHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	cal, err := EnsureCurrentMonths(userID, time.Now())
	if err != nil {
		return fail(c, err)
	}
	res, schema, err := readCashewUpload(c, cal)
	if err != nil {
		return bad(c, err.Error())
	}
	have, err := existingMonths(db.DB, userID)
	if err != nil {
		return fail(c, err)
	}
	known, err := knownBuckets(userID)
	if err != nil {
		return fail(c, err)
	}
	var goalNames []string
	if err := db.DB.Select(&goalNames, `SELECT LOWER(name) FROM savings_plans WHERE user_id = $1`, userID); err != nil {
		return fail(c, err)
	}

	p := cashewPreview{
		Schema: schema, First: res.First.Format(dateLayout), Last: res.Last.Format(dateLayout), Transactions: len(res.Transactions),
		Months: []cashewMonth{}, Categories: []cashewCategory{}, Accounts: []cashewAccount{}, Goals: []cashewGoal{}, Recurring: []cashewRule{},
		Limits: len(res.Limits), Budget: res.Budget, Transfers: res.Transfers, Unpaid: res.Unpaid, Loans: res.Loans,
		LentOut: res.LentOut, Borrowed: res.Borrowed, NoRate: append([]string{}, res.NoRateCurrency...),
	}
	total, recent := map[string]float64{}, map[string]float64{}
	recentFrom := max(0, len(res.Months)-6)
	for i, m := range res.Months {
		spent := sumRows(m.Expenses)
		for _, e := range m.Expenses {
			total[e.Name] += e.Amount
			if i >= recentFrom {
				recent[e.Name] += e.Amount
			}
		}
		cm := cashewMonth{Name: m.Month.Label(), Income: sumRows(m.Incomes), Spent: spent, Saved: sumRows(m.Deposits), InApp: have[m.Month.Label()].Filled && !have[m.Month.Label()].Imported}
		if cm.Income > 0 || cm.Spent > 0 || cm.Saved > 0 {
			p.Months = append(p.Months, cm)
		}
	}
	n := float64(len(res.Months) - recentFrom)
	for name, t := range total {
		cat := cashewCategory{Name: name, Total: math.Round(t), Monthly: math.Round(recent[name] / n)}
		if cat.Bucket, cat.Known = known[strings.ToLower(name)]; !cat.Known {
			cat.Bucket = guessBucket(name)
		}
		p.Categories = append(p.Categories, cat)
	}
	for i := range p.Categories {
		for _, l := range res.Looks {
			if l.Name == p.Categories[i].Name {
				p.Categories[i].Icon, p.Categories[i].Color = l.Icon, l.Color
			}
		}
	}
	sort.Slice(p.Categories, func(i, j int) bool {
		a, b := p.Categories[i], p.Categories[j]
		return a.Total > b.Total || (a.Total == b.Total && a.Name < b.Name)
	})
	prefs, err := accountPrefs(db.DB, userID)
	if err != nil {
		return fail(c, err)
	}
	savesIn := func(account string) bool {
		for _, p := range prefs {
			if strings.EqualFold(p.Account, account) {
				return p.Savings
			}
		}
		return slices.Contains(res.SavingsAccounts, account)
	}
	for _, a := range res.Months[len(res.Months)-1].Accounts {
		var inGoals float64
		for _, g := range res.Goals {
			for _, r := range g.Places {
				if r.Name == a.Name {
					inGoals += r.Amount
				}
			}
		}
		p.Accounts = append(p.Accounts, cashewAccount{a.Name, a.Amount, a.Currency, savesIn(a.Name), math.Round(inGoals*100) / 100})
	}
	for _, g := range res.Goals {
		inApp := false
		for _, n := range goalNames {
			inApp = inApp || strings.EqualFold(n, g.Name)
		}
		p.Goals = append(p.Goals, cashewGoal{g.Name, g.Target, g.Collected, inApp})
	}
	for _, r := range res.Recurring {
		p.Recurring = append(p.Recurring, cashewRule{r.Name, ruleKind(r), r.Amount, r.Frequency})
	}
	return c.JSON(http.StatusOK, p)
}

func ruleKind(r cashew.Recurring) string {
	if r.Income {
		return "income"
	}
	return "expense"
}

type cashewOptions struct {
	// Existing decides months that have figures both here and in Cashew: "keep" (default) or "replace".
	Existing     string            `json:"existing"`
	Buckets      map[string]string `json:"buckets"` // category -> bucket
	Transactions bool              `json:"transactions"`
	Goals        bool              `json:"goals"`
	Recurring    bool              `json:"recurring"`
	Limits       bool              `json:"limits"`
	// SavingsAccounts are the accounts kept apart from spending. Left out: earlier choices stay and new
	// accounts follow the suggestion.
	SavingsAccounts *[]string `json:"savings_accounts"`
}

type cashewCounts struct {
	MonthsAdded    int `json:"months_added"`
	MonthsReplaced int `json:"months_replaced"`
	MonthsKept     int `json:"months_kept"`
	Transactions   int `json:"transactions"`
	Goals          int `json:"goals"`
	Recurring      int `json:"recurring"`
	Limits         int `json:"limits"`
}

// ImportCashewHandler imports a backup. It is safe to repeat with a newer file: months are matched by
// name and transactions by their Cashew id, so nothing is counted twice.
func ImportCashewHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	opt := cashewOptions{Existing: "keep", Transactions: true, Goals: true, Recurring: true, Limits: true}
	if raw := c.FormValue("options"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &opt); err != nil {
			return bad(c, "options are not valid")
		}
	}
	if opt.Existing != "keep" && opt.Existing != "replace" {
		return bad(c, "existing must be keep or replace")
	}
	for _, b := range opt.Buckets {
		if !validBucket(b) {
			return bad(c, "unknown bucket: "+b)
		}
	}
	cal, err := EnsureCurrentMonths(userID, time.Now())
	if err != nil {
		return fail(c, err)
	}
	res, _, err := readCashewUpload(c, cal)
	if err != nil {
		return bad(c, err.Error())
	}
	known, err := knownBuckets(userID)
	if err != nil {
		return fail(c, err)
	}
	// Replacing overwrites figures the person typed, so a copy is made first; no copy, no replace.
	if opt.Existing == "replace" {
		if _, err := runBackup(userID, time.Now()); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Nothing was changed: a safety backup could not be made first."})
		}
	}
	bucketOf := func(cat string) string {
		if b, ok := opt.Buckets[cat]; ok {
			return b
		}
		if b, ok := known[strings.ToLower(cat)]; ok {
			return b
		}
		return guessBucket(cat)
	}

	tx, now, err := beginBudget(userID)
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	if now != cal {
		return otherCalendar(c, now)
	}
	counts, err := importCashew(tx, userID, res, opt, bucketOf)
	if err != nil {
		return fail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, counts)
}

func importCashew(tx *sqlx.Tx, userID string, res *cashew.Result, opt cashewOptions, bucketOf func(string) string) (cashewCounts, error) {
	var n cashewCounts
	replace := opt.Existing == "replace"
	have, err := existingMonths(tx, userID)
	if err != nil {
		return n, err
	}
	pct := struct {
		Fund   float64 `db:"goal_fundamentals_pct"`
		Fun    float64 `db:"goal_fun_pct"`
		Future float64 `db:"goal_future_pct"`
	}{40, 40, 20}
	if err := tx.Get(&pct, `SELECT goal_fundamentals_pct, goal_fun_pct, goal_future_pct FROM budget_months
		WHERE user_id = $1 ORDER BY start_date DESC LIMIT 1`, userID); err != nil && !errors.Is(err, errNoRows) {
		return n, err
	}

	written := map[string]bool{}
	for _, m := range res.Months {
		old, exists := have[m.Month.Label()]
		blank := len(m.Incomes)+len(m.Expenses)+len(m.Deposits) == 0
		if exists && ((blank && !old.Imported) || (old.Filled && !replace && !old.Imported)) {
			if old.Filled && !blank {
				n.MonthsKept++
			}
			continue
		}
		income := sumRows(m.Incomes)
		id := old.ID
		if exists {
			// A budget set in the app stays when Cashew has none for that month.
			if _, err := tx.Exec(`UPDATE budget_months SET starting_balance = $2, total_net_income = $3,
				source = 'cashew', budget = CASE WHEN $4::numeric > 0 THEN $4::numeric ELSE budget END, lent = $5 WHERE id = $1`, id, m.Start, income, m.Budget, m.Lent); err != nil {
				return n, err
			}
			for _, t := range []string{"month_incomes", "month_expenses", "month_accounts"} {
				if _, err := tx.Exec(`DELETE FROM `+t+` WHERE month_id = $1`, id); err != nil {
					return n, err
				}
			}
		} else {
			start, end := m.Month.Range()
			if err := tx.Get(&id, `INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct, lent, source)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'cashew') RETURNING id`,
				userID, m.Month.Label(), start.Format(dateLayout), end.Format(dateLayout), m.Start, income, m.Budget, pct.Fund, pct.Fun, pct.Future, m.Lent); err != nil {
				return n, err
			}
		}
		written[m.Month.Label()] = true
		if old.Filled {
			n.MonthsReplaced++
		} else if !blank {
			n.MonthsAdded++
		}
		if err := insertCashewRows(tx, id, m, bucketOf); err != nil {
			return n, err
		}
	}

	for _, a := range res.Months[len(res.Months)-1].Accounts {
		chosen := res.SavingsAccounts
		if opt.SavingsAccounts != nil {
			chosen = *opt.SavingsAccounts
		}
		if err := saveAccountPref(tx, userID, a.Name, slices.Contains(chosen, a.Name), opt.SavingsAccounts == nil); err != nil {
			return n, err
		}
	}

	if opt.Goals {
		current := bs.Containing(res.Calendar, time.Now()).Label()
		for _, g := range res.Goals {
			done, err := importCashewGoal(tx, userID, g, replace || written[current] && have[current].Imported)
			if err != nil {
				return n, err
			}
			if done {
				n.Goals++
			}
		}
	}
	if opt.Recurring {
		for _, r := range res.Recurring {
			it := recurringFromCashew(res.Calendar, r, bucketOf)
			if msg := it.normalise(); msg != "" {
				continue
			}
			// Not applied to the current month: what was really paid is already in the import.
			q := `INSERT INTO recurring_items (user_id, kind, name, bucket, amount, frequency, due_day, due_month)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (user_id, kind, name, bucket) DO `
			if replace {
				q += `UPDATE SET amount = EXCLUDED.amount, frequency = EXCLUDED.frequency, due_day = EXCLUDED.due_day, due_month = EXCLUDED.due_month`
			} else {
				q += `NOTHING`
			}
			r, err := tx.Exec(q, userID, it.Kind, it.Name, it.Bucket, it.Amount, it.Frequency, it.DueDay, it.DueMonth)
			if err != nil {
				return n, err
			}
			k, _ := r.RowsAffected()
			n.Recurring += int(k)
		}
	}
	if opt.Limits {
		for _, l := range res.Limits {
			r, err := tx.Exec(`INSERT INTO category_allowances (user_id, category, amount)
				SELECT $1::uuid, $2::text, $3::numeric
				WHERE NOT EXISTS (SELECT 1 FROM category_allowances WHERE user_id = $1::uuid AND LOWER(category) = LOWER($2::text))`, userID, l.Name, l.Amount)
			if err != nil {
				return n, err
			}
			k, _ := r.RowsAffected()
			n.Limits += int(k)
		}
	}
	if opt.Transactions {
		n.Transactions, err = importCashewTransactions(tx, userID, res, written, replace, bucketOf)
	}
	return n, err
}

func insertCashewRows(tx *sqlx.Tx, monthID string, m cashew.Month, bucketOf func(string) string) error {
	for _, r := range m.Incomes {
		if _, err := tx.Exec(`INSERT INTO month_incomes (month_id, source, amount) VALUES ($1, $2, $3)
			ON CONFLICT (month_id, source) DO UPDATE SET amount = month_incomes.amount + EXCLUDED.amount`, monthID, r.Name, r.Amount); err != nil {
			return err
		}
	}
	add := func(cat, bucket string, amount float64) error {
		_, err := tx.Exec(`INSERT INTO month_expenses (month_id, category, bucket, amount) VALUES ($1, $2, $3, $4)
			ON CONFLICT (month_id, category, bucket) DO UPDATE SET amount = month_expenses.amount + EXCLUDED.amount`, monthID, cat, bucket, amount)
		return err
	}
	for _, r := range m.Expenses {
		if err := add(r.Name, bucketOf(r.Name), r.Amount); err != nil {
			return err
		}
	}
	for _, r := range m.Deposits {
		if err := add(r.Name, futureBucketName, r.Amount); err != nil {
			return err
		}
	}
	for _, a := range m.Accounts {
		if _, err := tx.Exec(`INSERT INTO month_accounts (month_id, account, amount, currency) VALUES ($1, $2, $3, $4)
			ON CONFLICT (month_id, account) DO NOTHING`, monthID, a.Name, a.Amount, a.Currency); err != nil {
			return err
		}
	}
	return nil
}

// importCashewGoal writes the goal and its month-by-month ledger, so net worth history is right (B-11).
func importCashewGoal(tx *sqlx.Tx, userID string, g cashew.Goal, replace bool) (bool, error) {
	var name string
	err := tx.Get(&name, `SELECT name FROM savings_plans WHERE user_id = $1 AND LOWER(name) = LOWER($2)`, userID, g.Name)
	if err != nil && !errors.Is(err, errNoRows) {
		return false, err
	}
	exists := err == nil
	if exists && !replace {
		return false, nil
	}
	var end interface{}
	if !g.End.IsZero() {
		end = g.End.Format(dateLayout)
	}
	if exists {
		if _, err := tx.Exec(`UPDATE savings_plans SET target_amount = $3, collected_total = $4, target_date = $5 WHERE user_id = $1 AND name = $2`,
			userID, name, g.Target, g.Collected, end); err != nil {
			return false, err
		}
		if _, err := tx.Exec(`DELETE FROM savings_ledger WHERE user_id = $1 AND LOWER(name) = LOWER($2)`, userID, name); err != nil {
			return false, err
		}
	} else {
		name = g.Name
		if _, err := tx.Exec(`INSERT INTO savings_plans (user_id, name, target_amount, collected_total, type, remarks, target_date)
			VALUES ($1, $2, $3, $4, 'Need', 'Imported from Cashew', $5)`, userID, name, g.Target, g.Collected, end); err != nil {
			return false, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM goal_places WHERE user_id = $1 AND LOWER(goal) = LOWER($2)`, userID, name); err != nil {
		return false, err
	}
	for _, p := range g.Places {
		if err := addPlace(tx, userID, name, p.Name, p.Amount); err != nil {
			return false, err
		}
	}
	for m, delta := range g.Moves {
		if math.Abs(delta) < 0.005 {
			continue
		}
		start, _ := m.Range()
		if _, err := tx.Exec(`INSERT INTO savings_ledger (user_id, name, month_start, delta, kind) VALUES ($1, $2, $3, $4, 'deposit')`,
			userID, name, start.Format(dateLayout), math.Round(delta*100)/100); err != nil {
			return false, err
		}
	}
	return true, nil
}

func recurringFromCashew(cal bs.Calendar, r cashew.Recurring, bucketOf func(string) string) RecurringItem {
	m := bs.Containing(cal, r.Next)
	start, _ := m.Range()
	it := RecurringItem{Kind: ruleKind(r), Name: r.Name, Amount: r.Amount, Frequency: r.Frequency}
	if !r.Income {
		it.Bucket = bucketOf(r.Name)
	}
	if r.Frequency == "weekly" {
		it.DueDay = int(r.Next.Weekday())
		return it
	}
	it.DueDay = int(dateOnly(r.Next).Sub(start).Hours()/24) + 1
	if r.Frequency != "monthly" {
		it.DueMonth = m.Index + 1
	}
	return it
}

// importCashewTransactions sends everything in a few statements: a hosted database is a network hop away.
// written holds the months whose totals now come from this file; only their entries count towards a month.
func importCashewTransactions(tx *sqlx.Tx, userID string, res *cashew.Result, written map[string]bool, replace bool, bucketOf func(string) string) (int, error) {
	var ids, names, catOf, dates, kinds, accounts, toAccounts, notes, buckets, goals []string
	var amounts []float64
	var linked, ours []bool // ours: the month comes from this file, so the entry may change too
	income := map[string]bool{}
	var from, to []string // the written months, to clear what was entered here for them
	for _, m := range res.Months {
		if written[m.Month.Label()] {
			start, end := m.Month.Range()
			from, to = append(from, start.Format(dateLayout)), append(to, end.Format(dateLayout))
		}
	}
	for _, t := range res.Transactions {
		bucket := ""
		switch {
		case t.Saving:
			bucket = futureBucketName
		case t.Kind == "income":
			income[t.Category] = true
		case t.Kind == "expense":
			bucket = bucketOf(t.Category)
		}
		inFile := written[bs.Containing(res.Calendar, t.Date).Label()]
		ids = append(ids, "cashew:"+t.ID)
		names = append(names, t.Name)
		catOf = append(catOf, t.Category)
		dates = append(dates, t.Date.Format(dateLayout))
		kinds, accounts, notes = append(kinds, t.Kind), append(accounts, t.Account), append(notes, t.Note)
		toAccounts, goals = append(toAccounts, t.ToAccount), append(goals, t.Goal)
		buckets, amounts = append(buckets, bucket), append(amounts, t.Amount)
		linked, ours = append(linked, inFile && !t.Listed), append(ours, inFile)
	}
	if err := importCashewLooks(tx, userID, res.Looks, income, bucketOf); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE transactions t SET is_deleted = true FROM unnest($2::date[], $3::date[]) AS m(a, b)
		WHERE t.user_id = $1 AND t.linked AND t.external_id IS NULL AND t.transaction_date BETWEEN m.a AND m.b`, userID, pq.Array(from), pq.Array(to)); err != nil {
		return 0, err
	}
	// An entry deleted in Cashew disappears here too, in the months taken from this file.
	if _, err := tx.Exec(`UPDATE transactions t SET is_deleted = true
		WHERE t.user_id = $1 AND t.external_id LIKE 'cashew:%' AND NOT (t.external_id = ANY($2))
		  AND ($5 OR EXISTS (SELECT 1 FROM unnest($3::date[], $4::date[]) AS m(a, b) WHERE t.transaction_date BETWEEN m.a AND m.b))`,
		userID, pq.Array(ids), pq.Array(from), pq.Array(to), replace); err != nil {
		return 0, err
	}
	var added int
	err := tx.Get(&added, `
		WITH saved AS (
			INSERT INTO transactions (user_id, category_id, amount, description, transaction_date, external_id, kind, account, note, bucket, linked, to_account, goal, created_at)
			SELECT $1::uuid, (SELECT id FROM categories WHERE user_id = $1::uuid AND LOWER(name) = LOWER(r.cat) LIMIT 1), r.amount, r.name, r.day, r.ext,
			       r.kind, r.account, r.note, r.bucket, r.linked, r.to_account, r.goal, clock_timestamp()
			FROM unnest($2::text[], $3::text[], $4::text[], $5::date[], $6::numeric[], $7::text[], $8::text[], $9::text[], $10::text[], $11::bool[], $12::text[], $13::text[], $14::bool[])
				AS r(ext, name, cat, day, amount, kind, account, note, bucket, linked, to_account, goal, ours)
			WHERE r.ours OR NOT EXISTS (SELECT 1 FROM transactions t WHERE t.user_id = $1::uuid AND t.external_id = r.ext)
			ON CONFLICT (user_id, external_id) WHERE external_id IS NOT NULL DO UPDATE
			SET amount = EXCLUDED.amount, description = EXCLUDED.description, category_id = EXCLUDED.category_id, transaction_date = EXCLUDED.transaction_date,
			    kind = EXCLUDED.kind, account = EXCLUDED.account, note = EXCLUDED.note, bucket = EXCLUDED.bucket, linked = EXCLUDED.linked,
			    to_account = EXCLUDED.to_account, goal = EXCLUDED.goal, is_deleted = false
			RETURNING (xmax = 0) AS fresh)
		SELECT COUNT(*) FILTER (WHERE fresh) FROM saved`,
		userID, pq.Array(ids), pq.Array(names), pq.Array(catOf), pq.Array(dates), pq.Array(amounts), pq.Array(kinds), pq.Array(accounts), pq.Array(notes), pq.Array(buckets), pq.Array(linked),
		pq.Array(toAccounts), pq.Array(goals), pq.Array(ours))
	return added, err
}

// importCashewLooks brings the categories with their icon and colour. Starter categories nobody used are
// removed, so the list looks like the one in Cashew.
func importCashewLooks(tx *sqlx.Tx, userID string, looks []cashew.Look, income map[string]bool, bucketOf func(string) string) error {
	var names, icons, colors, buckets []string
	seen := map[string]bool{}
	for _, l := range looks {
		if k := strings.ToLower(l.Name); seen[k] {
			continue
		} else {
			seen[k] = true
		}
		bucket := ""
		if l.Saving {
			bucket = futureBucketName
		} else if !income[l.Name] {
			bucket = bucketOf(l.Name)
		}
		names, icons, colors, buckets = append(names, l.Name), append(icons, l.Icon), append(colors, l.Color), append(buckets, bucket)
	}
	if _, err := tx.Exec(`UPDATE categories c SET is_default = false, bucket = l.bucket,
			icon = CASE WHEN l.icon <> '' AND (c.icon = '' OR c.is_default) THEN l.icon ELSE c.icon END,
			color = CASE WHEN l.color <> '' AND (c.color = '' OR c.is_default) THEN l.color ELSE c.color END
		FROM unnest($2::text[], $3::text[], $4::text[], $5::text[]) AS l(name, icon, color, bucket)
		WHERE c.user_id = $1 AND LOWER(c.name) = LOWER(l.name)`, userID, pq.Array(names), pq.Array(icons), pq.Array(colors), pq.Array(buckets)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO categories (name, user_id, is_default, icon, color, bucket)
		SELECT l.name, $1::uuid, false, l.icon, l.color, l.bucket FROM unnest($2::text[], $3::text[], $4::text[], $5::text[]) AS l(name, icon, color, bucket)
		WHERE NOT EXISTS (SELECT 1 FROM categories WHERE user_id = $1::uuid AND LOWER(name) = LOWER(l.name))`,
		userID, pq.Array(names), pq.Array(icons), pq.Array(colors), pq.Array(buckets)); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM categories c WHERE c.user_id = $1 AND c.is_default
		AND NOT EXISTS (SELECT 1 FROM transactions t WHERE t.category_id = c.id)
		AND NOT EXISTS (SELECT 1 FROM month_expenses e JOIN budget_months m ON m.id = e.month_id WHERE m.user_id = $1 AND LOWER(e.category) = LOWER(c.name))`, userID)
	return err
}
