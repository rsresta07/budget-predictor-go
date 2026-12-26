package xlsx

import (
	"math"
	"strconv"
	"testing"
)

// run builds months from Baisakh of the first year on, newest first, spending what cost says.
func run(firstYear, n int, cost func(i int) map[string]float64) *WorkbookData {
	w := &WorkbookData{}
	for i := n - 1; i >= 0; i-- {
		w.Months = append(w.Months, sheet(nepaliCycle[i%12]+" "+strconv.Itoa(firstYear+i/12), cost(i), 50000))
	}
	return w
}

func predicted(p BudgetPrediction, category string) CategoryPrediction {
	for _, c := range p.CategoryPredictions {
		if c.Category == category {
			return c
		}
	}
	return CategoryPrediction{}
}

func TestSeasonNeedsTwoComparableYears(t *testing.T) {
	fees := func(i int) map[string]float64 {
		m := map[string]float64{"Food": 10000 + float64(i%3)*600, "School": 1000 + float64(i%2)*100}
		if i%12 == 0 {
			m["School"] = 3000 // every Baisakh
		}
		return m
	}
	two := Predict(run(2081, 24, fees), Options{Target: "Baisakh 2083"})
	if f := predicted(two, "School").SeasonalFactor; f != 0 {
		// The first Baisakh has nothing before it to compare with.
		t.Fatalf("one usable year must not count, factor %v", f)
	}
	three := Predict(run(2080, 36, fees), Options{Target: "Baisakh 2083"})
	if c := predicted(three, "School"); c.SeasonalFactor <= 1.2 || c.PredictedAmount < 1300 {
		t.Fatalf("two years of school fees should lift Baisakh: %+v", c)
	}
	if c := predicted(three, "Food"); c.SeasonalFactor != 0 {
		t.Fatalf("food does not follow the season: %+v", c)
	}
	small := Predict(run(2080, 36, func(i int) map[string]float64 {
		m := fees(i)
		if i < 24 {
			for k := range m {
				m[k] /= 10 // hardly anything written down back then
			}
		}
		return m
	}), Options{Target: "Baisakh 2083"})
	if c := predicted(small, "School"); c.SeasonalFactor != 0 {
		t.Fatalf("years on another scale must not count: %+v", c)
	}
}

func festivalYears(n int, small bool) *WorkbookData {
	w := run(2082, n, func(i int) map[string]float64 {
		m := map[string]float64{"Food": 20000}
		if i%12 == 6 {
			m["Gifts"] = 15000
		}
		if small && i < 12 {
			m["Food"] = 1000
		}
		return m
	})
	for i := range w.Months {
		if idx, _ := monthIndexOf(w.Months[i].Month); idx == 6 {
			w.Months[i].Festive = 1
		}
	}
	return w
}

func TestFestivalDoesNotInflateTheNextMonth(t *testing.T) {
	p := Predict(festivalYears(7, false), Options{Target: "Mangsir 2082"})
	if math.Abs(p.PredictedTotalExpense-20000) > 1 || math.Abs(p.AverageMonthlyExpense-20000) > 1 {
		t.Fatalf("Kartik leaked into Mangsir: %v, usual %v", p.PredictedTotalExpense, p.AverageMonthlyExpense)
	}
	if p.FestivalLeftOut != 2500 { // 15000 over six months
		t.Fatalf("left out %v", p.FestivalLeftOut)
	}
}

func TestFestivalIsLearnedAndMovesWithTheMoon(t *testing.T) {
	// Last year the season was in Kartik; this year two thirds of it is in Ashwin.
	p := Predict(festivalYears(17, false), Options{Target: "Ashwin 2083", Festive: 0.66, Festival: "Dashain"})
	if want := 0.66 * 15000 / 2; math.Abs(p.FestivalExtra-want) > 1 {
		t.Fatalf("extra %v want %v", p.FestivalExtra, want)
	}
	if math.Abs(p.PredictedTotalExpense-20000-p.FestivalExtra) > 1 || p.Festival != "Dashain" {
		t.Fatalf("total %v extra %v", p.PredictedTotalExpense, p.FestivalExtra)
	}
	if g := predicted(p, "Gifts").PredictedAmount; g < 4000 {
		t.Fatalf("the extra belongs to gifts, got %v", g)
	}
	if p := Predict(festivalYears(17, true), Options{Target: "Ashwin 2083", Festive: 0.66}); p.FestivalExtra != 0 {
		t.Fatalf("a season on another scale taught %v", p.FestivalExtra)
	}
}

