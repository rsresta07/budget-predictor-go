package xlsx

import (
	"math"
	"testing"
)

func sheet(name string, amts map[string]float64, income float64) MonthlySheet {
	m := MonthlySheet{Month: name, TotalNetIncome: income}
	for cat, a := range amts {
		m.Expenses = append(m.Expenses, CategoryExpense{Category: cat, Bucket: "Fundamentals", Amount: a})
	}
	return m
}

// newest first, like the workbook
func wb(rows ...float64) *WorkbookData {
	w := &WorkbookData{}
	for i := len(rows) - 1; i >= 0; i-- {
		w.Months = append(w.Months, sheet("Kartik 2083", map[string]float64{"Rent": rows[i]}, 50000))
	}
	return w
}

func TestConstantSeriesIsExactAndConfident(t *testing.T) {
	p := PredictNextMonth(wb(10000, 10000, 10000, 10000, 10000, 10000))
	c := p.CategoryPredictions[0]
	if c.PredictedAmount != 10000 || c.Confidence != "high" {
		t.Fatalf("got %+v", c)
	}
	if c.Low != 10000 || c.High != 10000 {
		t.Fatalf("range should collapse for a flat series: %+v", c)
	}
	if p.AccuracyPct == nil || *p.AccuracyPct < 99 {
		t.Fatalf("accuracy %v", p.AccuracyPct)
	}
}

func TestTrendIsPickedForGrowth(t *testing.T) {
	vals := []float64{1000, 1200, 1400, 1600, 1800, 2000, 2200}
	f := chooseForecaster(vals)
	if f.name != "trend" {
		t.Fatalf("picked %q for steady growth", f.name)
	}
	if got := f.run(vals); got < 2250 {
		t.Fatalf("trend forecast %v should continue the climb", got)
	}
}

func TestOccasionalCategoryIsNotOverstated(t *testing.T) {
	vals := []float64{0, 0, 5000, 0, 0, 0, 5000, 0}
	got := intermittent(vals)
	if math.Abs(got-1250) > 0.01 { // 2 of 8 months x 5000
		t.Fatalf("intermittent = %v", got)
	}
	if f := chooseForecaster(vals); f.run(vals) > 3000 {
		t.Fatalf("%s forecast %v is too high for a 1-in-4 category", f.name, f.run(vals))
	}
}

func TestSpikeIsDamped(t *testing.T) {
	vals := []float64{1000, 1000, 1000, 9000, 1000, 1000}
	if got := ewma(vals); got > 1700 {
		t.Fatalf("one-off spike leaked into the forecast: %v", got)
	}
}

func TestShortHistoryIsLowConfidence(t *testing.T) {
	p := PredictNextMonth(wb(8000, 9000))
	c := p.CategoryPredictions[0]
	if c.Confidence != "low" || p.AccuracyPct != nil {
		t.Fatalf("got %+v acc=%v", c, p.AccuracyPct)
	}
	if c.High <= c.PredictedAmount {
		t.Fatalf("a short history must show a wide range: %+v", c)
	}
}

func TestBacktestNeverBeatsWorseThanDefault(t *testing.T) {
	// The chosen method must not have a larger backtest error than the default one.
	vals := []float64{900, 1500, 800, 1700, 1000, 1600, 950, 1550}
	f := chooseForecaster(vals)
	if meanAbs(walkForwardErrors(vals, f)) > meanAbs(walkForwardErrors(vals, forecasters[0]))+1e-9 {
		t.Fatalf("%s is worse than the default on its own history", f.name)
	}
}

func TestSavingsBucketIsNotSpending(t *testing.T) {
	w := &WorkbookData{}
	for i := 0; i < 4; i++ {
		m := MonthlySheet{Month: "Kartik 2083", TotalNetIncome: 30000}
		m.Expenses = []CategoryExpense{
			{Category: "Rent", Bucket: "Fundamentals", Amount: 10000},
			{Category: "Movies", Bucket: "Fun Bucket", Amount: 4000},
			{Category: "Emergency Fund", Bucket: "Future You", Amount: 20000},
		}
		w.Months = append(w.Months, m)
	}
	p := PredictNextMonth(w)
	if p.ProjectedSavings != 16000 { // 30000 - 10000 - 4000
		t.Fatalf("projected savings = %v", p.ProjectedSavings)
	}
	if p.PredictedTotalExpense != 14000 || p.PredictedSavings != 20000 {
		t.Fatalf("expense %v savings %v", p.PredictedTotalExpense, p.PredictedSavings)
	}
	if p.AverageMonthlyExpense != 14000 {
		t.Fatalf("average expense %v", p.AverageMonthlyExpense)
	}
}

func TestIncomeIsForecastWithRange(t *testing.T) {
	w := &WorkbookData{}
	for _, inc := range []float64{30000, 25000, 28000, 26000, 27000, 25000} { // newest first
		w.Months = append(w.Months, sheet("Kartik 2083", map[string]float64{"Rent": 10000}, inc))
	}
	p := PredictNextMonth(w)
	if p.PredictedIncome < 24000 || p.PredictedIncome > 30000 {
		t.Fatalf("predicted income %v", p.PredictedIncome)
	}
	if p.LowIncome > p.PredictedIncome || p.HighIncome < p.PredictedIncome || p.IncomeMethod == "" || p.IncomeConfidence == "" {
		t.Fatalf("bad income range: %+v", p)
	}
	if want := round2(p.PredictedIncome - 10000); p.ProjectedSavings != want {
		t.Fatalf("projected savings %v want %v", p.ProjectedSavings, want)
	}
}
