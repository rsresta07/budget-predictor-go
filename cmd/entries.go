package cmd

import (
	"errors"
	"masanta-api/db"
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
	Kind      string  `json:"kind" db:"kind"` // expense, income, transfer, lent or borrowed
	Category  string  `json:"category" db:"category"`
	Name      string  `json:"name" db:"name"`     // for a loan, the other person
	Amount    float64 `json:"amount" db:"amount"` // NPR; for a transfer, in the sending account's currency
	Date      string  `json:"date" db:"date"`
	Account   string  `json:"account" db:"account"`
	ToAccount string  `json:"to_account" db:"to_account"`
	Bucket    string  `json:"bucket" db:"bucket"`
	Note      string  `json:"note" db:"note"`
	// Goal paid for this entry, or received it when it is income or borrowed.
	Goal string `json:"goal" db:"goal"`
}

// keptIn is the account that holds the goal money of a savings entry: usually the one it was paid from.
func (e Entry) keptIn() string {
	if e.Kind == "expense" && e.Bucket == futureBucketName && e.ToAccount != "" {
		return e.ToAccount
	}
	return e.Account
}

func (e Entry) isLoan() bool { return e.Kind == "lent" || e.Kind == "borrowed" }

// entryError is a problem the person can fix, as opposed to a server fault.
type entryError string

func (e entryError) Error() string { return string(e) }

const maxEntryAmount = 1e9