func TestPlannedCostIsAddedOnceAndNeverRepeats(t *testing.T) {
	w := run(2082, 8, func(i int) map[string]float64 { return map[string]float64{"Food": 20000} })
	plan := []PlannedItem{{"Travel", "Fun Bucket", 9000}, {"Food", "Fundamentals", 1000}}
	p := Predict(w, Options{Target: "Poush 2082", Planned: plan})
	if p.PredictedTotalExpense != 30000 || p.PlannedTotal != 10000 || predicted(p, "Travel").Planned != 9000 {
		t.Fatalf("%v %v", p.PredictedTotalExpense, p.PlannedTotal)
	}
	if p.LowTotalExpense < 29000 {
		t.Fatalf("a plan is certain, low = %v", p.LowTotalExpense)
	}
	// This month: half gone, half the food spent, the trip still to come in full.
	m := sheet("Poush 2082", map[string]float64{"Food": 10000}, 50000)
	o := ProjectMonth(m, p, 30, 16, 20)
	if math.Abs(o.Projected-30000) > 1 || o.Planned != 10000 {
		t.Fatalf("outlook %v planned %v", o.Projected, o.Planned)
	}
	if want := 50000 - 10000 - 10000 - 10000.0; o.SafeToSpend != want { // spent, kept for savings, planned
		t.Fatalf("safe %v want %v", o.SafeToSpend, want)
	}
	// Paid: the month after goes back to normal.
	paid := sheet("Poush 2082", map[string]float64{"Food": 20000}, 50000)
	paid.Expenses = append(paid.Expenses, CategoryExpense{Category: "Travel", Bucket: "Fun Bucket", Amount: 9000})
	paid.OneOffs = []CategoryExpense{{Category: "Travel", Bucket: "Fun Bucket", Amount: 9000}}
	w.Months = append([]MonthlySheet{paid}, w.Months...)
	if p := Predict(w, Options{Target: "Magh 2082"}); p.PredictedTotalExpense != 20000 || p.AverageMonthlyExpense != 20000 {
		t.Fatalf("the trip came back: %v, usual %v", p.PredictedTotalExpense, p.AverageMonthlyExpense)
	}
	if p := Predict(nil, Options{}); p.PredictedTotalExpense != 0 {
		t.Fatal("nothing in, nothing out")
	}
	if p := Predict(&WorkbookData{}, Options{Planned: plan}); p.PredictedTotalExpense != 10000 {
		t.Fatalf("a plan counts without history too: %v", p.PredictedTotalExpense)
	}
}

// The same money must give the same forecast whatever the months are called.
func TestEnglishMonthsForecastLikeNepaliOnes(t *testing.T) {
	cost := func(i int) map[string]float64 {
		m := map[string]float64{"Food": 20000 + float64(i%3)*500}
		if i%12 == 9 {
			m["Heating"] = 6000
		} else {
			m["Heating"] = 2000
		}
		return m
	}
	nepali, english := run(2081, 33, cost), run(2081, 33, cost)
	for i := range english.Months {
		idx, _ := monthIndexOf(english.Months[i].Month)
		english.Months[i].Month = englishCycle[idx] + " " + strconv.Itoa(yearOf(english.Months[i].Month)-57)
	}
	a, b := Predict(nepali, Options{}), Predict(english, Options{})
	if a.NextMonth != "Magh 2083" || b.NextMonth != "October 2026" {
		t.Fatalf("next: %q %q", a.NextMonth, b.NextMonth)
	}
	if x, y := predicted(a, "Heating"), predicted(b, "Heating"); x.SeasonalFactor == 0 || math.Abs(x.SeasonalFactor-y.SeasonalFactor) > 0.001 || math.Abs(x.PredictedAmount-y.PredictedAmount) > 0.02 {
		t.Fatalf("%+v\n%+v", x, y)
	}
	if next := inferNextMonth("December 2026"); next != "January 2027" {
		t.Fatalf("after December: %q", next)
	}
}
