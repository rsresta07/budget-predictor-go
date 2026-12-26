package cmd

import (
	"encoding/csv"
	"fmt"
	"masanta-api/bs"
	"masanta-api/db"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"
)

type exportMonth struct {
	ID              string  `json:"-" db:"id"`
	Name            string  `json:"name" db:"name"`
	StartDate       string  `json:"start_date" db:"start_date"`
	EndDate         string  `json:"end_date" db:"end_date"`
	StartingBalance float64 `json:"starting_balance" db:"starting_balance"`
	TotalNetIncome  float64 `json:"total_net_income" db:"total_net_income"`
	Budget          float64 `json:"budget" db:"budget"`
	FundPct         float64 `json:"goal_fundamentals_pct" db:"goal_fundamentals_pct"`
	FunPct          float64 `json:"goal_fun_pct" db:"goal_fun_pct"`
	FuturePct       float64 `json:"goal_future_pct" db:"goal_future_pct"`
	// Lent is already taken off StartingBalance, so a reader that does not know loans still ends the month right.
	Lent    float64 `json:"lent,omitempty" db:"lent"`
	Incomes []struct {
		Source string  `json:"source" db:"source"`
		Amount float64 `json:"amount" db:"amount"`
	} `json:"incomes"`
	Expenses []struct {
		Category string  `json:"category" db:"category"`
		Bucket   string  `json:"bucket" db:"bucket"`
		Amount   float64 `json:"amount" db:"amount"`
	} `json:"expenses"`
	Accounts []struct {
		Account  string  `json:"account" db:"account"`
		Amount   float64 `json:"amount" db:"amount"`
		Currency string  `json:"currency" db:"currency"`
	} `json:"accounts"`
}

type exportSaving struct {
	Name       string  `json:"name" db:"name"`
	Type       string  `json:"type" db:"type"`
	Target     float64 `json:"target_amount" db:"target_amount"`
	Collected  float64 `json:"collected_total" db:"collected_total"`
	Remarks    string  `json:"remarks" db:"remarks"`
	TargetDate string  `json:"target_date,omitempty" db:"target_date"`
}

type exportAllowance struct {
	Category string  `json:"category" db:"category"`
	Amount   float64 `json:"amount" db:"amount"`
	Rollover bool    `json:"rollover" db:"rollover"`
	// CreatedOn is when the limit began: unspent money carries over from that month on. Missing in older backups.
	CreatedOn string `json:"created_on,omitempty" db:"created_on"`
}

// exportDebt is a debt with what was owed in earlier months, which net worth is drawn from.
type exportDebt struct {
	Debt
	History []exportDebtBalance `json:"history,omitempty" db:"-"`
}

type exportDebtBalance struct {
	DebtID     string  `json:"-" db:"debt_id"`
	MonthStart string  `json:"month_start" db:"month_start"`
	Balance    float64 `json:"balance" db:"balance"`
}

type exportPlanned struct {
	Name       string  `json:"name" db:"name"`
	Category   string  `json:"category" db:"category"`
	Bucket     string  `json:"bucket" db:"bucket"`
	Amount     float64 `json:"amount" db:"amount"`
	MonthStart string  `json:"month_start" db:"month_start"`
	PaidBy     string  `json:"paid_by,omitempty" db:"paid_by"` // id of the entry in this backup
}

// backupDoc is the JSON backup format; RestoreBackupHandler reads the same shape.
type backupDoc struct {
	ExportedAt string `json:"exported_at"`
	// Calendar its months follow; left out for Nepali ones, as in older files.
	Calendar     string                `json:"calendar,omitempty"`
	Months       []exportMonth         `json:"months"`
	Transactions []TransactionResponse `json:"transactions"`
	// Loans are the lent and borrowed entries, apart because older versions refuse those kinds.
	Loans        []TransactionResponse `json:"loans"`
	Categories   []CategoryLook        `json:"categories"`
	Savings      []exportSaving        `json:"savings"`
	Recurring    []RecurringItem       `json:"recurring"`
	Allowances   []exportAllowance     `json:"allowances"`
	Tags         []TagEntry            `json:"tags"`
	Debts        []exportDebt          `json:"debts"`
	Planned      []exportPlanned       `json:"planned"`
	AccountPrefs []accountPref         `json:"account_prefs"`
	GoalPlaces   []exportPlace         `json:"goal_places"`
}

