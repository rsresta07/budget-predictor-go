package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"masanta-api/bs"
	"masanta-api/db"
	"net/http"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
)

const maxBackupBytes = 20 << 20

type restoreCounts struct {
	Months       int `json:"months"`
	Transactions int `json:"transactions"`
	Savings      int `json:"savings"`
	Recurring    int `json:"recurring"`
	Allowances   int `json:"allowances"`
	Tags         int `json:"tags"`
	Debts        int `json:"debts"`
	Planned      int `json:"planned"`
	Skipped      int `json:"skipped"`
}

// fileCalendar is the calendar a backup's months follow. The names are read too: the field gets lost when a
// file passes through an older version.
func fileCalendar(doc backupDoc) (bs.Calendar, error) {
	cal, ok := bs.ParseCalendar(doc.Calendar)
	if !ok {
		return cal, entryError("This backup uses months this version does not know. Nothing was changed.")
	}
	english := 0
	for _, m := range doc.Months {
		if _, ok := bs.ParseEnglish(m.Name); ok {
			english++
		}
	}
	if english > 0 {
		cal = bs.English
	}
	if cal == bs.English && english < len(doc.Months) {
		return cal, entryError("This backup mixes Nepali and English months. Nothing was changed.")
	}
	return cal, nil
}

func validDate(s string) bool {
	_, err := time.Parse(dateLayout, s)
	return err == nil
}

