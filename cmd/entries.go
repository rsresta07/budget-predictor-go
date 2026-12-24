package cmd

import (
	"budget-predictor/db"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
)

// Entry is one thing that happened to the money. The month sheet, the account balances and the savings
// goals all follow from it, so they are only ever changed together, here.
type Entry struct {
	Kind      string  `json:"kind" db:"kind"` // expense, income or transfer
	Category  string  `json:"category" db:"category"`
	Name      string  `json:"name" db:"name"`
	Amount    float64 `json:"amount" db:"amount"` // NPR; for a transfer, in the sending account's currency
	Date      string  `json:"date" db:"date"`
	Account   string  `json:"account" db:"account"`
	ToAccount string  `json:"to_account" db:"to_account"`
	Bucket    string  `json:"bucket" db:"bucket"`
	Note      string  `json:"note" db:"note"`
}

// entryError is a problem the person can fix, as opposed to a server fault.
type entryError string

func (e entryError) Error() string { return string(e) }

const maxEntryAmount = 1e9

func (e *Entry) normalise() error {
	e.Kind = strings.ToLower(strings.TrimSpace(e.Kind))
	e.Category, e.Name = trimLabel(e.Category), trimLabel(e.Name)
	e.Account, e.ToAccount = trimLabel(e.Account), trimLabel(e.ToAccount)
	e.Note = strings.TrimSpace(e.Note)
	if len(e.Note) > 2000 {
		return entryError("The note is too long.")
	}
	refund := e.Kind == "expense" && e.Amount < 0 // money back lowers the category
	if !(e.Amount > 0 || refund) || math.Abs(e.Amount) > maxEntryAmount {
		return entryError("Enter an amount greater than 0.")
	}
	e.Amount = math.Round(e.Amount*100) / 100
	if !validDate(e.Date) {
		return entryError("Pick a valid date.")
	}
	switch e.Kind {
	case "expense":
		if !validBucket(e.Bucket) {
			return entryError("Choose needs, wants or savings.")
		}
		e.ToAccount = ""
	case "income":
		e.Bucket, e.ToAccount = "", ""
	case "transfer":
		if e.Account == "" || e.ToAccount == "" || strings.EqualFold(e.Account, e.ToAccount) {
			return entryError("Pick two different accounts to move money between.")
		}
		e.Category, e.Bucket = "", ""
		if e.Name == "" {
			e.Name = "Transfer"
		}
		return nil
	default:
		return entryError("Choose spending, income or transfer.")
	}
	if e.Category == "" {
		return entryError("Choose a category.")
	}
	if e.Name == "" {
		e.Name = e.Category
	}
	return nil
}

