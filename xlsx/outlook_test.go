package xlsx

import (
	"math"
	"testing"
)

func months(names []string, spend func(i int) map[string]float64) *WorkbookData {
	w := &WorkbookData{}
	for i := len(names) - 1; i >= 0; i-- {
		w.Months = append(w.Months, sheet(names[i], spend(i), 30000))
	}
	return w
}

var year = []string{"Magh 2082", "Falgun 2082", "Chaitra 2082", "Baisakh 2083", "Jestha 2083", "Ashadh 2083",
	"Shrawan 2083", "Bhadra 2083", "Ashwin 2083", "Kartik 2083", "Mangsir 2083"}

func TestKnownBillsReplaceGuesses(t *testing.T) {
	w := months(year, func(i int) map[string]float64 {
		m := map[string]float64{"Food": 8000}
		if i%3 == 0 {
			m["Internet"] = 1200
		}
		return m
	})
	due := Predict(w, Options{Target: "Poush 2083", Known: []KnownItem{{Name: "internet", Bucket: "Fundamentals", Amount: 1200}, {Name: "Salary", Income: true, Amount: 40000}}})
	if due.PredictedTotalExpense != 9200 || due.PredictedIncome != 40000 {
		t.Fatalf("due: %v income %v", due.PredictedTotalExpense, due.PredictedIncome)
	}
	notDue := Predict(w, Options{Target: "Poush 2083", Known: []KnownItem{{Name: "Internet", Bucket: "Fundamentals", Amount: 0}}})
	if notDue.PredictedTotalExpense != 8000 {
		t.Fatalf("a quarterly bill that is not due must not be forecast: %v", notDue.PredictedTotalExpense)
	}
}

func TestRecommendedBudgetProtectsSavings(t *testing.T) {
	if got := recommendBudget(10000, 30000, 20); got != 10500 {
		t.Fatalf("room to spare: %v", got)
	}
	if got := recommendBudget(29000, 30000, 20); got != 24000 {
		t.Fatalf("must keep 20%% of income: %v", got)
	}
}

func TestOldHabitsAreForgotten(t *testing.T) {
	w := &WorkbookData{}
	for i := 0; i < 30; i++ { // newest first: 13 recent months at 20000, older ones at 1000
		v := 20000.0
		if i >= 13 {
			v = 1000
		}
		w.Months = append(w.Months, sheet("Month", map[string]float64{"Food": v}, 30000))
	}
	p := Predict(w, Options{})
	if p.PredictedTotalExpense != 20000 || p.AverageMonthlyExpense != 20000 || p.MonthsAnalyzed != 13 {
		t.Fatalf("%v %v %d", p.PredictedTotalExpense, p.AverageMonthlyExpense, p.MonthsAnalyzed)
	}
}

func TestProjectMonth(t *testing.T) {
	usual := Predict(months(year, func(i int) map[string]float64 {
		return map[string]float64{"Rent": 10000, "Food": 6000 + 1500*float64(i%2*2-1)}
	}), Options{Target: "Poush 2083"})
	m := MonthlySheet{Month: "Poush 2083", StartingBalance: 2000, TotalNetIncome: 30000, Budget: 18000,
		Expenses: []CategoryExpense{{Category: "Rent", Bucket: "Fundamentals", Amount: 10000}, {Category: "Food", Bucket: "Fundamentals", Amount: 2000}}}
	o := ProjectMonth(m, usual, 30, 21, 20) // day 10
	food := usual.CategoryPredictions[1].PredictedAmount
	if want := 10000 + 2000 + food*20/30; math.Abs(o.Projected-want) > 0.02 {
		t.Fatalf("rent must not be charged twice: projected %v want %v", o.Projected, want)
	}
	if o.Status != "good" || o.Low < o.Spent || o.High < o.Projected {
		t.Fatalf("%+v", o)
	}
	// min(budget left 6000, 32000 - 12000 - 6400 kept back)
	if o.SafeToSpend != 6000 || o.SafePerDay != round2(6000.0/21) {
		t.Fatalf("safe %v per day %v", o.SafeToSpend, o.SafePerDay)
	}
	last := ProjectMonth(m, usual, 30, 1, 20)
	if last.Projected != 12000 || last.Low != last.High {
		t.Fatalf("on the last day the projection is what was spent: %+v", last)
	}
	m.Budget = 11000
	if o := ProjectMonth(m, usual, 30, 21, 20); o.Status != "over" || o.SafeToSpend != 0 {
		t.Fatalf("already past the budget: %+v", o)
	}
	if o := ProjectMonth(MonthlySheet{Month: "Poush 2083", TotalNetIncome: 100}, BudgetPrediction{}, 30, 28, 20); o.Status != "unknown" {
		t.Fatalf("a new account has nothing to judge by: %+v", o)
	}
}

func TestSavingsAccountsAreNotSpendingMoney(t *testing.T) {
	usual := Predict(months(year, func(int) map[string]float64 { return map[string]float64{"Food": 1000} }), Options{Target: "Poush 2083"})
	m := MonthlySheet{Month: "Poush 2083", StartingBalance: 10000, SetAside: 2000}
	if o := ProjectMonth(m, usual, 30, 1, 20); o.Saved != 2000 || o.KeptBack != 0 || o.SafeToSpend != 8000 {
		t.Fatalf("a deposit is saved and leaves less to spend: %+v", o)
	}
	// 500 taken out of savings and spent: what is left does not change.
	m.SetAside, m.Expenses = -500, []CategoryExpense{{Category: "Food", Bucket: "Fundamentals", Amount: 500}}
	if o := ProjectMonth(m, usual, 30, 1, 0); o.Spent != 500 || o.SafeToSpend != 10000 {
		t.Fatalf("%+v", o)
	}
}

func TestOutlookCountsSteadyPayBeforeItArrives(t *testing.T) {
	past := months(year, func(int) map[string]float64 { return map[string]float64{"Food": 15000} })
	for i := range past.Months {
		past.Months[i].TotalNetIncome = 25000
	}
	usual := Predict(past, Options{Target: "Poush 2083"})
	o := ProjectMonth(MonthlySheet{Month: "Poush 2083", StartingBalance: 2000}, usual, 30, 28, 20)
	if o.IncomeToCome != 25000 || o.Limit != 27000 || o.Status != "good" {
		t.Fatalf("to come %v limit %v status %s", o.IncomeToCome, o.Limit, o.Status)
	}
	if o.SafeToSpend > 2000 {
		t.Fatalf("money that has not arrived must not be offered for spending today: %v", o.SafeToSpend)
	}
}

func TestCategoriesAddUpToTheMonth(t *testing.T) {
	// Each odd purchase is rare on its own, but some 6000 of them turns up every month.
	odd := []string{"Shoes", "Repair", "Gift", "Trip", "Doctor", "Phone"}
	w := months(year, func(i int) map[string]float64 {
		return map[string]float64{"Food": 8000, odd[i%len(odd)]: 6000}
	})
	p := Predict(w, Options{Target: "Poush 2083"})
	if math.Abs(p.PredictedTotalExpense-14000) > 200 {
		t.Fatalf("every month cost 14000, forecast %v", p.PredictedTotalExpense)
	}
	var sum float64
	for _, c := range p.CategoryPredictions {
		sum += c.PredictedAmount
	}
	if math.Abs(sum-p.PredictedTotalExpense) > 0.1 {
		t.Fatalf("lines add up to %v, headline says %v", sum, p.PredictedTotalExpense)
	}
}
