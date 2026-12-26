package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"masanta-api/bs"
	"masanta-api/db"

	"github.com/labstack/echo/v4"
)

// budget is one made-up person with a month, two accounts and an empty goal.
type budget struct {
	t    *testing.T
	user string
	day  string
}

// Needs a throwaway database: TEST_DATABASE_URL=postgres://... go test ./cmd
func newBudget(t *testing.T) budget {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	if db.DB == nil {
		db.InitDB(url)
	}
	b := budget{t: t, day: time.Now().Format(dateLayout)}
	b.get(&b.user, `INSERT INTO users (email, password_hash) VALUES (uuid_generate_v4()::text || '@example.com', '') RETURNING id`)
	start, end := bs.Containing(bs.Nepali, time.Now()).Range()
	var month string
	b.get(&month, `INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance) VALUES ($1, $2, $3, $4, 1200) RETURNING id`,
		b.user, bs.Containing(bs.Nepali, time.Now()).Label(), start.Format(dateLayout), end.Format(dateLayout))
	db.DB.MustExec(`INSERT INTO month_accounts (month_id, account, amount) VALUES ($1, 'Bank', 1000), ($1, 'Cash', 200)`, month)
	db.DB.MustExec(`INSERT INTO savings_plans (user_id, name, target_amount) VALUES ($1, 'Laptop', 5000)`, b.user)
	return b
}

func (b budget) get(out interface{}, q string, args ...interface{}) {
	b.t.Helper()
	if err := db.DB.Get(out, q, args...); err != nil {
		b.t.Fatal(err)
	}
}

func (b budget) call(h echo.HandlerFunc, id string, body interface{}) *httptest.ResponseRecorder {
	b.t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.Set("user_id", b.user)
	c.SetParamNames("id")
	c.SetParamValues(id)
	if err := h(c); err != nil {
		b.t.Fatal(err)
	}
	return rec
}

func (b budget) add(e Entry) string {
	b.t.Helper()
	rec := b.call(CreateEntriesHandler, "", map[string]interface{}{"entries": []Entry{e}})
	var out struct {
		IDs []string `json:"ids"`
	}
	if _ = json.Unmarshal(rec.Body.Bytes(), &out); len(out.IDs) != 1 {
		b.t.Fatalf("add: %s", rec.Body)
	}
	return out.IDs[0]
}

type held struct {
	Goal   float64 `db:"goal"`
	Places float64 `db:"places"`
	Bank   float64 `db:"bank"`
}

func (b budget) want(goal, places, bank float64) {
	b.t.Helper()
	var got held
	b.get(&got, `SELECT COALESCE((SELECT SUM(collected_total) FROM savings_plans WHERE user_id = $1), 0) AS goal,
		COALESCE((SELECT SUM(amount) FROM goal_places WHERE user_id = $1), 0) AS places,
		(SELECT a.amount FROM month_accounts a JOIN budget_months m ON m.id = a.month_id WHERE m.user_id = $1 AND a.account = 'Bank') AS bank`, b.user)
	if got != (held{goal, places, bank}) {
		b.t.Fatalf("got %+v, want %+v", got, held{goal, places, bank})
	}
}

func TestSavingsEntryAfterItsMoneyWasUsed(t *testing.T) {
	b := newBudget(t)
	deposit := Entry{Kind: "expense", Category: "Laptop", Amount: 500, Date: b.day, Account: "Bank", Bucket: futureBucketName}
	id := b.add(deposit)
	b.want(500, 500, 500)
	b.add(Entry{Kind: "expense", Category: "Parts", Amount: 400, Date: b.day, Account: "Bank", Bucket: "Fun Bucket", Goal: "Laptop"})
	b.want(100, 100, 500)

	deposit.Note = "from salary"
	if rec := b.call(UpdateEntryHandler, id, deposit); rec.Code != http.StatusOK {
		t.Fatalf("note: %s", rec.Body)
	}
	b.want(100, 100, 500)
	deposit.Amount = 450
	if rec := b.call(UpdateEntryHandler, id, deposit); rec.Code != http.StatusOK {
		t.Fatalf("lower: %s", rec.Body)
	}
	b.want(50, 50, 550)
	deposit.Amount = 300
	if rec := b.call(UpdateEntryHandler, id, deposit); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "NPR 100.00 is missing") {
		t.Fatalf("too low: %d %s", rec.Code, rec.Body)
	}
	if rec := b.call(DeleteTransactionHandler, id, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	b.want(50, 50, 550) // a refused change leaves everything as it was
}