type exportPlace struct {
	Goal    string  `json:"goal" db:"goal"`
	Account string  `json:"account" db:"account"`
	Amount  float64 `json:"amount" db:"amount"` // NPR
}

// collectBackup gathers everything a user owns into the backup document.
func collectBackup(userID string) (backupDoc, error) {
	var months []exportMonth
	if err := db.DB.Select(&months, `
		SELECT id, name, TO_CHAR(start_date, 'YYYY-MM-DD') AS start_date, TO_CHAR(end_date, 'YYYY-MM-DD') AS end_date,
		       starting_balance - lent AS starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct, lent
		FROM budget_months WHERE user_id = $1 ORDER BY budget_months.start_date`, userID); err != nil {
		return backupDoc{}, err
	}
	for i := range months {
		m := &months[i]
		if err := db.DB.Select(&m.Incomes, `SELECT source, amount FROM month_incomes WHERE month_id = $1 ORDER BY source`, m.ID); err != nil {
			return backupDoc{}, err
		}
		if err := db.DB.Select(&m.Expenses, `SELECT category, bucket, amount FROM month_expenses WHERE month_id = $1 ORDER BY bucket, category`, m.ID); err != nil {
			return backupDoc{}, err
		}
		if err := db.DB.Select(&m.Accounts, `SELECT account, amount, currency FROM month_accounts WHERE month_id = $1 ORDER BY account`, m.ID); err != nil {
			return backupDoc{}, err
		}
	}

	var txns []TransactionResponse
	if err := db.DB.Select(&txns, `
		SELECT `+transactionColumns+`
		FROM transactions t LEFT JOIN categories c ON t.category_id = c.id
		WHERE t.user_id = $1 AND t.is_deleted = false ORDER BY t.transaction_date`, userID); err != nil {
		return backupDoc{}, err
	}
	var savings []exportSaving
	if err := db.DB.Select(&savings, `SELECT name, type, target_amount, collected_total, remarks, COALESCE(TO_CHAR(target_date, 'YYYY-MM-DD'), '') AS target_date FROM savings_plans WHERE user_id = $1 ORDER BY name`, userID); err != nil {
		return backupDoc{}, err
	}
	var recurring []RecurringItem
	if err := db.DB.Select(&recurring, `SELECT `+recurringColumns+` FROM recurring_items WHERE user_id = $1 ORDER BY kind, name`, userID); err != nil {
		return backupDoc{}, err
	}
	var allowances []exportAllowance
	if err := db.DB.Select(&allowances, `SELECT category, amount, rollover, TO_CHAR(created_at, 'YYYY-MM-DD') AS created_on FROM category_allowances WHERE user_id = $1 ORDER BY category`, userID); err != nil {
		return backupDoc{}, err
	}

	var tags []TagEntry
	if err := db.DB.Select(&tags, `SELECT id, tag, amount, category, note, TO_CHAR(spent_on, 'YYYY-MM-DD') AS spent_on FROM spend_tags WHERE user_id = $1 ORDER BY spent_on`, userID); err != nil {
		return backupDoc{}, err
	}
	var debts []exportDebt
	if err := db.DB.Select(&debts, `SELECT id, name, balance, apr, min_payment FROM debts WHERE user_id = $1 ORDER BY name`, userID); err != nil {
		return backupDoc{}, err
	}
	var balances []exportDebtBalance
	if err := db.DB.Select(&balances, `SELECT b.debt_id, TO_CHAR(b.month_start, 'YYYY-MM-DD') AS month_start, b.balance
		FROM debt_balances b JOIN debts d ON d.id = b.debt_id WHERE d.user_id = $1 ORDER BY b.month_start`, userID); err != nil {
		return backupDoc{}, err
	}
	for i := range debts {
		for _, b := range balances {
			if b.DebtID == debts[i].ID {
				debts[i].History = append(debts[i].History, b)
			}
		}
	}

	planned := []exportPlanned{}
	if err := db.DB.Select(&planned, `SELECT p.name, p.category, p.bucket, p.amount, TO_CHAR(p.month_start, 'YYYY-MM-DD') AS month_start, COALESCE(t.id::text, '') AS paid_by
		FROM planned_costs p LEFT JOIN transactions t ON t.id = p.entry_id AND t.is_deleted = false WHERE p.user_id = $1 ORDER BY p.month_start, p.created_at`, userID); err != nil {
		return backupDoc{}, err
	}
	prefs, err := accountPrefs(db.DB, userID)
	if err != nil {
		return backupDoc{}, err
	}
	looks, err := categoryLooks(userID)
	if err != nil {
		return backupDoc{}, err
	}

	cal, err := budgetCalendar(db.DB, userID)
	if err != nil {
		return backupDoc{}, err
	}
	calendar := ""
	if cal != bs.Nepali {
		calendar = cal.String()
	}
	places := []exportPlace{}
	if err := db.DB.Select(&places, `SELECT goal, account, amount FROM goal_places WHERE user_id = $1 ORDER BY goal, account`, userID); err != nil {
		return backupDoc{}, err
	}
	entries, loans := []TransactionResponse{}, []TransactionResponse{}
	for _, t := range txns {
		if t.Kind == "lent" || t.Kind == "borrowed" {
			loans = append(loans, t)
		} else {
			entries = append(entries, t)
		}
	}

	// Empty lists export as [] rather than null.
	if months == nil {
		months = []exportMonth{}
	}
	if savings == nil {
		savings = []exportSaving{}
	}
	if recurring == nil {
		recurring = []RecurringItem{}
	}
	if allowances == nil {
		allowances = []exportAllowance{}
	}
	if tags == nil {
		tags = []TagEntry{}
	}
	if debts == nil {
		debts = []exportDebt{}
	}

	return backupDoc{
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Calendar:   calendar,
		Months:     months, Transactions: entries, Loans: loans, Categories: looks, Savings: savings,
		Recurring: recurring, Allowances: allowances, Tags: tags, Debts: debts, Planned: planned, AccountPrefs: prefs, GoalPlaces: places,
	}, nil
}

