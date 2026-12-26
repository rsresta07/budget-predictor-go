package cmd

import (
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"masanta-api/bs"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// Changing between Nepali and English months. Every month is worked out again from what is stored:
//
//   - an entry goes to the month of its date;
//   - what has no date (a bill added for a whole month, a total typed by hand) moves with its month. This month
//     becomes this month, the one before it the one before, so no month ends up with two rents;
//   - a starting balance corrected by hand moves with its month too;
//   - an account balance at the end of a new month is the old one, less what moved in the days between.
//
// What is left now, every account and every goal stay as they are. Only the split between months changes.
// The phone app does the same in src/data/calendar.ts; both are tested with testdata/calendar-cases.json.

// oldMonth is a stored month before the change; to is the month that takes over what has no date.
type oldMonth struct {
	ID              string    `db:"id"`
	Start           time.Time `db:"start_date"`
	End             time.Time `db:"end_date"`
	StartingBalance float64   `db:"starting_balance"`
	Income          float64   `db:"total_net_income"`
	Budget          float64   `db:"budget"`
	FundPct         float64   `db:"goal_fundamentals_pct"`
	FunPct          float64   `db:"goal_fun_pct"`
	FuturePct       float64   `db:"goal_future_pct"`
	Source          string    `db:"source"`
	Lent            float64   `db:"lent"`
	to              bs.Month
	incomes         []monthLine
	expenses        []monthLine
	accounts        []oldAccount
}

// monthLine is an amount under a name; Bucket is incomeLine for income.
type monthLine struct {
	MonthID string  `db:"month_id"`
	Bucket  string  `db:"bucket"`
	Name    string  `db:"name"`
	Amount  float64 `db:"amount"`
}

type oldAccount struct {
	MonthID  string  `db:"month_id"`
	Account  string  `db:"account"`
	Amount   float64 `db:"amount"`
	Currency string  `db:"currency"`
}

type datedEntry struct {
	Entry
	Day time.Time `db:"day"`
}

const incomeLine = "in"

type lineKey struct{ bucket, name string }

func (l monthLine) key() lineKey { return lineKey{l.Bucket, strings.ToLower(l.Name)} }

// perMonth holds an amount for each month.
type perMonth map[bs.Month]float64

func (p perMonth) add(m bs.Month, v float64) { p[m] = round2(p[m] + v) }

func (p perMonth) months() []bs.Month {
	out := make([]bs.Month, 0, len(p))
	for m := range p {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

func round2(v float64) float64      { return math.Round(v*100) / 100 }
func isZero(v float64) bool         { return math.Abs(v) < 0.005 }
func within(d, a, b time.Time) bool { return !d.Before(a) && !d.After(b) }

// effect is what an entry did to its month, as applyEntry counts it.
func (e Entry) effect() (lines []monthLine, lent float64) {
	var cash float64
	switch e.Kind {
	case "expense":
		cash = -e.Amount
		if e.Category != "" { // its category was deleted: the month's line says what it was, and moves undated
			lines = append(lines, monthLine{Bucket: e.Bucket, Name: e.Category, Amount: e.Amount})
		}
	case "income":
		cash = e.Amount
		if e.Category != "" {
			lines = append(lines, monthLine{Bucket: incomeLine, Name: e.Category, Amount: e.Amount})
		}
	case "lent":
		cash = -e.Amount
	case "borrowed":
		cash = e.Amount
	}
	if e.isLoan() {
		lent = -cash
	}
	if e.Goal != "" {
		lines = append(lines, monthLine{Bucket: futureBucketName, Name: e.Goal, Amount: cash})
	}
	return lines, lent
}

// accountMoves adds what entries did between two days to each account of a month, in its own currency.
func accountMoves(entries []datedEntry, a, b time.Time, accounts []oldAccount, rates map[string]float64) (map[string]float64, error) {
	currency := map[string]string{}
	for _, x := range accounts {
		currency[strings.ToLower(x.Account)] = normaliseCurrency(x.Currency)
	}
	out := map[string]float64{}
	move := func(account string, amount float64, from string) error {
		key := strings.ToLower(account)
		to, ok := currency[key]
		if !ok {
			return nil
		}
		npr, ok := toNPR(amount, from, rates)
		one, ok2 := toNPR(1, to, rates)
		if !ok || !ok2 || one <= 0 {
			return entryError("There is no exchange rate for " + account + " yet. Refresh the rates in Settings.")
		}
		out[key] = round2(out[key] + round2(npr/one))
		return nil
	}
	for _, e := range entries {
		if !within(e.Day, a, b) || e.Goal != "" {
			continue
		}
		var err error
		switch {
		case e.Kind == "transfer":
			from, ok := currency[strings.ToLower(e.Account)]
			if !ok {
				from = baseCurrency
			}
			if err = move(e.Account, -e.Amount, from); err == nil {
				err = move(e.ToAccount, e.Amount, from)
			}
		case e.Account == "":
		case e.Kind == "income" || e.Kind == "borrowed":
			err = move(e.Account, e.Amount, baseCurrency)
		default:
			err = move(e.Account, -e.Amount, baseCurrency)
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// levelOut: money got back can land in a month before or after the one it was spent in. A category never goes
// below zero, so the nearest months share it.
func levelOut(per perMonth) {
	months := per.months()
	for _, m := range months {
		missing := -per[m]
		if missing <= 0 {
			continue
		}
		near := slices.DeleteFunc(slices.Clone(months), func(x bs.Month) bool { return x == m })
		sort.SliceStable(near, func(i, j int) bool {
			a, b := near[i].Since(m), near[j].Since(m)
			return max(a, -a) < max(b, -b)
		})
		for _, x := range near {
			take := math.Min(missing, math.Max(0, per[x]))
			per.add(x, -take)
			missing = round2(missing - take)
		}
		per[m] = 0
		if missing > 0 {
			per[m] = -missing
		}
	}
}

// changeCalendar moves everything to the months of another calendar. The caller holds lockToChange and has
// made every month up to now. On an error nothing may be committed.
func changeCalendar(tx *sqlx.Tx, userID string, from, to bs.Calendar, now time.Time, rates map[string]float64) error {
	current := bs.Containing(to, now)
	today := bs.Containing(from, now)
	// moved is the new month that takes the place of the old one containing d.
	moved := func(d time.Time) bs.Month { return current.Add(bs.Containing(from, d).Since(today)) }

	if err := moveDueDays(tx, userID, from, to, now); err != nil {
		return err
	}
	ahead, err := moveMonths(tx, userID, from, to, current, moved, rates)
	if err != nil {
		return err
	}
	if err := moveStarts(tx, userID, moved); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE users SET budget_calendar = $2 WHERE id = $1`, userID, to.String()); err != nil {
		return err
	}
	// It exists already, so nothing would add its bills when it starts.
	if ahead.id != "" {
		return applyRecurring(tx, userID, ahead.id, ahead.month)
	}
	return nil
}

// moveDueDays keeps a bill due on the day it is due next: the 1st of Magh becomes the 15th.
func moveDueDays(tx *sqlx.Tx, userID string, from, to bs.Calendar, now time.Time) error {
	var rules []RecurringItem
	if err := tx.Select(&rules, `SELECT `+recurringColumns+` FROM recurring_items WHERE user_id = $1 AND frequency <> 'weekly'`, userID); err != nil {
		return err
	}
	for _, r := range rules {
		next, err := time.Parse(dateLayout, r.nextDue(from, now))
		if err != nil {
			continue
		}
		m := bs.Containing(to, next)
		start, _ := m.Range()
		month := 0
		if r.Frequency != "monthly" {
			month = m.Index + 1
		}
		if _, err := tx.Exec(`UPDATE recurring_items SET due_day = $2, due_month = $3 WHERE id = $1`, r.ID, int(next.Sub(start).Hours()/24)+1, month); err != nil {
			return err
		}
	}
	return nil
}

// moveStarts moves what is kept under the first day of a month: planned costs and what was owed.
func moveStarts(tx *sqlx.Tx, userID string, moved func(time.Time) bs.Month) error {
	start := func(d time.Time) string {
		s, _ := moved(d).Range()
		return s.Format(dateLayout)
	}
	var plans []struct {
		ID    string    `db:"id"`
		Start time.Time `db:"month_start"`
	}
	if err := tx.Select(&plans, `SELECT id, month_start FROM planned_costs WHERE user_id = $1`, userID); err != nil {
		return err
	}
	for _, p := range plans {
		if _, err := tx.Exec(`UPDATE planned_costs SET month_start = $2 WHERE id = $1`, p.ID, start(p.Start)); err != nil {
			return err
		}
	}
	var owed []struct {
		Debt    string    `db:"debt_id"`
		Start   time.Time `db:"month_start"`
		Balance float64   `db:"balance"`
	}
	if err := tx.Select(&owed, `DELETE FROM debt_balances b USING debts d WHERE d.id = b.debt_id AND d.user_id = $1 RETURNING b.debt_id, b.month_start, b.balance`, userID); err != nil {
		return err
	}
	sort.Slice(owed, func(i, j int) bool { return owed[i].Start.Before(owed[j].Start) })
	for _, b := range owed {
		if _, err := tx.Exec(`INSERT INTO debt_balances (debt_id, month_start, balance) VALUES ($1, $2, $3)
			ON CONFLICT (debt_id, month_start) DO UPDATE SET balance = EXCLUDED.balance`, b.Debt, start(b.Start), b.Balance); err != nil {
			return err
		}
	}
	return nil
}

// loadOldMonths reads the months, oldest first, with all their lines.
func loadOldMonths(tx *sqlx.Tx, userID string) ([]*oldMonth, error) {
	var old []*oldMonth
	if err := tx.Select(&old, `SELECT id, start_date, end_date, starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct, source, lent
		FROM budget_months WHERE user_id = $1 ORDER BY start_date`, userID); err != nil {
		return nil, err
	}
	byID := map[string]*oldMonth{}
	for _, m := range old {
		byID[m.ID] = m
	}
	var incomes, expenses []monthLine
	var accounts []oldAccount
	const mine = ` WHERE month_id IN (SELECT id FROM budget_months WHERE user_id = $1) `
	if err := tx.Select(&incomes, `SELECT month_id, 'in' AS bucket, source AS name, amount FROM month_incomes`+mine+`ORDER BY source`, userID); err != nil {
		return nil, err
	}
	if err := tx.Select(&expenses, `SELECT month_id, bucket, category AS name, amount FROM month_expenses`+mine+`ORDER BY bucket, category`, userID); err != nil {
		return nil, err
	}
	if err := tx.Select(&accounts, `SELECT month_id, account, amount, currency FROM month_accounts`+mine+`ORDER BY account`, userID); err != nil {
		return nil, err
	}
	for _, l := range incomes {
		byID[l.MonthID].incomes = append(byID[l.MonthID].incomes, l)
	}
	for _, l := range expenses {
		byID[l.MonthID].expenses = append(byID[l.MonthID].expenses, l)
	}
	for _, a := range accounts {
		byID[a.MonthID].accounts = append(byID[a.MonthID].accounts, a)
	}
	return old, nil
}

type madeMonth struct {
	id    string
	month bs.Month
}

// moveMonths rebuilds the months. It returns the last one when it is still to come and only an entry dated
// ahead made it: its bills are not in it.
func moveMonths(tx *sqlx.Tx, userID string, from, to bs.Calendar, current bs.Month, moved func(time.Time) bs.Month, rates map[string]float64) (madeMonth, error) {
	var ahead madeMonth
	old, err := loadOldMonths(tx, userID)
	if err != nil {
		return ahead, err
	}
	var entries []datedEntry
	if err := tx.Select(&entries, `SELECT t.kind, COALESCE(c.name, '') AS category, t.description AS name, t.amount, TO_CHAR(t.transaction_date, 'YYYY-MM-DD') AS date,
		t.transaction_date::date AS day, t.account, t.to_account, t.bucket, t.note, t.goal
		FROM transactions t LEFT JOIN categories c ON c.id = t.category_id
		WHERE t.user_id = $1 AND t.is_deleted = false AND t.linked ORDER BY t.transaction_date, t.created_at, t.id`, userID); err != nil {
		return ahead, err
	}

	// Every line, by name and new month.
	type line struct {
		bucket, name string
		per          perMonth
	}
	lines := map[lineKey]*line{}
	var order []lineKey
	lent, extraIncome := perMonth{}, perMonth{} // extraIncome: a total below the sum of its lines, from an edited backup
	filled := map[bs.Month]bool{current: true}
	put := func(l monthLine, m bs.Month) {
		if isZero(l.Amount) {
			return
		}
		k := l.key()
		if lines[k] == nil {
			lines[k] = &line{l.Bucket, l.Name, perMonth{}}
			order = append(order, k)
		}
		lines[k].per.add(m, l.Amount)
		filled[m] = true
	}
	// By goal: what its entries moved in each new month, and the same by old month to find what is left over.
	goalNew, goalOld := map[string]perMonth{}, map[string]perMonth{}
	for _, m := range old {
		m.to = moved(m.Start)
		rest := map[lineKey]*monthLine{}
		var restOrder []lineKey
		count := func(l monthLine, sign float64) {
			k := l.key()
			if rest[k] == nil {
				rest[k] = &monthLine{Bucket: l.Bucket, Name: l.Name}
				restOrder = append(restOrder, k)
			}
			rest[k].Amount = round2(rest[k].Amount + sign*l.Amount)
		}
		untold := m.Income
		for _, l := range m.incomes {
			count(l, 1)
			untold = round2(untold - l.Amount)
		}
		if untold > 0 {
			count(monthLine{Bucket: incomeLine, Name: "Other income", Amount: untold}, 1)
		} else if untold < 0 {
			extraIncome.add(m.to, untold)
		}
		for _, l := range m.expenses {
			count(l, 1)
		}
		lentRest := m.Lent
		for _, e := range entries {
			if !within(e.Day, m.Start, m.End) {
				continue
			}
			at := bs.Containing(to, e.Day)
			filled[at] = true
			did, lentBy := e.effect()
			for _, l := range did {
				put(l, at)
				count(l, -1)
				if l.Bucket != futureBucketName {
					continue
				}
				name := strings.ToLower(l.Name)
				if goalNew[name] == nil {
					goalNew[name], goalOld[name] = perMonth{}, perMonth{}
				}
				goalNew[name].add(at, l.Amount)
				goalOld[name].add(m.to, l.Amount)
			}
			if lentBy != 0 {
				lent.add(at, lentBy)
			}
			lentRest = round2(lentRest - lentBy)
		}
		// What no entry explains has no date, so it moves with its month.
		for _, k := range restOrder {
			put(*rest[k], m.to)
		}
		if !isZero(lentRest) {
			lent.add(m.to, lentRest)
			filled[m.to] = true
		}
	}
	for _, l := range lines {
		if l.bucket != futureBucketName {
			levelOut(l.per)
		}
	}

	first, last := current, current
	for m := range filled {
		if m.Before(first) {
			first = m
		}
		if last.Before(m) {
			last = m
		}
	}

	// Where a month did not begin with what the one before it left, the balance was corrected by hand.
	cashFixes := perMonth{}
	var left float64
	for i, m := range old {
		at := m.to
		if at.Before(first) {
			at = first
		}
		if i > 0 {
			cashFixes.add(at, m.StartingBalance-left)
		}
		left = m.StartingBalance + m.Income - m.Lent
		for _, l := range m.expenses {
			left -= l.Amount
		}
		left = round2(left)
	}

	log, err := takeEntryLog(tx, userID)
	if err != nil {
		return ahead, err
	}
	if _, err := tx.Exec(`DELETE FROM budget_months WHERE user_id = $1`, userID); err != nil { // its lines and accounts go with it
		return ahead, err
	}
	ids := map[bs.Month]string{}
	var made []monthLine // collected and sent together: a hosted database is a network hop away
	var balances []oldAccount
	var carried float64
	if len(old) > 0 {
		carried = old[0].StartingBalance
	}
	for n := first; !last.Before(n); n = n.Next() {
		start, end := n.Range()
		// until is the old month that holds the last day of this one, or the nearest before it.
		var like, until *oldMonth
		touched, follows, cashew := false, true, false
		for _, m := range old {
			if !m.Start.After(end) {
				until = m
			}
			if m.to == n {
				like = m
			}
			if !m.Start.After(end) && !m.End.Before(start) {
				touched = true
				cashew = cashew || m.Source == "cashew"
				follows = follows && (m.Source == "cashew" || (m.Income == 0 && m.Lent == 0 && len(m.expenses) == 0))
			}
		}
		// A month still to come is made when it starts, with its bills, so an empty one is left out.
		if !filled[n] && !touched {
			continue
		}
		if until == nil && len(old) > 0 {
			until = old[0]
		}
		if known := like != nil; !known {
			like = until
			if n.Since(current) > 0 {
				ahead.month = n
			}
		}
		source := ""
		if cashew && follows { // Cashew may go on refreshing a month only when nothing in it was changed here
			source = "cashew"
		}
		var mine []monthLine
		income, spent := extraIncome[n], 0.0
		for _, k := range order {
			l := lines[k]
			amount := l.per[n]
			if isZero(amount) {
				continue
			}
			mine = append(mine, monthLine{Bucket: l.bucket, Name: l.name, Amount: amount})
			if l.bucket == incomeLine {
				income += amount
			} else {
				spent += amount
			}
		}
		income = round2(income)
		opening := round2(carried + cashFixes[n])
		if like == nil {
			like = &oldMonth{FundPct: 40, FunPct: 40, FuturePct: 20}
		}
		var id string
		if err := tx.Get(&id, `INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct, source, lent)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id`,
			userID, n.Label(), start.Format(dateLayout), end.Format(dateLayout), opening, income, like.Budget, like.FundPct, like.FunPct, like.FuturePct, source, lent[n]); err != nil {
			return ahead, err
		}
		ids[n] = id
		if n == ahead.month {
			ahead.id = id
		}
		for _, l := range mine {
			l.MonthID = id
			made = append(made, l)
		}
		carried = round2(opening + income - lent[n] - spent)

		if until == nil {
			continue
		}
		after, err := accountMoves(entries, end.AddDate(0, 0, 1), until.End, until.accounts, rates)
		if err != nil {
			return ahead, err
		}
		for _, a := range until.accounts {
			balances = append(balances, oldAccount{id, a.Account, round2(a.Amount - after[strings.ToLower(a.Account)]), a.Currency})
		}
	}
	if err := insertLines(tx, made, balances); err != nil {
		return ahead, err
	}

	if err := putEntryLog(tx, userID, log, old, entries, to, first, ids); err != nil {
		return ahead, err
	}
	// Warnings already sent for a month stay sent under its new id.
	var was, is []string
	for _, m := range old {
		if id := ids[m.to]; id != "" {
			was, is = append(was, m.ID), append(is, id)
		}
	}
	if _, err := tx.Exec(`UPDATE notifications n SET dedupe_key = REPLACE(n.dedupe_key, x.was, x.is_now) FROM unnest($2::text[], $3::text[]) AS x(was, is_now)
		WHERE n.user_id = $1 AND n.dedupe_key LIKE 'budget:' || x.was || ':%'`, userID, pq.Array(was), pq.Array(is)); err != nil {
		return ahead, err
	}
	return ahead, moveGoalHistory(tx, userID, moved, goalNew, goalOld)
}

func insertLines(tx *sqlx.Tx, lines []monthLine, balances []oldAccount) error {
	var months, buckets, names []string
	var amounts []float64
	for _, l := range lines {
		months, buckets, names, amounts = append(months, l.MonthID), append(buckets, l.Bucket), append(names, l.Name), append(amounts, l.Amount)
	}
	const from = ` FROM unnest($1::uuid[], $2::text[], $3::text[], $4::numeric[]) AS l(month, bucket, name, amount) WHERE `
	args := []interface{}{pq.Array(months), pq.Array(buckets), pq.Array(names), pq.Array(amounts)}
	if _, err := tx.Exec(`INSERT INTO month_incomes (month_id, source, amount) SELECT month, name, amount`+from+`bucket = 'in'`, args...); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO month_expenses (month_id, category, bucket, amount) SELECT month, name, bucket, amount`+from+`bucket <> 'in'`, args...); err != nil {
		return err
	}
	months, names, amounts = nil, nil, nil
	var currencies []string
	for _, a := range balances {
		months, names, amounts, currencies = append(months, a.MonthID), append(names, a.Account), append(amounts, a.Amount), append(currencies, a.Currency)
	}
	_, err := tx.Exec(`INSERT INTO month_accounts (month_id, account, amount, currency) SELECT * FROM unnest($1::uuid[], $2::text[], $3::numeric[], $4::text[])`,
		pq.Array(months), pq.Array(names), pq.Array(amounts), pq.Array(currencies))
	return err
}

type logRow struct {
	Actor    string    `db:"actor_id"`
	Month    string    `db:"month_id"`
	Category string    `db:"category"`
	Bucket   string    `db:"bucket"`
	Delta    float64   `db:"delta"`
	At       time.Time `db:"created_at"`
}

// takeEntryLog reads who changed what, newest first. The rows hang on months and are deleted with them.
func takeEntryLog(tx *sqlx.Tx, userID string) ([]logRow, error) {
	var out []logRow
	err := tx.Select(&out, `SELECT l.actor_id, l.month_id, l.category, l.bucket, l.delta, l.created_at FROM entry_log l
		JOIN budget_months m ON m.id = l.month_id WHERE m.user_id = $1 ORDER BY l.created_at DESC, l.id`, userID)
	return out, err
}

// putEntryLog writes the log back. A row that added an entry which still exists follows that entry's date; the
// others have no date and move with their month.
func putEntryLog(tx *sqlx.Tx, userID string, log []logRow, old []*oldMonth, entries []datedEntry, to bs.Calendar, first bs.Month, ids map[bs.Month]string) error {
	type added struct {
		month, category, bucket string
		amount                  float64
	}
	dated := map[added][]bs.Month{}
	target := map[string]bs.Month{}
	for _, m := range old {
		target[m.ID] = m.to
		if m.to.Before(first) {
			target[m.ID] = first
		}
		for _, e := range entries {
			if e.Kind == "expense" && within(e.Day, m.Start, m.End) {
				k := added{m.ID, strings.ToLower(e.Category), e.Bucket, round2(e.Amount)}
				dated[k] = append(dated[k], bs.Containing(to, e.Day))
			}
		}
	}
	var actors, months, categories, buckets []string
	var deltas []float64
	var times []time.Time
	for _, r := range log {
		at := target[r.Month]
		k := added{r.Month, strings.ToLower(r.Category), r.Bucket, round2(r.Delta)}
		if days := dated[k]; len(days) > 0 {
			at, dated[k] = days[len(days)-1], days[:len(days)-1]
		}
		if ids[at] == "" {
			continue // an empty month still to come was not made
		}
		actors, months, categories, buckets = append(actors, r.Actor), append(months, ids[at]), append(categories, r.Category), append(buckets, r.Bucket)
		deltas, times = append(deltas, r.Delta), append(times, r.At)
	}
	_, err := tx.Exec(`INSERT INTO entry_log (owner_id, actor_id, month_id, category, bucket, delta, created_at)
		SELECT $1::uuid, * FROM unnest($2::uuid[], $3::uuid[], $4::text[], $5::text[], $6::numeric[], $7::timestamptz[])`,
		userID, pq.Array(actors), pq.Array(months), pq.Array(categories), pq.Array(buckets), pq.Array(deltas), pq.Array(times))
	return err
}

// moveGoalHistory: movements that entries made go to the month of the entry; all others move with their month.
func moveGoalHistory(tx *sqlx.Tx, userID string, moved func(time.Time) bs.Month, goalNew, goalOld map[string]perMonth) error {
	var rows []struct {
		Name  string    `db:"name"`
		Start time.Time `db:"month_start"`
		Delta float64   `db:"delta"`
		Kind  string    `db:"kind"`
	}
	if err := tx.Select(&rows, `DELETE FROM savings_ledger WHERE user_id = $1 RETURNING name, month_start, delta, kind`, userID); err != nil {
		return err
	}
	insert := func(name string, m bs.Month, delta float64, kind string) error {
		if isZero(delta) {
			return nil
		}
		start, _ := m.Range()
		_, err := tx.Exec(`INSERT INTO savings_ledger (user_id, name, month_start, delta, kind) VALUES ($1, $2, $3, $4, $5)`, userID, name, start.Format(dateLayout), round2(delta), kind)
		return err
	}
	fromEntries := map[string]perMonth{}
	for _, r := range rows {
		m := moved(r.Start)
		if r.Kind != "deposit" && r.Kind != "entry" {
			if err := insert(r.Name, m, r.Delta, r.Kind); err != nil {
				return err
			}
			continue
		}
		if fromEntries[r.Name] == nil {
			fromEntries[r.Name] = perMonth{}
		}
		fromEntries[r.Name].add(m, r.Delta)
	}
	for name, per := range fromEntries {
		for m, v := range goalOld[strings.ToLower(name)] {
			per.add(m, -v)
		}
		for m, v := range goalNew[strings.ToLower(name)] {
			per.add(m, v)
		}
		for _, m := range per.months() {
			if err := insert(name, m, per[m], "deposit"); err != nil {
				return err
			}
		}
	}
	return nil
}