// applyEntry adds the entry to its month (sign 1) or takes it out again (sign -1).
func applyEntry(tx *sqlx.Tx, userID, actorID string, e Entry, sign float64, rates map[string]float64) error {
	var m struct {
		ID     string    `db:"id"`
		Start  time.Time `db:"start_date"`
		Income float64   `db:"total_net_income"`
	}
	err := tx.Get(&m, `SELECT id, start_date, total_net_income FROM budget_months
		WHERE user_id = $1 AND $2::date BETWEEN start_date AND end_date FOR UPDATE`, userID, e.Date)
	if errors.Is(err, errNoRows) {
		return entryError("There is no month for that date yet. Add the month first, under Budget.")
	}
	if err != nil {
		return err
	}

	// cash is how much the money left in the month changes.
	var cash float64
	change := sign * e.Amount
	switch e.Kind {
	case "expense":
		applied, err := shiftRow(tx, "month_expenses", "category", m.ID, e.Category, e.Bucket, change)
		if err != nil {
			return err
		}
		if sign > 0 && e.Amount < 0 && math.Abs(applied-change) >= 0.005 {
			return entryError("You can't get back more than you spent on " + e.Category + " that month. Record it as income instead.")
		}
		cash = -applied
		if e.Bucket == futureBucketName {
			if err := moveGoal(tx, userID, e.Category, m.Start, applied, "deposit"); err != nil {
				return err
			}
		}
		if math.Abs(applied) >= 0.005 {
			if _, err := tx.Exec(`INSERT INTO entry_log (owner_id, actor_id, month_id, category, bucket, delta) VALUES ($1, $2, $3, $4, $5, $6)`,
				userID, actorID, m.ID, e.Category, e.Bucket, applied); err != nil {
				return err
			}
		}
	case "income":
		// Income typed as one total has no sources; give it one so the total stays the sum of its parts.
		if m.Income > 0 {
			if _, err := tx.Exec(`INSERT INTO month_incomes (month_id, source, amount)
				SELECT $1::uuid, 'Other income', $2::numeric WHERE NOT EXISTS (SELECT 1 FROM month_incomes WHERE month_id = $1::uuid)`, m.ID, m.Income); err != nil {
				return err
			}
		}
		applied, err := shiftRow(tx, "month_incomes", "source", m.ID, e.Category, "", change)
		if err != nil {
			return err
		}
		cash = applied
		if _, err := tx.Exec(`UPDATE budget_months SET total_net_income = GREATEST(0, total_net_income + $2::numeric) WHERE id = $1`, m.ID, applied); err != nil {
			return err
		}
	}

	// Later months started from what this one left, so they move by the same amount.
	if _, err := tx.Exec(`UPDATE budget_months SET source = '',
		starting_balance = starting_balance + CASE WHEN start_date > $2 THEN $3::numeric ELSE 0 END
		WHERE user_id = $1 AND start_date >= $2`, userID, m.Start, cash); err != nil {
		return err
	}
	move := func(account string, amount float64, currency string) error {
		return shiftAccounts(tx, userID, m.ID, m.Start, account, amount, currency, sign > 0, rates)
	}
	switch {
	case e.Kind == "transfer":
		from, err := accountCurrency(tx, m.ID, e.Account)
		if err != nil {
			return err
		}
		if err := move(e.Account, -change, from); err != nil {
			return err
		}
		return move(e.ToAccount, change, from)
	case e.Account != "" && e.Kind == "income":
		return move(e.Account, change, baseCurrency)
	case e.Account != "":
		return move(e.Account, -change, baseCurrency)
	}
	return nil
}

// shiftRow changes one line of a month and returns the change really made: a line that was lowered by
// hand can hold less than the entry being removed, and never goes below zero.
func shiftRow(tx *sqlx.Tx, table, label, monthID, name, bucket string, change float64) (float64, error) {
	where, args := `month_id = $1 AND LOWER(`+label+`) = LOWER($2)`, []interface{}{monthID, name}
	if table == "month_expenses" {
		where, args = where+` AND bucket = $3`, append(args, bucket)
	}
	var row struct {
		ID     string  `db:"id"`
		Amount float64 `db:"amount"`
	}
	err := tx.Get(&row, `SELECT id, amount FROM `+table+` WHERE `+where+` LIMIT 1`, args...)
	if errors.Is(err, errNoRows) {
		if change <= 0 {
			return 0, nil
		}
		if table == "month_expenses" {
			_, err = tx.Exec(`INSERT INTO month_expenses (month_id, category, bucket, amount) VALUES ($1, $2, $3, $4)`, monthID, name, bucket, change)
		} else {
			_, err = tx.Exec(`INSERT INTO month_incomes (month_id, source, amount) VALUES ($1, $2, $3)`, monthID, name, change)
		}
		return change, err
	}
	if err != nil {
		return 0, err
	}
	next := math.Max(0, row.Amount+change)
	if next < 0.005 {
		_, err = tx.Exec(`DELETE FROM `+table+` WHERE id = $1`, row.ID)
	} else {
		_, err = tx.Exec(`UPDATE `+table+` SET amount = $2 WHERE id = $1`, row.ID, next)
	}
	return next - row.Amount, err
}

func accountCurrency(tx *sqlx.Tx, monthID, account string) (string, error) {
	var cur string
	err := tx.Get(&cur, `SELECT currency FROM month_accounts WHERE month_id = $1 AND LOWER(account) = LOWER($2)`, monthID, account)
	if errors.Is(err, errNoRows) {
		return baseCurrency, nil
	}
	return normaliseCurrency(cur), err
}