func TestEntryOfADeletedGoalCanBeRenamed(t *testing.T) {
	b := newBudget(t)
	b.add(Entry{Kind: "expense", Category: "Laptop", Amount: 500, Date: b.day, Account: "Bank", Bucket: futureBucketName})
	paid := Entry{Kind: "expense", Category: "Parts", Amount: 100, Date: b.day, Account: "Bank", Bucket: "Fun Bucket", Goal: "Laptop"}
	id := b.add(paid)
	db.DB.MustExec(`DELETE FROM savings_plans WHERE user_id = $1`, b.user)
	paid.Name = "Screen"
	if rec := b.call(UpdateEntryHandler, id, paid); rec.Code != http.StatusOK {
		t.Fatalf("rename: %s", rec.Body)
	}
	paid.Goal, paid.Amount = "", 120
	if rec := b.call(UpdateEntryHandler, id, paid); rec.Code != http.StatusOK {
		t.Fatalf("no goal: %s", rec.Body)
	}
}

func TestBackupKeepsLimitStartAndDebtHistory(t *testing.T) {
	b := newBudget(t)
	db.DB.MustExec(`INSERT INTO category_allowances (user_id, category, amount, rollover, created_at) VALUES ($1, 'Food', 1000, true, '2026-01-20')`, b.user)
	db.DB.MustExec(`WITH d AS (INSERT INTO debts (user_id, name, balance) VALUES ($1, 'Bike', 700) RETURNING id)
		INSERT INTO debt_balances SELECT id, v.day::date, v.owed FROM d, (VALUES ('2026-01-15', 900), ('2026-02-13', 700)) v(day, owed)`, b.user)
	doc, err := collectBackup(b.user)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(doc)
	doc = backupDoc{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	tx := db.DB.MustBegin()
	if _, err := restoreBackup(tx, b.user, doc, true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	again, err := collectBackup(b.user)
	if err != nil {
		t.Fatal(err)
	}
	if again.Allowances[0].CreatedOn != "2026-01-20" {
		t.Fatalf("limit starts %q", again.Allowances[0].CreatedOn)
	}
	if h := again.Debts[0].History; len(h) != 2 || h[0].Balance != 900 || h[0].MonthStart != "2026-01-15" {
		t.Fatalf("history %+v", h)
	}
}

// An English month in a Nepali budget is a mistake, but its totals belong to its own dates.
func TestEnglishMonthsAreNotRenamed(t *testing.T) {
	b := newBudget(t)
	db.DB.MustExec(`INSERT INTO budget_months (user_id, name, start_date, end_date) VALUES ($1, 'June 2026', '2026-06-01', '2026-06-30'), ($1, 'Asaar 2080', '2023-06-15', '2023-07-14')`, b.user)
	if _, err := EnsureCurrentMonths(b.user, time.Now()); err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := db.DB.Select(&names, `SELECT name || ' ' || start_date::text FROM budget_months WHERE user_id = $1 AND start_date < '2026-06-02' ORDER BY start_date`, b.user); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Ashadh 2080 2023-06-16", "June 2026 2026-06-01"}; !slices.Equal(names, want) {
		t.Fatalf("got %q, want %q", names, want)
	}
}

// places lists where the goal's money is, like "Cash 500".
func (b budget) places() string {
	b.t.Helper()
	var out []string
	if err := db.DB.Select(&out, `SELECT account || ' ' || ROUND(amount)::text FROM goal_places WHERE user_id = $1 ORDER BY account`, b.user); err != nil {
		b.t.Fatal(err)
	}
	return strings.Join(out, ", ")
}

func (b budget) wantPlaces(want string) {
	b.t.Helper()
	if got := b.places(); got != want {
		b.t.Fatalf("kept in %q, want %q", got, want)
	}
}

func TestGoalMoneyKeptInAnotherAccount(t *testing.T) {
	b := newBudget(t)
	cash := func() (v float64) {
		b.get(&v, `SELECT a.amount FROM month_accounts a JOIN budget_months m ON m.id = a.month_id WHERE m.user_id = $1 AND a.account = 'Cash'`, b.user)
		return v
	}
	e := Entry{Kind: "expense", Category: "Laptop", Amount: 500, Date: b.day, Account: "Bank", ToAccount: "Cash", Bucket: futureBucketName}
	id := b.add(e)
	b.want(500, 500, 500)
	b.wantPlaces("Cash 500")
	if cash() != 200 { // goal money sits on top of the account's own balance
		t.Fatalf("Cash holds %.2f of its own", cash())
	}
	goals := []SavingsGoal{{}}
	goals[0].Name = "Laptop"
	if err := fillGoalMoney(b.user, goals); err != nil {
		t.Fatal(err)
	}
	if s := goals[0].Sources; len(s) != 1 || s[0] != (GoalMoney{"Bank", 500}) {
		t.Fatalf("came from %+v", s)
	}

	edit := func(e Entry) {
		t.Helper()
		if rec := b.call(UpdateEntryHandler, id, e); rec.Code != http.StatusOK {
			t.Fatalf("edit: %s", rec.Body)
		}
	}
	e.Amount = 300
	edit(e)
	b.want(300, 300, 700)
	b.wantPlaces("Cash 300")
	e.ToAccount = "bank" // the same account as it came from
	edit(e)
	b.want(300, 300, 700)
	b.wantPlaces("Bank 300")
	e.ToAccount = "Cash"
	edit(e)
	b.wantPlaces("Cash 300")

	// Back to the bank, out of the cash that held it.
	move := MoveGoalRequest{Goal: "Laptop", Account: "Bank", Amount: 100, Direction: "to_account", KeepIn: "Cash"}
	if rec := b.call(MoveGoalMoneyHandler, "", move); rec.Code != http.StatusOK {
		t.Fatalf("move back: %s", rec.Body)
	}
	b.want(200, 200, 800)
	b.wantPlaces("Cash 200")
	move.Direction, move.KeepIn = "to_goal", ""
	if rec := b.call(MoveGoalMoneyHandler, "", move); rec.Code != http.StatusOK {
		t.Fatalf("move in: %s", rec.Body)
	}
	b.want(300, 300, 700)
	b.wantPlaces("Bank 100, Cash 200")

	// 100 of the entry was already taken out, so another 100 has to be there before it can go.
	if rec := b.call(MoveGoalMoneyHandler, "", move); rec.Code != http.StatusOK {
		t.Fatalf("move in again: %s", rec.Body)
	}
	if rec := b.call(DeleteTransactionHandler, id, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete: %s", rec.Body)
	}
	b.want(100, 100, 900)
	b.wantPlaces("Bank 100")
}

func TestKeptInNeedsAnAccountAndAGoal(t *testing.T) {
	b := newBudget(t)
	good := Entry{Kind: "expense", Category: "Laptop", Amount: 50, Date: b.day, Account: "Bank", ToAccount: "Cash", Bucket: futureBucketName}
	for want, change := range map[string]func(*Entry){
		"no account called Wallet": func(e *Entry) { e.ToAccount = "Wallet" },
		"Choose a goal":            func(e *Entry) { e.Category = "Rainy days" },
	} {
		e := good
		change(&e)
		if rec := b.call(CreateEntriesHandler, "", map[string]interface{}{"entries": []Entry{e}}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s: %d %s", want, rec.Code, rec.Body)
		}
	}
	b.want(0, 0, 1000)
	food := Entry{Kind: "expense", Category: "Food", Amount: 50, Date: b.day, Account: "Bank", ToAccount: "Cash", Bucket: "Fundamentals"}
	if err := food.normalise(); err != nil || food.ToAccount != "" {
		t.Fatalf("spending is kept nowhere: %q %v", food.ToAccount, err)
	}
}