// ExportHandler streams everything the user owns as one JSON backup or a flat CSV ledger.
func ExportHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	format := c.QueryParam("format")
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "csv" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "format must be json or csv"})
	}

	doc, err := collectBackup(userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	months, txns, tags := doc.Months, append(doc.Transactions, doc.Loans...), doc.Tags

	stamp := time.Now().Format("2006-01-02")
	c.Response().Header().Set("Cache-Control", "no-store")

	if format == "json" {
		c.Response().Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="masanta-backup-%s.json"`, stamp))
		return c.JSON(http.StatusOK, doc)
	}

	c.Response().Header().Set(echo.HeaderContentType, "text/csv; charset=utf-8")
	c.Response().Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="masanta-ledger-%s.csv"`, stamp))
	c.Response().WriteHeader(http.StatusOK)
	w := csv.NewWriter(c.Response())
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	_ = w.Write([]string{"kind", "period", "date", "name", "bucket", "amount"})
	for _, m := range months {
		for _, in := range m.Incomes {
			_ = w.Write([]string{"income", m.Name, m.StartDate, in.Source, "", f(in.Amount)})
		}
		for _, e := range m.Expenses {
			_ = w.Write([]string{"expense", m.Name, m.StartDate, e.Category, e.Bucket, f(e.Amount)})
		}
		for _, a := range m.Accounts {
			_ = w.Write([]string{"account", m.Name, m.StartDate, a.Account + " (" + normaliseCurrency(a.Currency) + ")", "", f(a.Amount)})
		}
	}
	for _, t := range tags {
		_ = w.Write([]string{"tag", "", t.Date, t.Tag + " " + t.Note, t.Category, f(t.Amount)})
	}
	for _, t := range txns {
		_ = w.Write([]string{t.Kind + " entry", "", t.Date, t.Description, t.CategoryName, f(t.Amount)})
	}
	w.Flush()
	return w.Error()
}