// restoreBackup writes a backup document for the user. merge adds what is missing; replace first clears the user's data and
// follows the calendar of the file. Without replace the budget must follow it already.
func restoreBackup(tx *sqlx.Tx, userID string, doc backupDoc, replace bool) (restoreCounts, error) {
	var n restoreCounts
	cal, err := fileCalendar(doc)
	if err != nil {
		return n, err
	}
	if replace {
		if _, err := tx.Exec(`UPDATE users SET budget_calendar = $2 WHERE id = $1`, userID, cal.String()); err != nil {
			return n, err
		}
		for _, q := range []string{
			`DELETE FROM budget_months WHERE user_id = $1`,
			`DELETE FROM savings_ledger WHERE user_id = $1`,
			`DELETE FROM savings_plans WHERE user_id = $1`,
			`DELETE FROM recurring_items WHERE user_id = $1`,
			`DELETE FROM category_allowances WHERE user_id = $1`,
			`DELETE FROM spend_tags WHERE user_id = $1`,
			`DELETE FROM debts WHERE user_id = $1`,
			`DELETE FROM planned_costs WHERE user_id = $1`,
			`DELETE FROM account_prefs WHERE user_id = $1`,
			`DELETE FROM goal_places WHERE user_id = $1`,
			`UPDATE transactions SET is_deleted = true WHERE user_id = $1`,
		} {
			if _, err := tx.Exec(q, userID); err != nil {
				return n, err
			}
		}
	}

	restored := map[[2]string]bool{} // months written here, by first and last day
	for _, m := range doc.Months {
		m.Name = trimLabel(m.Name)
		if m.Name == "" || !validDate(m.StartDate) || !validDate(m.EndDate) {
			n.Skipped++
			continue
		}
		if month, ok := bs.ParseEnglish(m.Name); ok {
			first, last := month.Range()
			m.Name, m.StartDate, m.EndDate = month.Label(), first.Format(dateLayout), last.Format(dateLayout)
		}
		if m.FundPct+m.FunPct+m.FuturePct <= 0 {
			m.FundPct, m.FunPct, m.FuturePct = 40, 40, 20
		}
		var id string
		err := tx.Get(&id, `
			INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct, lent)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (user_id, name) DO NOTHING RETURNING id`,
			userID, m.Name, m.StartDate, m.EndDate, m.StartingBalance+m.Lent, m.TotalNetIncome, m.Budget, m.FundPct, m.FunPct, m.FuturePct, m.Lent)
		if errors.Is(err, errNoRows) {
			n.Skipped++ // month already exists: never overwrite on merge
			continue
		}
		if err != nil {
			return n, err
		}
		for _, in := range m.Incomes {
			if trimLabel(in.Source) == "" {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO month_incomes (month_id, source, amount) VALUES ($1, $2, $3) ON CONFLICT (month_id, source) DO NOTHING`, id, trimLabel(in.Source), in.Amount); err != nil {
				return n, err
			}
		}
		for _, e := range m.Expenses {
			if trimLabel(e.Category) == "" || !validBucket(e.Bucket) {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO month_expenses (month_id, category, bucket, amount) VALUES ($1, $2, $3, $4) ON CONFLICT (month_id, category, bucket) DO NOTHING`, id, trimLabel(e.Category), e.Bucket, e.Amount); err != nil {
				return n, err
			}
		}
		for _, a := range m.Accounts {
			if !hasAlphanumeric(a.Account) {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO month_accounts (month_id, account, amount, currency) VALUES ($1, $2, $3, $4) ON CONFLICT (month_id, account) DO NOTHING`, id, trimLabel(a.Account), a.Amount, normaliseCurrency(a.Currency)); err != nil {
				return n, err
			}
		}
		restored[[2]string{m.StartDate, m.EndDate}] = true
		n.Months++
	}

	for _, p := range doc.AccountPrefs {
		if p.Account = trimLabel(p.Account); p.Account == "" {
			continue
		}
		if err := saveAccountPref(tx, userID, p.Account, p.Savings, true); err != nil {
			return n, err
		}
	}

	newGoals := map[string]bool{}
	for _, s := range doc.Savings {
		if trimLabel(s.Name) == "" {
			continue
		}
		res, err := tx.Exec(`INSERT INTO savings_plans (user_id, name, target_amount, collected_total, type, remarks, target_date) VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, '')::date) ON CONFLICT (user_id, name) DO NOTHING`,
			userID, trimLabel(s.Name), s.Target, s.Collected, s.Type, s.Remarks, s.TargetDate)
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n.Savings++
			newGoals[strings.ToLower(trimLabel(s.Name))] = true
		}
	}
	for _, p := range doc.GoalPlaces {
		goal, account := trimLabel(p.Goal), trimLabel(p.Account)
		if account == "" || !(p.Amount > 0) || !newGoals[strings.ToLower(goal)] {
			continue // a goal that was already here keeps its own
		}
		if err := addPlace(tx, userID, goal, account, p.Amount); err != nil {
			return n, err
		}
	}

	for _, r := range doc.Recurring {
		r.Name = trimLabel(r.Name)
		if r.Name == "" || !(r.Amount > 0) || r.normalise() != "" {
			n.Skipped++
			continue
		}
		if r.Kind == "income" {
			r.Bucket = ""
		} else if r.Kind != "expense" || !validBucket(r.Bucket) {
			n.Skipped++
			continue
		}
		res, err := tx.Exec(`INSERT INTO recurring_items (user_id, kind, name, bucket, amount, frequency, due_day, due_month) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (user_id, kind, name, bucket) DO NOTHING`,
			userID, r.Kind, r.Name, r.Bucket, r.Amount, r.Frequency, r.DueDay, r.DueMonth)
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n.Recurring++
		}
	}

	for _, a := range doc.Allowances {
		if trimLabel(a.Category) == "" || a.Amount < 0 {
			continue
		}
		if !validDate(a.CreatedOn) {
			a.CreatedOn = ""
		}
		res, err := tx.Exec(`INSERT INTO category_allowances (user_id, category, amount, rollover, created_at) VALUES ($1, $2, $3, $4, COALESCE(NULLIF($5, '')::date, now())) ON CONFLICT (user_id, category) DO NOTHING`, userID, trimLabel(a.Category), a.Amount, a.Rollover, a.CreatedOn)
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n.Allowances++
		}
	}

	for _, t := range doc.Tags {
		t.Tag = normaliseTag(t.Tag)
		if !tagPattern.MatchString(t.Tag) || !(t.Amount > 0) || !validDate(t.Date) {
			n.Skipped++
			continue
		}
		res, err := tx.Exec(`
			INSERT INTO spend_tags (user_id, tag, amount, category, note, spent_on)
			SELECT $1::uuid, $2::text, $3::numeric, $4::text, $5::text, $6::date
			WHERE NOT EXISTS (SELECT 1 FROM spend_tags WHERE user_id = $1::uuid AND tag = $2::text AND amount = $3::numeric AND spent_on = $6::date AND note = $5::text AND category = $4::text)`,
			userID, t.Tag, t.Amount, trimLabel(t.Category), trimLabel(t.Note), t.Date)
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n.Tags++
		}
	}

	monthStart := monthStartFor(cal, time.Now()).Format(dateLayout)
	for _, d := range doc.Debts {
		d.Name = trimLabel(d.Name)
		if d.Name == "" || d.Balance < 0 || d.APR < 0 || d.MinPayment < 0 {
			n.Skipped++
			continue
		}
		var id string
		err := tx.Get(&id, `INSERT INTO debts (user_id, name, balance, apr, min_payment) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (user_id, name) DO NOTHING RETURNING id`, userID, d.Name, d.Balance, d.APR, d.MinPayment)
		if errors.Is(err, errNoRows) {
			continue
		}
		if err != nil {
			return n, err
		}
		if len(d.History) == 0 {
			// An older backup knows only what is owed now.
			d.History = []exportDebtBalance{{MonthStart: monthStart, Balance: d.Balance}}
		}
		for _, b := range d.History {
			if !validDate(b.MonthStart) || b.Balance < 0 {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO debt_balances (debt_id, month_start, balance) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, id, b.MonthStart, b.Balance); err != nil {
				return n, err
			}
		}
		n.Debts++
	}

	for _, l := range doc.Categories {
		name := trimLabel(l.Name)
		icon, color, bucket, msg := readLook(l.Icon, l.Color, l.Bucket)
		if name == "" || msg != "" {
			continue
		}
		if _, err := categoryID(tx, userID, name, bucket); err != nil {
			return n, err
		}
		if _, err := tx.Exec(`UPDATE categories SET icon = CASE WHEN icon = '' THEN $3 ELSE icon END, color = CASE WHEN color = '' THEN $4 ELSE color END,
			bucket = CASE WHEN bucket = '' THEN $5 ELSE bucket END WHERE user_id = $1 AND LOWER(name) = LOWER($2)`, userID, name, icon, color, bucket); err != nil {
			return n, err
		}
	}

	entryIDs := map[string]string{} // id in the backup -> id here
	for _, t := range append(doc.Transactions, doc.Loans...) {
		desc := trimLabel(t.Description)
		if t.Kind == "" {
			t.Kind = "expense" // backups made before entries had a kind
		}
		loan := t.Kind == "lent" || t.Kind == "borrowed"
		if t.Kind != "expense" && t.Kind != "income" && t.Kind != "transfer" && !loan {
			n.Skipped++
			continue
		}
		// Only counted when its month came from this same backup; an existing month was left as it is.
		linked := false
		for span := range restored {
			linked = linked || (t.Linked && t.Date >= span[0] && t.Date <= span[1])
		}
		if desc == "" || t.Amount == 0 || (t.Amount < 0 && t.Kind != "expense" && !loan) || !validDate(t.Date) {
			n.Skipped++
			continue
		}
		var id string
		err := tx.Get(&id, `
			INSERT INTO transactions (user_id, category_id, amount, description, transaction_date, kind, account, to_account, note, bucket, linked, goal, created_at)
			SELECT $1::uuid, (SELECT id FROM categories WHERE LOWER(name) = LOWER($5) AND user_id = $1::uuid LIMIT 1), $2::numeric, $3::text, $4::date,
			       $6::text, $7::text, $8::text, $9::text, $10::text, $11::bool, $12::text, clock_timestamp()
			WHERE NOT EXISTS (SELECT 1 FROM transactions WHERE user_id = $1::uuid AND description = $3::text AND amount = $2::numeric AND transaction_date = $4::date AND is_deleted = false AND created_at < now())
			RETURNING id`, // now() is when this restore began: two equal coffees in one backup are two entries
			userID, t.Amount, desc, t.Date, t.CategoryName, t.Kind, trimLabel(t.Account), trimLabel(t.ToAccount), t.Note, t.Bucket, linked, trimLabel(t.Goal))
		if errors.Is(err, errNoRows) {
			continue // already here
		}
		if err != nil {
			return n, err
		}
		entryIDs[t.ID] = id
		n.Transactions++
	}

	for _, p := range doc.Planned {
		p.Name, p.Category = trimLabel(p.Name), trimLabel(p.Category)
		paidBy, paid := entryIDs[p.PaidBy]
		if p.Name == "" || p.Category == "" || !validBucket(p.Bucket) || !(p.Amount > 0) || !validDate(p.MonthStart) || (p.PaidBy != "" && !paid) {
			n.Skipped++
			continue
		}
		res, err := tx.Exec(`INSERT INTO planned_costs (user_id, name, category, bucket, amount, month_start, entry_id)
			SELECT $1::uuid, $2::text, $3::text, $4::text, $5::numeric, $6::date, NULLIF($7::text, '')::uuid
			WHERE NOT EXISTS (SELECT 1 FROM planned_costs WHERE user_id = $1::uuid AND name = $2::text AND category = $3::text AND amount = $5::numeric AND month_start = $6::date AND created_at < now())`,
			userID, p.Name, p.Category, p.Bucket, p.Amount, p.MonthStart, paidBy)
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n.Planned++
		}
	}
	return n, nil
}

// checkMerge refuses to mix months of two calendars.
func checkMerge(tx *sqlx.Tx, userID string, doc backupDoc) error {
	file, err := fileCalendar(doc)
	if err != nil {
		return err
	}
	cal, err := lockCalendar(tx, userID)
	if err != nil || cal == file {
		return err
	}
	return entryError(fmt.Sprintf("This backup uses %s months and your budget %s ones, so they can't be combined. Change Settings, Months first, or replace everything with the backup.", title(file), title(cal)))
}

// RestoreBackupHandler loads a JSON backup produced by /export. mode=merge (default) only adds what is
// missing and never overwrites an existing month; mode=replace clears the account's data first.
func RestoreBackupHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	mode := c.QueryParam("mode")
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "replace" {
		return bad(c, "mode must be merge or replace")
	}
	file, err := c.FormFile("file")
	if err != nil {
		return bad(c, "file upload failed")
	}
	if file.Size > maxBackupBytes {
		return bad(c, "backup is larger than 20 MB")
	}
	src, err := file.Open()
	if err != nil {
		return bad(c, "could not open file")
	}
	defer src.Close()
	var doc backupDoc
	if err := json.NewDecoder(io.LimitReader(src, maxBackupBytes+1)).Decode(&doc); err != nil {
		return bad(c, "this is not a valid backup file")
	}
	if doc.ExportedAt == "" && len(doc.Months) == 0 && len(doc.Savings) == 0 && len(doc.Transactions) == 0 {
		return bad(c, "this is not a valid backup file")
	}
	if strings.TrimSpace(mode) == "" {
		mode = "merge"
	}

	tx, err := db.DB.Beginx()
	if err != nil {
		return fail(c, err)
	}
	defer func() { _ = tx.Rollback() }()
	if mode == "replace" {
		_, err = lockToChange(tx, userID)
	} else {
		err = checkMerge(tx, userID, doc)
	}
	if err != nil {
		return entryFail(c, err)
	}
	counts, err := restoreBackup(tx, userID, doc, mode == "replace")
	if err != nil {
		return entryFail(c, err)
	}
	if err := tx.Commit(); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, counts)
}
