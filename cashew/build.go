package cashew

import (
	"budget-predictor/bs"
	"math"
	"sort"
	"strings"
	"time"
)

const home = "NPR"

// Row is an amount under a name: an expense category, an income source or a goal deposit.
type Row struct {
	Name   string
	Amount float64
}

type Account struct {
	Name     string
	Amount   float64
	Currency string
}

// Month is one Nepali month rebuilt from the individual transactions, in NPR.
type Month struct {
	BS       bs.Month
	Start    float64 // money free at the start, see Build
	Incomes  []Row
	Expenses []Row // by category; the caller decides which bucket each belongs to
	Deposits []Row // net money set aside per savings goal
	Accounts []Account
	Budget   float64 // 0 when the Cashew budget did not exist yet
}

type Transaction struct {
	ID, Name, Category string
	Account, Note      string
	Income             bool
	Saving             bool    // money set aside for a goal: one entry per goal and month
	Amount             float64 // negative on an expense means money back
	Date               time.Time
}

// Look is a category's appearance.
type Look struct {
	Name, Icon, Color string
	Saving            bool
}

type Goal struct {
	Name      string
	Target    float64
	Collected float64
	End       time.Time
	Moves     map[bs.Month]float64 // change per month; adds up to Collected
}

type Recurring struct {
	Name      string
	Income    bool
	Amount    float64
	Frequency string // weekly, monthly, quarterly, yearly
	Next      time.Time
}

type Result struct {
	Months       []Month // oldest first, no gaps
	Transactions []Transaction
	Looks        []Look
	Goals        []Goal
	Recurring    []Recurring
	Limits       []Row
	Budget       float64
	First, Last  time.Time
	// What was left out of spending, so the person can be told.
	Transfers      int
	Unpaid         int
	Loans          int
	LentOut        float64 // still owed to you
	Borrowed       float64 // still owed by you
	NoRateCurrency []string
}

