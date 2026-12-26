package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"masanta-api/bs"
	"masanta-api/cashew"
	"masanta-api/db"

	"github.com/labstack/echo/v4"
)

// goalMoves are the phone's name for savings_ledger rows; only its backups hold them.
type goalMove struct {
	Name  string  `json:"name" db:"name"`
	Start string  `json:"month_start" db:"month_start"`
	Delta float64 `json:"delta" db:"delta"`
}

type calendarDoc struct {
	backupDoc
	GoalMoves []goalMove `json:"goal_moves"`
}

// tidy makes two backups comparable: order and ids mean nothing.
func (d calendarDoc) tidy(t *testing.T) string {
	t.Helper()
	perMonth := map[string]float64{}
	for _, m := range d.GoalMoves {
		perMonth[m.Name+" "+m.Start] += m.Delta
	}
	for k, v := range perMonth {
		if perMonth[k] = round2(v); isZero(v) {
			delete(perMonth, k)
		}
	}
	for i := range d.Months {
		m := &d.Months[i]
		sort.Slice(m.Incomes, func(a, b int) bool { return m.Incomes[a].Source < m.Incomes[b].Source })
		sort.Slice(m.Expenses, func(a, b int) bool {
			return m.Expenses[a].Bucket+m.Expenses[a].Category < m.Expenses[b].Bucket+m.Expenses[b].Category
		})
		sort.Slice(m.Accounts, func(a, b int) bool { return m.Accounts[a].Account < m.Accounts[b].Account })
	}
	for i := range d.Recurring {
		r := &d.Recurring[i]
		r.ID, r.MonthlyCost, r.NextDue = "", 0, ""
	}
	sort.Slice(d.Recurring, func(a, b int) bool {
		return d.Recurring[a].Name+d.Recurring[a].Bucket < d.Recurring[b].Name+d.Recurring[b].Bucket
	})
	for i := range d.Debts {
		d.Debts[i].ID = ""
	}
	raw, err := json.MarshalIndent(map[string]interface{}{"months": d.Months, "recurring": d.Recurring, "savings": d.Savings, "places": d.GoalPlaces, "planned": d.Planned,
		"debts": d.Debts, "calendar": d.Calendar, "moves": perMonth}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), ": null", ": []") // an empty list, written either way
}

func (b budget) doc() calendarDoc {
	b.t.Helper()
	raw, err := collectBackup(b.user)
	if err != nil {
		b.t.Fatal(err)
	}
	out := calendarDoc{backupDoc: raw}
	if err := db.DB.Select(&out.GoalMoves, `SELECT name, TO_CHAR(month_start, 'YYYY-MM-DD') AS month_start, delta FROM savings_ledger WHERE user_id = $1`, b.user); err != nil {
		b.t.Fatal(err)
	}
	return out
}

func (b budget) change(to bs.Calendar, now time.Time) {
	b.t.Helper()
	tx := db.DB.MustBegin()
	defer func() { _ = tx.Rollback() }()
	from, err := lockToChange(tx, b.user)
	if err == nil {
		err = changeCalendar(tx, b.user, from, to, now, map[string]float64{baseCurrency: 1})
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		b.t.Fatal(err)
	}
}

func firstDifference(got, want string) string {
	a, b := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range a {
		if i >= len(b) || a[i] != b[i] {
			from := max(0, i-12)
			return fmt.Sprintf("line %d\ngot:\n%s\nwant:\n%s", i, strings.Join(a[from:min(len(a), i+4)], "\n"), strings.Join(b[from:min(len(b), i+4)], "\n"))
		}
	}
	return "got less"
}