func (e *Entry) normalise() error {
	e.Kind = strings.ToLower(strings.TrimSpace(e.Kind))
	e.Category, e.Name = trimLabel(e.Category), trimLabel(e.Name)
	e.Account, e.ToAccount = trimLabel(e.Account), trimLabel(e.ToAccount)
	e.Note, e.Goal = strings.TrimSpace(e.Note), trimLabel(e.Goal)
	if len(e.Note) > 2000 {
		return entryError("The note is too long.")
	}
	refund := (e.Kind == "expense" || e.isLoan()) && e.Amount < 0 // money back lowers the category, or the loan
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
		if e.Bucket == futureBucketName {
			e.Goal = "" // the category is the goal
		}
		if e.Bucket != futureBucketName || strings.EqualFold(e.Account, e.ToAccount) {
			e.ToAccount = "" // only goal money can be kept in another account
		}
	case "income":
		e.Bucket, e.ToAccount = "", ""
	case "transfer":
		if e.Account == "" || e.ToAccount == "" || strings.EqualFold(e.Account, e.ToAccount) {
			return entryError("Pick two different accounts to move money between.")
		}
		e.Category, e.Bucket, e.Goal = "", "", ""
		if e.Name == "" {
			e.Name = "Transfer"
		}
		return nil
	case "lent", "borrowed":
		if e.Name == "" {
			return entryError(map[string]string{"lent": "Enter who you lent it to.", "borrowed": "Enter who you borrowed it from."}[e.Kind])
		}
		e.Category, e.Bucket, e.ToAccount = "", "", ""
		return nil
	default:
		return entryError("Choose spending, income, a loan or transfer.")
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
		if sign > 0 && e.Amount < 0 && e.Bucket != futureBucketName && math.Abs(applied-change) >= 0.005 {
			return entryError("You can't get back more than you spent on " + e.Category + " that month. Record it as income instead.")
		}
		cash = -applied
		if e.Bucket == futureBucketName {
			if sign > 0 && e.ToAccount != "" {
				if err := checkKeptIn(tx, userID, m.ID, e); err != nil {
					return err
				}
			}
			if err := shiftGoal(tx, userID, e.Category, m.Start, applied, "deposit", e.keptIn(), belowZero); err != nil {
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

	if e.isLoan() {
		cash = -change
		if e.Kind == "borrowed" {
			cash = change
		}
		if _, err := tx.Exec(`UPDATE budget_months SET lent = lent - $2::numeric WHERE id = $1`, m.ID, cash); err != nil {
			return err
		}
	}
	if e.Goal != "" {
		// The goal takes the difference instead of the month's cash; its share of the account changes with it.
		if err := applyToGoal(tx, userID, m.ID, m.Start, e, cash, sign > 0); err != nil {
			return err
		}
		cash = 0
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
	case e.Goal != "":
		return nil
	case e.Kind == "transfer":
		from, err := accountCurrency(tx, m.ID, e.Account)
		if err != nil {
			return err
		}
		if err := move(e.Account, -change, from); err != nil {
			return err
		}
		return move(e.ToAccount, change, from)
	case e.Account != "" && (e.Kind == "income" || e.Kind == "borrowed"):
		return move(e.Account, change, baseCurrency)
	case e.Account != "":
		return move(e.Account, -change, baseCurrency)
	}
	return nil
}

// checkKeptIn refuses goal money kept in an account that is not there, or for a goal that is not there: nothing
// would remember where that money is.
func checkKeptIn(tx *sqlx.Tx, userID, monthID string, e Entry) error {
	var known struct {
		Goal    bool `db:"goal"`
		Account bool `db:"account"`
	}
	if err := tx.Get(&known, `SELECT EXISTS (SELECT 1 FROM savings_plans WHERE user_id = $1 AND LOWER(name) = LOWER($2)) AS goal,
		EXISTS (SELECT 1 FROM month_accounts WHERE month_id = $3 AND LOWER(account) = LOWER($4)) AS account`, userID, e.Category, monthID, e.ToAccount); err != nil {
		return err
	}
	if !known.Goal {
		return entryError("Choose a goal to keep the money in another account.")
	}
	if !known.Account {
		return entryError("There is no account called " + e.ToAccount + " in that month.")
	}
	return nil
}

// belowZero lets a goal pass below zero until settleGoal looks at the end result.
var belowZero = math.Inf(-1)

// settleGoals checks the goals that entries touched, once all of them are applied.
func settleGoals(tx *sqlx.Tx, userID string, entries ...Entry) error {
	for _, e := range entries {
		goal := e.Goal
		if e.Kind == "expense" && e.Bucket == futureBucketName {
			goal = e.Category
		}
		if goal == "" {
			continue
		}
		if err := settleGoal(tx, userID, goal, e.keptIn()); err != nil {
			return err
		}
	}
	return nil
}

// sameMoney reports whether only the title or note differ, so no total has to move. An entry whose goal or
// account is gone can then still be corrected.
func sameMoney(a, b Entry) bool {
	a.Name, a.Note, b.Name, b.Note = "", "", "", ""
	return a == b
}

func applyToGoal(tx *sqlx.Tx, userID, monthID string, start time.Time, e Entry, cash float64, adding bool) error {
	var known bool
	if err := tx.Get(&known, `SELECT EXISTS (SELECT 1 FROM savings_plans WHERE user_id = $1 AND LOWER(name) = LOWER($2))`, userID, e.Goal); err != nil {
		return err
	}
	if adding && !known {
		return entryError("That goal no longer exists. Choose another one, or No goal.")
	}
	if _, err := shiftRow(tx, "month_expenses", "category", monthID, e.Goal, futureBucketName, cash); err != nil {
		return err
	}
	return shiftGoal(tx, userID, e.Goal, start, cash, "entry", e.Account, belowZero)
}

// Loan is what is still open with one person.
type Loan struct {
	Kind   string  `json:"kind" db:"kind"` // lent or borrowed
	Person string  `json:"person" db:"person"`
	Amount float64 `json:"amount" db:"amount"`
	Since  string  `json:"since" db:"since"`
}

// GetLoansHandler lists everyone with an open loan, largest first.
func GetLoansHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	out := []Loan{}
	if err := db.DB.Select(&out, `SELECT kind, MIN(description) AS person, SUM(amount) AS amount, TO_CHAR(MIN(transaction_date), 'YYYY-MM-DD') AS since
		FROM transactions WHERE user_id = $1 AND is_deleted = false AND linked AND kind IN ('lent', 'borrowed')
		GROUP BY kind, LOWER(description) HAVING SUM(amount) >= 0.005 ORDER BY SUM(amount) DESC`, userID); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, out)
}