// shiftAccounts moves an account's balance in the entry's month and every later one. amount is in currency.
func shiftAccounts(tx *sqlx.Tx, userID, monthID string, start time.Time, account string, amount float64, currency string, mustExist bool, rates map[string]float64) error {
	var rows []struct {
		ID       string `db:"id"`
		MonthID  string `db:"month_id"`
		Currency string `db:"currency"`
	}
	if err := tx.Select(&rows, `SELECT a.id, a.month_id, a.currency FROM month_accounts a JOIN budget_months m ON m.id = a.month_id
		WHERE m.user_id = $1 AND m.start_date >= $2 AND LOWER(a.account) = LOWER($3)`, userID, start, account); err != nil {
		return err
	}
	found := false
	for _, r := range rows {
		found = found || r.MonthID == monthID
		npr, ok := toNPR(amount, currency, rates)
		one, ok2 := toNPR(1, r.Currency, rates)
		if !ok || !ok2 || one <= 0 {
			return entryError("There is no exchange rate for " + account + " yet. Refresh the rates in Settings.")
		}
		if _, err := tx.Exec(`UPDATE month_accounts SET amount = amount + $2::numeric WHERE id = $1`, r.ID, math.Round(npr/one*100)/100); err != nil {
			return err
		}
	}
	if !found && mustExist {
		return entryError("There is no account called " + account + " in that month.")
	}
	return nil
}

// categoryID finds or creates the category an entry is filed under.
func categoryID(tx *sqlx.Tx, userID, name, bucket string) (interface{}, error) {
	if name == "" {
		return nil, nil
	}
	var id string
	err := tx.Get(&id, `SELECT id FROM categories WHERE user_id = $1 AND LOWER(name) = LOWER($2) ORDER BY created_at LIMIT 1`, userID, name)
	if errors.Is(err, errNoRows) {
		err = tx.Get(&id, `INSERT INTO categories (name, user_id, is_default, bucket) VALUES ($1, $2, false, $3) RETURNING id`, name, userID, bucket)
	}
	return id, err
}

func entryRates() (map[string]float64, error) {
	t, _, err := loadRates()
	if err != nil {
		return nil, err
	}
	return t.Rates, nil
}

func actorOf(c echo.Context, userID string) string {
	if a, _ := c.Get("actor_id").(string); a != "" {
		return a
	}
	return userID
}

func entryFail(c echo.Context, err error) error {
	var e entryError
	if errors.As(err, &e) {
		return bad(c, e.Error())
	}
	return fail(c, err)
}

// saveEntry counts the entry in its month and stores it.
func saveEntry(tx *sqlx.Tx, userID, actorID string, e Entry, rates map[string]float64) (string, error) {
	if err := applyEntry(tx, userID, actorID, e, 1, rates); err != nil {
		return "", err
	}
	cat, err := categoryID(tx, userID, e.Category, e.Bucket)
	if err != nil {
		return "", err
	}
	var id string
	err = tx.Get(&id, `INSERT INTO transactions (user_id, category_id, amount, description, transaction_date, kind, account, to_account, note, bucket, linked, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, true, clock_timestamp()) RETURNING id`,
		userID, cat, e.Amount, e.Name, e.Date, e.Kind, e.Account, e.ToAccount, e.Note, e.Bucket)
	return id, err
}

// CreateEntriesHandler saves one or more entries, all or none (a split receipt is several).
func CreateEntriesHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req struct {
		Entries []Entry `json:"entries"`
	}
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	if len(req.Entries) == 0 || len(req.Entries) > 50 {
		return bad(c, "Send between 1 and 50 entries.")
	}
	for i := range req.Entries {
		if err := req.Entries[i].normalise(); err != nil {
			return entryFail(c, err)
		}
	}
	if err := EnsureCurrentMonths(userID, time.Now()); err != nil {
		return fail(c, err)
	}
	rates, err := entryRates()
	if err != nil {
		return fail(c, err)
	}
	tx, err := db.DB.Beginx()
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	ids := []string{}
	for _, e := range req.Entries {
		id, err := saveEntry(tx, userID, actorOf(c, userID), e, rates)
		if err != nil {
			return entryFail(c, err)
		}
		ids = append(ids, id)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusCreated, map[string]interface{}{"ids": ids})
}