func (d *Data) rate(currency string) (float64, bool) {
	if currency == "" || currency == home {
		return 1, true
	}
	npr, a := d.perUSD[home], d.perUSD[currency]
	if npr <= 0 || a <= 0 {
		return 0, false
	}
	return npr / a, true
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func cents(v float64) float64 {
	v = math.Round(v*100) / 100
	if v == 0 {
		return 0 // no "-0"
	}
	return v
}

func rows(m map[string]float64) []Row {
	out := make([]Row, 0, len(m))
	for k, v := range m {
		if v = cents(v); v > 0 {
			out = append(out, Row{k, v})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Amount > out[j].Amount || (out[i].Amount == out[j].Amount && out[i].Name < out[j].Name)
	})
	return out
}

// categoryName is the sub-category when there is one: "Tea" says more than "Dining".
func (d *Data) categoryName(t txn) string {
	if c, ok := d.categories[t.Sub]; ok && t.Sub != "" && clean(c.Name) != "" {
		return clean(c.Name)
	}
	if c := clean(d.categories[t.Category].Name); c != "" {
		return c
	}
	return "Other"
}

func frequency(every, unit int) string {
	// Unit follows Cashew's BudgetReoccurence enum: custom, daily, weekly, monthly, yearly.
	switch {
	case unit == 2 && every == 1:
		return "weekly"
	case unit == 3 && every == 1:
		return "monthly"
	case unit == 3 && every == 3:
		return "quarterly"
	case (unit == 3 && every == 12) || (unit == 4 && every == 1):
		return "yearly"
	}
	return ""
}

type ruleKey struct{ category, name string }

// rules finds live subscriptions and repeating payments: the next one is stored as an unpaid transaction.
func (d *Data) rules(now time.Time) ([]Recurring, map[ruleKey]string) {
	pending := map[ruleKey]txn{}
	for _, t := range d.txns {
		if t.Paid || t.Skipped || (t.Type != typeSubscription && t.Type != typeRepetitive) ||
			t.Category == correctionCategory || clean(t.Name) == "" || frequency(t.Every, t.Unit) == "" ||
			(!t.End.IsZero() && t.End.Before(now)) {
			continue
		}
		k := ruleKey{d.categoryName(t), strings.ToLower(clean(t.Name))}
		if cur, ok := pending[k]; !ok || t.Date.Before(cur.Date) {
			pending[k] = t
		}
	}
	var out []Recurring
	label := map[ruleKey]string{}
	for k, t := range pending {
		fx, ok := d.rate(d.currencyOf(t.Wallet))
		if !ok || t.Amount == 0 {
			continue
		}
		// The app adds a rule to a month under the rule's own name. If the category holds nothing but
		// this payment the category name serves; otherwise the payment gets its own line, in the past
		// months too, so the forecast does not count it twice.
		name := clean(t.Name)
		if !t.Income && d.onlyPayment(k, now) {
			name = k.category
		}
		label[k] = name
		out = append(out, Recurring{Name: name, Income: t.Income, Amount: cents(math.Abs(t.Amount) * fx), Frequency: frequency(t.Every, t.Unit), Next: t.Date})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, label
}

func (d *Data) onlyPayment(k ruleKey, now time.Time) bool {
	for _, t := range d.txns {
		if t.Date.Before(now.AddDate(-1, 0, 0)) || !t.Paid || t.Category == correctionCategory {
			continue
		}
		if d.categoryName(t) == k.category && strings.ToLower(clean(t.Name)) != k.name {
			return false
		}
	}
	return true
}

func (d *Data) currencyOf(walletID string) string {
	for _, w := range d.wallets {
		if w.ID == walletID {
			return w.Currency
		}
	}
	return home
}

// Build turns the transaction list into Nepali months.
//
//   - Spending and income are ordinary paid transactions. Transfers and balance corrections are neither.
//   - Money lent or borrowed is not spending: once settled it cancels out, until then it only shows in
//     the account balance.
//   - Money in a savings goal still sits in a bank account in Cashew, while this app counts goals
//     separately from accounts. Goal money is therefore taken out of the account balances.
//   - A month's start is worked back from its real closing balance, so "left" always equals the money
//     really there; Cashew's balance corrections end up in the start instead of in income.
func (d *Data) Build(now time.Time) Result {
	var res Result
	rules, ruleName := d.rules(now)
	res.Recurring = rules

	savings := map[string]*Goal{}
	var goalOrder []string
	for _, g := range d.goals {
		if g.Loan || !g.Income || g.Archived || clean(g.Name) == "" {
			continue
		}
		fx, ok := d.rate(d.currencyOf(g.Wallet))
		if !ok {
			fx = 1
		}
		savings[g.ID] = &Goal{Name: clean(g.Name), Target: cents(g.Target * fx), End: g.End, Moves: map[bs.Month]float64{}}
		goalOrder = append(goalOrder, g.ID)
	}

	type acc struct {
		income, spend, refunds map[string]float64
		wallet                 map[string]float64            // change per wallet, wallet currency
		goalWallet             map[string]map[string]float64 // goal -> wallet -> change, wallet currency
	}
	byMonth := map[bs.Month]*acc{}
	noRate := map[string]bool{}
	looked := map[string]bool{}
	current := bs.Containing(now)

	record := func(t txn, category string, income bool, amount float64) {
		name := clean(t.Name)
		if name == "" {
			name = category
		}
		if amount = cents(amount); amount == 0 {
			return
		}
		res.Transactions = append(res.Transactions, Transaction{ID: t.ID, Name: name, Category: category, Account: d.walletName(t.Wallet),
			Note: strings.TrimSpace(t.Note), Income: income, Amount: amount, Date: t.Date})
		if !looked[category] {
			looked[category] = true
			icon, color := d.look(t)
			res.Looks = append(res.Looks, Look{Name: category, Icon: icon, Color: color})
		}
	}

	for _, t := range d.txns {
		loan := t.Type == typeLent || t.Type == typeBorrowed
		if loan {
			res.Loans++
		}
		if !t.Paid || t.Date.IsZero() {
			if !loan {
				res.Unpaid++
			}
			continue // for a loan, "not paid" means settled: money out and back cancels
		}
		m := bs.Containing(t.Date)
		if current.Before(m) {
			res.Unpaid++
			continue
		}
		cur := d.currencyOf(t.Wallet)
		fx, ok := d.rate(cur)
		if !ok {
			noRate[cur] = true
			continue
		}
		a := byMonth[m]
		if a == nil {
			a = &acc{map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]map[string]float64{}}
			byMonth[m] = a
		}
		if res.First.IsZero() || t.Date.Before(res.First) {
			res.First = t.Date
		}
		if t.Date.After(res.Last) {
			res.Last = t.Date
		}
		a.wallet[t.Wallet] += t.Amount
		npr := t.Amount * fx
		if g := savings[t.Goal]; g != nil {
			if a.goalWallet[t.Goal] == nil {
				a.goalWallet[t.Goal] = map[string]float64{}
			}
			a.goalWallet[t.Goal][t.Wallet] += t.Amount
			g.Moves[m] += npr
			g.Collected += npr
		}
		switch {
		case loan || t.Loan != "":
			if !loan {
				res.Loans++
			}
			if npr < 0 {
				res.LentOut -= npr
			} else {
				res.Borrowed += npr
			}
			continue
		case t.Category == correctionCategory:
			res.Transfers++
			continue
		}

		catName := d.categoryName(t)
		if n, ok := ruleName[ruleKey{catName, strings.ToLower(clean(t.Name))}]; ok {
			catName = n
		}
		switch {
		case !t.Income || npr < 0:
			a.spend[catName] += -npr
			record(t, catName, false, -npr)
		case d.categories[t.Category].Income:
			a.income[catName] += npr
			record(t, catName, true, npr)
		default:
			a.refunds[catName] += npr // money back in a spending category
			record(t, catName, false, -npr)
		}
	}
	for c := range noRate {
		res.NoRateCurrency = append(res.NoRateCurrency, c)
	}
	sort.Strings(res.NoRateCurrency)
	res.LentOut, res.Borrowed = cents(res.LentOut), cents(res.Borrowed)
	if len(byMonth) == 0 {
		return res
	}

	budget := d.monthlyBudget()
	if budget != nil {
		res.Budget = budget.Amount
		limits := map[string]float64{}
		for id, amt := range budget.Limits {
			if c, ok := d.categories[id]; ok && amt > 0 {
				limits[clean(c.Name)] += amt
			}
		}
		res.Limits = rows(limits)
	}

	balance := map[string]float64{}
	goalBalance := map[string]map[string]float64{}
	for m := bs.Containing(res.First); !bs.Containing(res.Last).Before(m); m = m.Next() {
		out := Month{BS: m}
		var in, spent, saved float64
		if a := byMonth[m]; a != nil {
			for w, v := range a.wallet {
				balance[w] += v
			}
			for g, ws := range a.goalWallet {
				if goalBalance[g] == nil {
					goalBalance[g] = map[string]float64{}
				}
				for w, v := range ws {
					goalBalance[g][w] += v
				}
			}
			for c, v := range a.refunds {
				if a.spend[c] -= v; a.spend[c] < 0 {
					a.income["Refunds"] -= a.spend[c]
					a.spend[c] = 0
				}
			}
			out.Incomes, out.Expenses = rows(a.income), rows(a.spend)
			deposits := map[string]float64{}
			for id := range a.goalWallet {
				if g := savings[id]; g.Moves[m] > 0 {
					deposits[g.Name] += g.Moves[m]
					_, day := m.Range()
					if now.Before(day) {
						day = now
					}
					res.Transactions = append(res.Transactions, Transaction{ID: "goal:" + id + ":" + m.Label(), Name: g.Name, Category: g.Name, Saving: true, Amount: cents(g.Moves[m]), Date: day})
					if !looked[g.Name] {
						looked[g.Name] = true
						res.Looks = append(res.Looks, Look{Name: g.Name, Icon: "🎯", Saving: true})
					}
				}
			}
			out.Deposits = rows(deposits)
		}
		for _, r := range out.Incomes {
			in += r.Amount
		}
		for _, r := range out.Expenses {
			spent += r.Amount
		}
		for _, r := range out.Deposits {
			saved += r.Amount
		}
		var free float64
		out.Accounts, free = d.freeAccounts(balance, goalBalance)
		out.Start = cents(free - in + spent + saved)
		if budget != nil {
			if _, end := m.Range(); !end.Before(budget.Start) {
				out.Budget = cents(budget.Amount)
			}
		}
		res.Months = append(res.Months, out)
	}

	for _, id := range goalOrder {
		g := savings[id]
		g.Collected = cents(math.Max(0, g.Collected))
		res.Goals = append(res.Goals, *g)
	}
	return res
}

// freeAccounts takes each goal's money out of the account holding most of it, then the next, never
// pushing an account below zero.
func (d *Data) freeAccounts(balance map[string]float64, goals map[string]map[string]float64) ([]Account, float64) {
	left := make(map[string]float64, len(balance))
	for w, v := range balance {
		left[w] = v
	}
	ids := make([]string, 0, len(goals))
	for id := range goals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		var need float64 // NPR
		order := make([]string, 0, len(left))
		for w := range left {
			order = append(order, w)
		}
		for w, v := range goals[id] {
			fx, _ := d.rate(d.currencyOf(w))
			need += v * fx
		}
		held := goals[id]
		sort.Slice(order, func(i, j int) bool {
			if held[order[i]] != held[order[j]] {
				return held[order[i]] > held[order[j]]
			}
			return order[i] < order[j]
		})
		for _, w := range order {
			fx, _ := d.rate(d.currencyOf(w))
			if need <= 0 || fx <= 0 || left[w] <= 0 {
				continue
			}
			take := math.Min(need, left[w]*fx)
			left[w] -= take / fx
			need -= take
		}
	}
	var total float64
	out := make([]Account, 0, len(d.wallets))
	seen := map[string]int{}
	for _, w := range d.wallets {
		name := clean(w.Name)
		if name == "" {
			continue
		}
		fx, ok := d.rate(w.Currency)
		if !ok {
			continue
		}
		cur := w.Currency
		if cur == "" {
			cur = home
		}
		amount := cents(left[w.ID])
		total += amount * fx
		if i, dup := seen[strings.ToLower(name)]; dup && out[i].Currency == cur {
			out[i].Amount = cents(out[i].Amount + amount)
			continue
		}
		seen[strings.ToLower(name)] = len(out)
		out = append(out, Account{Name: name, Amount: amount, Currency: cur})
	}
	return out, total
}

// monthlyBudget is the largest budget that repeats every month, in NPR.
func (d *Data) monthlyBudget() *budget {
	var best *budget
	for i := range d.budgets {
		b := d.budgets[i]
		if frequency(b.Every, b.Unit) != "monthly" {
			continue
		}
		fx, ok := d.rate(d.currencyOf(b.Wallet))
		if !ok {
			continue
		}
		limits := map[string]float64{}
		for k, v := range b.Limits {
			limits[k] = v * fx
		}
		b.Amount, b.Limits = b.Amount*fx, limits
		if best == nil || b.Amount > best.Amount {
			best = &b
		}
	}
	return best
}