// The phone app must turn the same budgets into the same months: masanta-app/tests/calendar-cases.json.
func TestCalendarChangeLikeThePhone(t *testing.T) {
	path := os.Getenv("CALENDAR_CASES")
	if path == "" {
		path = "testdata/calendar-cases.json"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Now           string
		To            string
		Before, After calendarDoc
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		b := newBudget(t)
		tx := db.DB.MustBegin()
		if _, err := restoreBackup(tx, b.user, c.Before.backupDoc, true); err != nil {
			t.Fatal(err)
		}
		for _, m := range c.Before.GoalMoves {
			tx.MustExec(`INSERT INTO savings_ledger (user_id, name, month_start, delta) VALUES ($1, $2, $3, $4)`, b.user, m.Name, m.Start, m.Delta)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if got, want := b.doc().tidy(t), c.Before.tidy(t); got != want {
			t.Fatalf("case %d, restored: %s", i, firstDifference(got, want))
		}
		to, _ := bs.ParseCalendar(c.To)
		now, _ := time.Parse(dateLayout, c.Now)
		b.change(to, now)
		if got, want := b.doc().tidy(t), c.After.tidy(t); got != want {
			t.Fatalf("case %d, %s on %s: %s", i, c.To, c.Now, firstDifference(got, want))
		}
	}
}

func (b budget) request(h echo.HandlerFunc, actor, method string, body interface{}) *httptest.ResponseRecorder {
	b.t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, "/", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.Set("user_id", b.user)
	c.Set("workspace_id", b.user)
	c.Set("actor_id", actor)
	if err := h(c); err != nil {
		b.t.Fatal(err)
	}
	return rec
}

func (b budget) calendar() string {
	b.t.Helper()
	var out string
	b.get(&out, `SELECT budget_calendar FROM users WHERE id = $1`, b.user)
	return out
}

func TestOnlyTheOwnerChangesTheCalendar(t *testing.T) {
	t.Setenv("BACKUP_DIR", t.TempDir())
	b, member := newBudget(t), newBudget(t)
	english := map[string]string{"calendar": "english"}
	if rec := b.request(SetCalendarHandler, member.user, "PUT", english); rec.Code != http.StatusForbidden || b.calendar() != "nepali" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, wrong := range []string{"", "lunar"} {
		if rec := b.request(SetCalendarHandler, b.user, "PUT", map[string]string{"calendar": wrong}); rec.Code != http.StatusBadRequest {
			t.Fatalf("%q: %d %s", wrong, rec.Code, rec.Body)
		}
	}
	for i := 0; i < 2; i++ { // the second time there is nothing to do
		if rec := b.request(SetCalendarHandler, b.user, "PUT", english); rec.Code != http.StatusOK || b.calendar() != "english" {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	if n := len(listBackups(b.user)); n != 1 {
		t.Fatalf("%d safety copies", n)
	}
	var out struct {
		Calendar   string
		Months     []BudgetMonthDTO
		Prediction struct {
			Next string `json:"next_month"`
		}
	}
	rec := b.request(GetBudgetWorkspaceHandler, member.user, "GET", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	now := bs.Containing(bs.English, time.Now())
	if out.Calendar != "english" || len(out.Months) != 1 || out.Months[0].Name != now.Label() || !out.Months[0].IsCurrent || out.Prediction.Next != now.Next().Label() {
		t.Fatalf("%+v", out)
	}
	b.want(0, 0, 1000)
}

// A page from before the change still thinks in the old months.
func TestOldPagesCanNotSaveIntoTheOtherCalendar(t *testing.T) {
	b := newBudget(t)
	b.change(bs.English, time.Now())
	now := bs.Containing(bs.English, time.Now())
	next := now.Next()
	rule := map[string]interface{}{"kind": "expense", "name": "Rent", "bucket": "Fundamentals", "amount": 900, "due_day": 5}
	plan := map[string]interface{}{"category": "Travel", "bucket": "Fun Bucket", "amount": 50, "bs_year": next.Year, "bs_month": next.Index + 1}
	month := map[string]interface{}{"bs_year": next.Year, "bs_month": next.Index + 1}
	for name, x := range map[string]struct {
		h    echo.HandlerFunc
		body map[string]interface{}
	}{"rule": {CreateRecurringHandler, rule}, "plan": {CreatePlannedHandler, plan}, "month": {CreateBudgetMonthHandler, month}} {
		for _, said := range []string{"", "nepali"} {
			x.body["calendar"] = said
			if rec := b.request(x.h, b.user, "POST", x.body); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "English months") {
				t.Fatalf("%s %q: %d %s", name, said, rec.Code, rec.Body)
			}
		}
		x.body["calendar"] = "english"
		if rec := b.request(x.h, b.user, "POST", x.body); rec.Code != http.StatusCreated {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	doc := b.doc()
	if len(doc.Months) != 2 || doc.Months[1].Name != next.Label() || len(doc.Planned) != 1 || doc.Planned[0].MonthStart != doc.Months[1].StartDate {
		t.Fatalf("%+v %+v", doc.Months, doc.Planned)
	}
}

func (b budget) restore(mode string, doc interface{}) *httptest.ResponseRecorder {
	b.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, _ := w.CreateFormFile("file", "backup.json")
	_ = json.NewEncoder(part).Encode(doc)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/?mode="+mode, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.Set("user_id", b.user)
	if err := RestoreBackupHandler(c); err != nil {
		b.t.Fatal(err)
	}
	return rec
}

func TestReplacingFollowsTheCalendarOfTheBackup(t *testing.T) {
	a := newBudget(t)
	a.add(Entry{Kind: "expense", Category: "Food", Amount: 70, Date: a.day, Account: "Bank", Bucket: "Fundamentals"})
	a.change(bs.English, time.Now())
	english := a.doc()
	if english.Calendar != "english" {
		t.Fatalf("calendar %q", english.Calendar)
	}

	b := newBudget(t)
	nepali := b.doc()
	if rec := b.restore("merge", english.backupDoc); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "can't be combined") {
		t.Fatalf("merge: %d %s", rec.Code, rec.Body)
	}
	b.want(0, 0, 1000)
	english.Calendar = "" // lost on the way through an older version; the names still tell
	if rec := b.restore("replace", english.backupDoc); rec.Code != http.StatusOK || b.calendar() != "english" {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	b.want(0, 0, 930)
	if rec := b.restore("merge", english.backupDoc); rec.Code != http.StatusOK {
		t.Fatalf("same calendar: %d %s", rec.Code, rec.Body)
	}
	if rec := b.restore("replace", nepali.backupDoc); rec.Code != http.StatusOK || b.calendar() != "nepali" {
		t.Fatalf("back: %d %s", rec.Code, rec.Body)
	}
	b.want(0, 0, 1000)
	for name, file := range map[string]string{
		"mixed":   `{"months": [{"name": "December 2026", "start_date": "2026-12-01", "end_date": "2026-12-31"}, {"name": "Poush 2083", "start_date": "2026-12-16", "end_date": "2027-01-14"}]}`,
		"unknown": `{"exported_at": "2026-12-26T00:00:00Z", "calendar": "lunar"}`,
	} {
		if rec := b.restore("replace", json.RawMessage(file)); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	b.want(0, 0, 1000) // a refused file clears nothing
}

// Who spent what goes along to the month of the entry, and warnings already sent stay sent.
func TestActivityAndWarningsMoveWithTheMonths(t *testing.T) {
	b, member := newBudget(t), newBudget(t)
	db.DB.MustExec(`DELETE FROM budget_months WHERE user_id = $1`, b.user)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for _, day := range []time.Time{now.AddDate(0, 0, -20), now} { // Mangsir and Poush
		if _, err := EnsureCurrentMonths(b.user, day); err != nil {
			t.Fatal(err)
		}
	}
	food := Entry{Kind: "expense", Category: "Food", Amount: 70, Bucket: "Fundamentals"}
	for _, day := range []string{"2026-11-20", "2026-12-05", "2026-12-20"} {
		food.Date = day
		if rec := b.request(CreateEntriesHandler, member.user, "POST", map[string]interface{}{"entries": []Entry{food}}); rec.Code != http.StatusCreated {
			t.Fatal(rec.Body)
		}
	}
	var poush string
	b.get(&poush, `SELECT id FROM budget_months WHERE user_id = $1 AND name = 'Poush 2083'`, b.user)
	db.DB.MustExec(`INSERT INTO notifications (user_id, category, title, dedupe_key) VALUES ($1, 'budget', 'x', 'budget:' || $2 || ':needs:80')`, b.user, poush)
	b.change(bs.English, now)
	var log []struct {
		Month string  `db:"name"`
		Actor string  `db:"actor_id"`
		Sum   float64 `db:"sum"`
	}
	if err := db.DB.Select(&log, `SELECT m.name, l.actor_id, SUM(l.delta) AS sum FROM entry_log l JOIN budget_months m ON m.id = l.month_id WHERE l.owner_id = $1 GROUP BY m.name, m.start_date, l.actor_id ORDER BY m.start_date`, b.user); err != nil {
		t.Fatal(err)
	}
	if len(log) != 2 || log[0].Month != "November 2026" || log[0].Sum != 70 || log[1].Sum != 140 || log[1].Actor != member.user {
		t.Fatalf("%+v", log)
	}
	var kept bool
	b.get(&kept, `SELECT EXISTS (SELECT 1 FROM notifications n JOIN budget_months m ON n.dedupe_key = 'budget:' || m.id || ':needs:80' WHERE m.user_id = $1 AND m.name = 'December 2026')`, b.user)
	if !kept {
		t.Fatal("the warning would go out again")
	}
}

// A request that began before the change must not write into it.
func TestChangeWaitsForWritesAndTheyForIt(t *testing.T) {
	b := newBudget(t)
	tx, cal, err := beginBudget(b.user)
	if err != nil || cal != bs.Nepali {
		t.Fatal(cal, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		change := db.DB.MustBegin()
		defer func() { _ = change.Rollback() }()
		from, err := lockToChange(change, b.user)
		if err == nil {
			err = changeCalendar(change, b.user, from, bs.English, time.Now(), map[string]float64{baseCurrency: 1})
		}
		if err == nil {
			err = change.Commit()
		}
		if err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-done:
		t.Fatal("the change did not wait")
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := saveEntry(tx, b.user, b.user, Entry{Kind: "expense", Category: "Food", Name: "Food", Amount: 70, Date: b.day, Account: "Bank", Bucket: "Fundamentals"}, map[string]float64{baseCurrency: 1}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	<-done
	b.want(0, 0, 930)
	// This one worked its month out before the change.
	seed, err := seedFromPrevious(b.user, bs.Containing(bs.Nepali, time.Now()).Next())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := insertMonth(b.user, seed); err != errOtherCalendar {
		t.Fatalf("made a Nepali month in an English budget: %v", err)
	}
}

func TestMonthEndFollowsEachBudget(t *testing.T) {
	at := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 9, 0, 0, 0, time.UTC) }
	got := []int{daysLeft(bs.English, at(12, 30)), daysLeft(bs.Nepali, at(12, 15)), daysLeft(bs.Nepali, at(12, 30))}
	if !reflect.DeepEqual(got, []int{2, 1, 16}) {
		t.Fatalf("%v", got)
	}
}

func TestCashewImportIntoEnglishMonths(t *testing.T) {
	b := newBudget(t)
	b.change(bs.English, time.Now())
	last := bs.Containing(bs.English, time.Now()).Prev()
	start, _ := last.Range()
	day := start.AddDate(0, 0, 4)
	res := &cashew.Result{
		Calendar: bs.English, First: day, Last: day,
		Months:       []cashew.Month{{Month: last, Expenses: []cashew.Row{{Name: "Food", Amount: 70}}, Accounts: []cashew.Account{{Name: "Bank", Amount: 930, Currency: "NPR"}}}},
		Transactions: []cashew.Transaction{{ID: "1", Name: "Lunch", Category: "Food", Kind: "expense", Account: "Bank", Amount: 70, Date: day}},
		Recurring:    []cashew.Recurring{{Name: "Rent", Amount: 900, Frequency: "yearly", Next: day}},
	}
	opt := cashewOptions{Existing: "keep", Transactions: true, Recurring: true}
	for i := 0; i < 2; i++ {
		tx := db.DB.MustBegin()
		if _, err := importCashew(tx, b.user, res, opt, guessBucket); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	doc := b.doc()
	if len(doc.Months) != 2 || doc.Months[0].Name != last.Label() || doc.Months[0].Expenses[0].Amount != 70 || len(doc.Transactions) != 1 || !doc.Transactions[0].Linked {
		t.Fatalf("%+v %+v", doc.Months, doc.Transactions)
	}
	if r := doc.Recurring[0]; r.DueDay != 5 || r.DueMonth != last.Index+1 {
		t.Fatalf("%+v", r)
	}
}

func TestRemindersFollowTheCalendar(t *testing.T) {
	b := newBudget(t)
	b.change(bs.English, time.Now())
	month := bs.Containing(bs.English, time.Now())
	_, end := month.Range()
	db.DB.MustExec(`INSERT INTO recurring_items (user_id, kind, name, bucket, amount, due_day) VALUES ($1, 'expense', 'Rent', 'Fundamentals', 900, $2)`, b.user, month.Days())
	b.add(Entry{Kind: "expense", Category: "Food", Amount: 70, Date: b.day, Bucket: "Fundamentals"})
	morning := time.Date(end.Year(), end.Month(), end.Day(), 9, 0, 0, 0, time.UTC)
	want := map[string]string{"bills": "Rent is due today", "summary": month.Label() + " ends today", "budget": ""}
	for _, rule := range notifyRules() {
		title, listed := want[rule.Name]
		if !listed {
			continue
		}
		found, err := rule.Find(context.Background(), morning)
		if err != nil {
			t.Fatal(rule.Name, err)
		}
		got := ""
		for _, c := range found {
			if c.UserID == b.user {
				got = c.Message.Title
			}
		}
		if got != title {
			t.Errorf("%s: %q, want %q", rule.Name, got, title)
		}
	}
}