type storedEntry struct {
	Entry
	Linked bool `db:"linked"`
}

func lockEntry(tx *sqlx.Tx, userID, id string) (storedEntry, error) {
	var s storedEntry
	err := tx.Get(&s, `SELECT t.kind, COALESCE(c.name, '') AS category, t.description AS name, t.amount,
		TO_CHAR(t.transaction_date, 'YYYY-MM-DD') AS date, t.account, t.to_account, t.bucket, t.note, t.linked
		FROM transactions t LEFT JOIN categories c ON c.id = t.category_id
		WHERE t.id::text = $1 AND t.user_id = $2 AND t.is_deleted = false FOR UPDATE OF t`, id, userID)
	return s, err
}

// UpdateEntryHandler takes the old version out of its month and puts the new one in.
func UpdateEntryHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var e Entry
	if err := c.Bind(&e); err != nil {
		return bad(c, "invalid request")
	}
	if err := e.normalise(); err != nil {
		return entryFail(c, err)
	}
	rates, err := entryRates()
	if err != nil {
		return fail(c, err)
	}
	tx, err := db.DB.Beginx()
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	old, err := lockEntry(tx, userID, c.Param("id"))
	if errors.Is(err, errNoRows) {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "That entry no longer exists."})
	}
	if err != nil {
		return fail(c, err)
	}
	// An entry that was never counted in its month (a bank statement row) stays that way.
	if old.Linked {
		if err := applyEntry(tx, userID, actorOf(c, userID), old.Entry, -1, rates); err != nil {
			return entryFail(c, err)
		}
		if err := applyEntry(tx, userID, actorOf(c, userID), e, 1, rates); err != nil {
			return entryFail(c, err)
		}
	}
	cat, err := categoryID(tx, userID, e.Category, e.Bucket)
	if err != nil {
		return fail(c, err)
	}
	if _, err := tx.Exec(`UPDATE transactions SET category_id = $3, amount = $4, description = $5, transaction_date = $6, kind = $7,
		account = $8, to_account = $9, note = $10, bucket = $11 WHERE id::text = $1 AND user_id = $2`,
		c.Param("id"), userID, cat, e.Amount, e.Name, e.Date, e.Kind, e.Account, e.ToAccount, e.Note, e.Bucket); err != nil {
		return fail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "updated"})
}

// DeleteTransactionHandler removes an entry and, when it was counted, takes it out of its month.
func DeleteTransactionHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	rates, err := entryRates()
	if err != nil {
		return fail(c, err)
	}
	tx, err := db.DB.Beginx()
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	old, err := lockEntry(tx, userID, c.Param("id"))
	if errors.Is(err, errNoRows) {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "Transaction not found"})
	}
	if err != nil {
		return fail(c, err)
	}
	if old.Linked {
		if err := applyEntry(tx, userID, actorOf(c, userID), old.Entry, -1, rates); err != nil {
			return entryFail(c, err)
		}
	}
	if _, err := tx.Exec(`UPDATE transactions SET is_deleted = true WHERE id::text = $1 AND user_id = $2`, c.Param("id"), userID); err != nil {
		return fail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "Transaction deleted successfully"})
}

// CategoryLook is how a category is drawn, and which bucket its entries normally go in.
type CategoryLook struct {
	ID     string `json:"id" db:"id"`
	Name   string `json:"name" db:"name"`
	Icon   string `json:"icon" db:"icon"`   // an emoji, or empty
	Color  string `json:"color" db:"color"` // #rrggbb, or empty
	Bucket string `json:"bucket" db:"bucket"`
	Uses   int    `json:"uses" db:"uses"` // entries in the last 90 days, for ordering pickers
}

func categoryLooks(userID string) ([]CategoryLook, error) {
	out := []CategoryLook{}
	err := db.DB.Select(&out, `SELECT c.id, c.name, c.icon, c.color, c.bucket, COUNT(t.id) AS uses
		FROM categories c LEFT JOIN transactions t ON t.category_id = c.id AND t.is_deleted = false AND t.transaction_date > CURRENT_DATE - 90
		WHERE c.user_id = $1 GROUP BY c.id ORDER BY uses DESC, c.name`, userID)
	return out, err
}