// checkLoan refuses a change after which someone gave back more than they got.
func checkLoan(tx *sqlx.Tx, userID string, e Entry) error {
	if !e.isLoan() {
		return nil
	}
	var open float64
	if err := tx.Get(&open, `SELECT COALESCE(SUM(amount), 0) FROM transactions
		WHERE user_id = $1 AND is_deleted = false AND linked AND kind = $2 AND LOWER(description) = LOWER($3)`, userID, e.Kind, e.Name); err != nil {
		return err
	}
	if open >= -0.004 {
		return nil
	}
	if e.Kind == "lent" {
		return entryError(e.Name + " would have given back more than you lent.")
	}
	return entryError("You would have paid " + e.Name + " back more than you borrowed.")
}

// shiftRow changes one line of a month and returns the change really made: a line that was lowered by
// hand can hold less than the entry being removed. Only a savings line goes below zero: more came out of
// the goal than went in.
func shiftRow(tx *sqlx.Tx, table, label, monthID, name, bucket string, change float64) (float64, error) {
	savings := bucket == futureBucketName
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
		if math.Abs(change) < 0.005 || (change < 0 && !savings) {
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
	next := row.Amount + change
	if !savings {
		next = math.Max(0, next)
	}
	if math.Abs(next) < 0.005 {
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
	if err := settleGoals(tx, userID, e); err != nil {
		return "", err
	}
	cat, err := categoryID(tx, userID, e.Category, e.Bucket)
	if err != nil {
		return "", err
	}
	var id string
	err = tx.Get(&id, `INSERT INTO transactions (user_id, category_id, amount, description, transaction_date, kind, account, to_account, note, bucket, goal, linked, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, true, clock_timestamp()) RETURNING id`,
		userID, cat, e.Amount, e.Name, e.Date, e.Kind, e.Account, e.ToAccount, e.Note, e.Bucket, e.Goal)
	if err != nil {
		return "", err
	}
	return id, checkLoan(tx, userID, e)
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
		TO_CHAR(t.transaction_date, 'YYYY-MM-DD') AS date, t.account, t.to_account, t.bucket, t.note, t.goal, t.linked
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
	tx, _, err := beginBudget(userID)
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
	if old.Linked && sameMoney(old.Entry, e) {
		// The month was changed here, so a later Cashew import must leave it alone.
		if _, err := tx.Exec(`UPDATE budget_months SET source = '' WHERE user_id = $1 AND $2::date BETWEEN start_date AND end_date`, userID, e.Date); err != nil {
			return fail(c, err)
		}
	} else if old.Linked {
		if err := applyEntry(tx, userID, actorOf(c, userID), old.Entry, -1, rates); err != nil {
			return entryFail(c, err)
		}
		if err := applyEntry(tx, userID, actorOf(c, userID), e, 1, rates); err != nil {
			return entryFail(c, err)
		}
		if err := settleGoals(tx, userID, old.Entry, e); err != nil {
			return entryFail(c, err)
		}
	}
	cat, err := categoryID(tx, userID, e.Category, e.Bucket)
	if err != nil {
		return fail(c, err)
	}
	if _, err := tx.Exec(`UPDATE transactions SET category_id = $3, amount = $4, description = $5, transaction_date = $6, kind = $7,
		account = $8, to_account = $9, note = $10, bucket = $11, goal = $12 WHERE id::text = $1 AND user_id = $2`,
		c.Param("id"), userID, cat, e.Amount, e.Name, e.Date, e.Kind, e.Account, e.ToAccount, e.Note, e.Bucket, e.Goal); err != nil {
		return fail(c, err)
	}
	for _, x := range []Entry{old.Entry, e} {
		if err := checkLoan(tx, userID, x); err != nil {
			return entryFail(c, err)
		}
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
	tx, _, err := beginBudget(userID)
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
		if err := settleGoals(tx, userID, old.Entry); err != nil {
			return entryFail(c, err)
		}
	}
	if _, err := tx.Exec(`UPDATE transactions SET is_deleted = true WHERE id::text = $1 AND user_id = $2`, c.Param("id"), userID); err != nil {
		return fail(c, err)
	}
	if err := checkLoan(tx, userID, old.Entry); err != nil {
		return entryFail(c, err)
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
