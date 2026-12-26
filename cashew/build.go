package cashew

import (
	"masanta-api/bs"
	"math"
	"regexp"
	"slices"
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

// Month is one month rebuilt from the individual transactions, in NPR.
type Month struct {
	Month    bs.Month
	Start    float64 // money free at the start, see Build
	Incomes  []Row
	Expenses []Row // by category; the caller decides which bucket each belongs to
	Deposits []Row // net money set aside per savings goal; below 0 more came out than went in
	Accounts []Account
	Budget   float64 // 0 when the Cashew budget did not exist yet
	Lent     float64 // lent minus borrowed and still open
}

type Transaction struct {
	ID, Name, Category       string
	Kind                     string // expense, income, transfer, lent or borrowed
	Account, ToAccount, Note string
	Goal                     string  // the goal that paid for it, or that an income went to
	Saving                   bool    // money moved into a goal; below 0 it came out
	Listed                   bool    // changes no total: a settled loan or a corrected balance
	Amount                   float64 // negative on an expense means money back
	Date                     time.Time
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
	Places    []Row                // NPR of it in each account
}

type Recurring struct {
	Name      string
	Income    bool
	Amount    float64
	Frequency string // weekly, monthly, quarterly, yearly
	Next      time.Time
}

type Result struct {
	Calendar     bs.Calendar
	Months       []Month // oldest first, no gaps
	Transactions []Transaction
	Looks        []Look
	Goals        []Goal
	// SavingsAccounts look used only for saving.
	SavingsAccounts []string
	Recurring       []Recurring
	Limits          []Row
	Budget          float64
	First, Last     time.Time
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

// rows are the amounts above 0, largest first.
func rows(m map[string]float64) []Row {
	return slices.DeleteFunc(signedRows(m), func(r Row) bool { return r.Amount <= 0 })
}

func signedRows(m map[string]float64) []Row {
	out := make([]Row, 0, len(m))
	for k, v := range m {
		if v = cents(v); v != 0 {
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

// savingsWallets finds accounts used only to put money aside, such as a recurring deposit: nothing was
// ever bought from them, money went in at least twice and more often than out, and at most a tenth of
// it was income (interest). Money tied to a goal says nothing about the account, so it is not looked at.
func (d *Data) savingsWallets(cal bs.Calendar, now time.Time, savings map[string]*Goal) map[string]bool {
	type use struct {
		in, out       int
		total, earned float64
		spent         bool
	}
	uses := map[string]*use{}
	current := bs.Containing(cal, now)
	for _, t := range d.txns {
		if !t.Paid || t.Date.IsZero() || savings[t.Goal] != nil || current.Before(bs.Containing(cal, t.Date)) {
			continue
		}
		u := uses[t.Wallet]
		if u == nil {
			u = &use{}
			uses[t.Wallet] = u
		}
		if t.Amount > 0 {
			u.in++
			u.total += t.Amount
		} else if t.Amount < 0 {
			u.out++
		}
		switch {
		case t.Category == correctionCategory:
		case t.Amount > 0 && d.categories[t.Category].Income:
			u.earned += t.Amount
		default:
			u.spent = true
		}
	}
	out := map[string]bool{}
	for w, u := range uses {
		if !u.spent && u.in >= 2 && u.in > u.out && u.earned <= u.total/10 {
			out[w] = true
		}
	}
	return out
}

// Build turns the transaction list into months of a calendar.
//
//   - Spending and income are ordinary paid transactions. Transfers and balance corrections are neither.
//   - Money lent or borrowed is not spending: an open loan is its own line, a settled one cancels out and
//     is only listed.
//   - What a goal paid for is spending, and the same amount comes out of the goal.
//   - Money in a savings goal still sits in a bank account in Cashew, while this app counts goals
//     separately from accounts. Goal money is therefore taken out of the account balances.
//   - An account that looks used only for saving (see savingsWallets) keeps its balance and is suggested
//     as a savings account; the person decides.
//   - A month's start is worked back from its real closing balance, so "left" always equals the money
//     really there; Cashew's balance corrections end up in the start instead of in income.
//
// Everything in Cashew ends up in Transactions; what changes no total is only Listed.
func (d *Data) Build(cal bs.Calendar, now time.Time) Result {
	res := Result{Calendar: cal}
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

	saving := d.savingsWallets(cal, now, savings)
	for _, w := range d.wallets {
		if name := clean(w.Name); name != "" && saving[w.ID] {
			res.SavingsAccounts = append(res.SavingsAccounts, name)
		}
	}

	type acc struct {
		income, spend, refunds map[string]float64
		wallet                 map[string]float64            // change per wallet, wallet currency
		goalWallet             map[string]map[string]float64 // goal -> wallet -> change, wallet currency
		lent                   float64
	}
	byMonth := map[bs.Month]*acc{}
	noRate := map[string]bool{}
	looked := map[string]bool{}
	current := bs.Containing(cal, now)

	look := func(l Look) {
		if !looked[l.Name] {
			looked[l.Name] = true
			res.Looks = append(res.Looks, l)
		}
	}
	list := func(t txn, x Transaction) {
		if x.Amount = cents(x.Amount); x.Amount == 0 {
			return
		}
		x.ID, x.Date, x.Note = t.ID, t.Date, strings.TrimSpace(t.Note)
		res.Transactions = append(res.Transactions, x)
	}
	goalName := func(t txn) string {
		if g := savings[t.Goal]; g != nil {
			return g.Name
		}
		return ""
	}
	record := func(t txn, category, kind string, amount float64) {
		if cents(amount) == 0 {
			return
		}
		list(t, Transaction{Kind: kind, Name: nameOr(t.Name, category), Category: category, Account: d.walletName(t.Wallet), Goal: goalName(t), Amount: amount})
		icon, color := d.look(t)
		look(Look{Name: category, Icon: icon, Color: color})
	}
	long := d.longLoans()
	recordLoan := func(t txn, npr float64) {
		x := Transaction{Kind: "borrowed", Name: nameOr(loanWord.ReplaceAllString(clean(t.Name), ""), d.categoryName(t)), Account: d.walletName(t.Wallet), Goal: goalName(t), Listed: !t.Paid, Amount: npr}
		lent := t.Type == typeLent
		if l, ok := long[t.Loan]; ok {
			lent, x.Name = l.lent, l.person
		}
		if lent {
			x.Kind, x.Amount = "lent", -npr
		}
		list(t, x)
	}
	partner := d.transfers()
	// recordMove lists transfers and corrected balances.
	recordMove := func(t txn, npr float64) {
		other, paired := partner[t.ID]
		if g := savings[t.Goal]; g != nil {
			// Into the goal from the account at the other end, or out of it to there.
			x := Transaction{Kind: "expense", Saving: true, Name: nameOr(t.Name, g.Name), Category: g.Name, Amount: npr}
			if paired && savings[other.Goal] == nil {
				x.Account = d.walletName(other.Wallet)
			}
			list(t, x)
			look(Look{Name: g.Name, Icon: "🎯", Saving: true})
			return
		}
		if paired {
			if npr < 0 && savings[other.Goal] == nil {
				list(t, Transaction{Kind: "transfer", Name: "Transfer", Account: d.walletName(t.Wallet), ToAccount: d.walletName(other.Wallet), Amount: -t.Amount})
			}
			return
		}
		x := Transaction{Kind: "transfer", Name: nameOr(t.Name, "Balance corrected"), Listed: true, Amount: math.Abs(npr)}
		if npr > 0 {
			x.ToAccount = d.walletName(t.Wallet)
		} else {
			x.Account = d.walletName(t.Wallet)
		}
		list(t, x)
	}

	for _, t := range d.txns {
		loan := t.Type == typeLent || t.Type == typeBorrowed
		if loan {
			res.Loans++
		}
		if !t.Paid || t.Date.IsZero() {
			if !loan {
				res.Unpaid++
			} else if fx, ok := d.rate(d.currencyOf(t.Wallet)); ok && !t.Date.IsZero() && !t.Date.After(now) {
				recordLoan(t, t.Amount*fx) // "not paid" means settled: money out and back cancels
			}
			continue
		}
		m := bs.Containing(cal, t.Date)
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
			a = &acc{map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]float64{}, map[string]map[string]float64{}, 0}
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
			a.lent -= npr
			recordLoan(t, npr)
			if npr < 0 {
				res.LentOut -= npr
			} else {
				res.Borrowed += npr
			}
			continue
		case t.Category == correctionCategory:
			res.Transfers++
			recordMove(t, npr)
			continue
		}

		catName := d.categoryName(t)
		if n, ok := ruleName[ruleKey{catName, strings.ToLower(clean(t.Name))}]; ok {
			catName = n
		}
		switch {
		case !t.Income || npr < 0:
			a.spend[catName] += -npr
			record(t, catName, "expense", -npr)
		case d.categories[t.Category].Income:
			a.income[catName] += npr
			record(t, catName, "income", npr)
		default:
			a.refunds[catName] += npr // money back in a spending category
			record(t, catName, "expense", -npr)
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
	for m := bs.Containing(cal, res.First); !bs.Containing(cal, res.Last).Before(m); m = m.Next() {
		out := Month{Month: m}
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
				deposits[savings[id].Name] += savings[id].Moves[m]
			}
			out.Deposits = signedRows(deposits)
			out.Lent = cents(a.lent)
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
		var taken map[string]map[string]float64
		out.Accounts, taken, free = d.freeAccounts(balance, goalBalance)
		out.Start = cents(free - in + spent + saved + out.Lent)
		for id, g := range savings {
			g.Places = rows(taken[id])
		}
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

type longLoan struct {
	person string
	lent   bool
}

// longLoans are loans paid back in parts, by id. The first payment says which way the money went.
func (d *Data) longLoans() map[string]longLoan {
	out := map[string]longLoan{}
	first := map[string]time.Time{}
	for _, t := range d.txns {
		if at, seen := first[t.Loan]; t.Loan == "" || t.Amount == 0 || (seen && !t.Date.Before(at)) {
			continue
		}
		first[t.Loan] = t.Date
		for _, g := range d.goals {
			if g.ID == t.Loan {
				out[t.Loan] = longLoan{nameOr(g.Name, "Loan"), t.Amount < 0}
			}
		}
	}
	return out
}

var loanWord = regexp.MustCompile(`(?i)\s+(lent|lend|loan|borrow|borrowed)$`)

func nameOr(name, fallback string) string {
	if name = clean(name); name != "" {
		return name
	}
	return fallback
}

// looseGap is the longest time between the two halves of a transfer that Cashew did not link.
const looseGap = 12 * time.Hour

// transfers finds the other half of each transfer. Cashew stores one as two corrections, and only the one
// that takes the money out names the other. Some were typed as two corrections without any link; those are
// matched when the same amount left one account and reached another within hours.
func (d *Data) transfers() map[string]txn {
	byID := make(map[string]txn, len(d.txns))
	for _, t := range d.txns {
		byID[t.ID] = t
	}
	partner := map[string]txn{}
	var out, in []txn
	for _, t := range d.txns {
		if other, ok := byID[t.Pair]; ok && t.Pair != "" && t.Paid && other.Paid && t.Category == correctionCategory && other.Category == correctionCategory {
			partner[t.ID], partner[other.ID] = other, t
		}
	}
	for _, t := range d.txns {
		if _, linked := partner[t.ID]; linked || t.Category != correctionCategory || !t.Paid || t.Date.IsZero() {
			continue
		}
		if t.Amount < 0 {
			out = append(out, t)
		} else if t.Amount > 0 {
			in = append(in, t)
		}
	}
	type match struct {
		out, in txn
		gap     time.Duration
	}
	var matches []match
	for _, o := range out {
		for _, i := range in {
			gap := i.Date.Sub(o.Date).Abs()
			if gap <= looseGap && i.Wallet != o.Wallet && math.Abs(i.Amount+o.Amount) < 0.005 && d.currencyOf(i.Wallet) == d.currencyOf(o.Wallet) {
				matches = append(matches, match{o, i, gap})
			}
		}
	}
	sort.SliceStable(matches, func(a, b int) bool {
		return matches[a].gap < matches[b].gap || (matches[a].gap == matches[b].gap && matches[a].out.ID < matches[b].out.ID)
	})
	for _, m := range matches {
		_, usedOut := partner[m.out.ID]
		_, usedIn := partner[m.in.ID]
		if !usedOut && !usedIn {
			partner[m.out.ID], partner[m.in.ID] = m.in, m.out
		}
	}
	return partner
}

// freeAccounts takes each goal's money out of the account holding most of it, then the next, never
// pushing an account below zero. The second result is the NPR taken per goal and account name.
func (d *Data) freeAccounts(balance map[string]float64, goals map[string]map[string]float64) ([]Account, map[string]map[string]float64, float64) {
	left := make(map[string]float64, len(balance))
	for w, v := range balance {
		left[w] = v
	}
	ids := make([]string, 0, len(goals))
	for id := range goals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	taken := map[string]map[string]float64{}
	for _, id := range ids {
		taken[id] = map[string]float64{}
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
			taken[id][d.walletName(w)] += take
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
	return out, taken, total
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
