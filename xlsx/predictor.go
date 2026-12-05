package xlsx

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

const futureBucket = "Future You"

type catKey struct {
	category string
	bucket   string
}

type CategoryPrediction struct {
	Category        string  `json:"category"`
	Bucket          string  `json:"bucket"`
	PredictedAmount float64 `json:"predicted_amount"`
	AverageAmount   float64 `json:"average_amount"`
	LastMonthAmount float64 `json:"last_month_amount"`
	Trend           string  `json:"trend"` // "up", "down", "stable"
	// Low and High bracket the likely range (about 80%), from how far past forecasts missed.
	Low  float64 `json:"low"`
	High float64 `json:"high"`
	// Confidence is "high", "medium" or "low", from how much history there is and how well it forecast itself.
	Confidence string `json:"confidence"`
	// Method is the forecaster that backtested best for this category.
	Method string `json:"method"`
}

type BucketSummary struct {
	Bucket          string  `json:"bucket"`
	PredictedAmount float64 `json:"predicted_amount"`
	RecommendedPct  float64 `json:"recommended_pct"`
	PredictedPct    float64 `json:"predicted_pct"`
}

type BudgetPrediction struct {
	NextMonth             string               `json:"next_month"`
	PredictedTotalExpense float64              `json:"predicted_total_expense"`
	AverageMonthlyExpense float64              `json:"average_monthly_expense"`
	AverageMonthlyIncome  float64              `json:"average_monthly_income"`
	RecommendedBudget     float64              `json:"recommended_budget"`
	ProjectedSavings      float64              `json:"projected_savings"`
	BucketBreakdown       []BucketSummary      `json:"bucket_breakdown"`
	CategoryPredictions   []CategoryPrediction `json:"category_predictions"`
	// PredictedSavings is the Future You bucket (goal deposits); it is not part of PredictedTotalExpense.
	PredictedSavings float64 `json:"predicted_savings"`
	MonthsAnalyzed   int     `json:"months_analyzed"`
	// Range for the total, and how close past total forecasts landed (nil until 4 months exist).
	LowTotalExpense  float64  `json:"low_total_expense"`
	HighTotalExpense float64  `json:"high_total_expense"`
	AccuracyPct      *float64 `json:"accuracy_pct"`
}

var nepaliCycle = [12]string{
	"Baisakh", "Jestha", "Ashadh",
	"Shrawan", "Bhadra", "Ashwin",
	"Kartik", "Mangsir", "Poush",
	"Magh", "Falgun", "Chaitra",
}

var nepaliCycleIndex = map[string]int{
	"baisakh": 0, "baishakh": 0, "vaisakh": 0,
	"jestha": 1, "jetha": 1,
	"ashadh": 2, "assar": 2, "asar": 2, "ashad": 2,
	"shrawan": 3, "shawan": 3, "sawan": 3, "shravan": 3,
	"bhadra": 4, "bhadau": 4,
	"ashwin": 5, "asoj": 5, "ashoj": 5,
	"kartik":  6,
	"mangsir": 7, "marga": 7, "margasirsha": 7,
	"poush": 8, "pus": 8, "paush": 8,
	"magh":   9,
	"falgun": 10, "phalgun": 10,
	"chaitra": 11, "chait": 11,
}

func inferNextNepaliMonth(latestName string) string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(latestName)))
	idx := -1
	year := 0
	for _, f := range fields {
		if i, ok := nepaliCycleIndex[f]; ok && idx == -1 {
			idx = i
		} else if y, err := strconv.Atoi(f); err == nil && y >= 2000 && y <= 2200 {
			year = y
		}
	}
	if idx == -1 {
		return "Next Month"
	}
	nextIdx := (idx + 1) % 12
	if nextIdx == 0 && year > 0 {
		year++
	}
	if year > 0 {
		return nepaliCycle[nextIdx] + " " + strconv.Itoa(year)
	}
	return nepaliCycle[nextIdx]
}

func medianFloat64(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 0 {
		return (cp[mid-1] + cp[mid]) / 2
	}
	return cp[mid]
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// PredictNextMonth computes an outlier-damped exponentially weighted moving average (EWMA)
// forecast across active chronological monthly sheets using default 40/40/20 goals.
func PredictNextMonth(wb *WorkbookData) BudgetPrediction {
	return PredictNextMonthWithGoals(wb, 40, 40, 20)
}

// PredictNextMonthWithGoals computes the forecast using custom Fundamentals / Fun / Future goal percentages.
func PredictNextMonthWithGoals(wb *WorkbookData, fundPct, funPct, futurePct float64) BudgetPrediction {
	if fundPct+funPct+futurePct <= 0 {
		fundPct, funPct, futurePct = 40, 40, 20
	}
	empty := BudgetPrediction{
		NextMonth:           "Next Month",
		BucketBreakdown:     []BucketSummary{},
		CategoryPredictions: []CategoryPrediction{},
	}
	if wb == nil || len(wb.Months) == 0 {
		return empty
	}

	// Reverse copy so index 0 is oldest, len-1 is newest, skipping completely empty months
	// (e.g. a newly initialized current month with no expenses or income yet).
	var chrono []MonthlySheet
	for i := len(wb.Months) - 1; i >= 0; i-- {
		m := wb.Months[i]
		if len(m.Expenses) > 0 || m.TotalExpense > 0 || m.TotalNetIncome > 0 {
			chrono = append(chrono, m)
		}
	}

	nextLabel := inferNextNepaliMonth(wb.Months[0].Month)
	n := len(chrono)
	if n == 0 {
		empty.NextMonth = nextLabel
		return empty
	}

	// Collect per-category series across active months
	series := make(map[catKey][]float64)
	for idx, m := range chrono {
		for _, exp := range m.Expenses {
			k := catKey{category: exp.Category, bucket: exp.Bucket}
			if _, ok := series[k]; !ok {
				series[k] = make([]float64, n)
			}
			series[k][idx] += exp.Amount
		}
	}

	catPreds := make([]CategoryPrediction, 0, len(series))
	bucketTotals := map[string]float64{
		"Fundamentals": 0,
		"Fun Bucket":   0,
		"Future You":   0,
	}

	const decay = 0.65 // weight multiplier per step back in time (~35% EWMA alpha)
	chosen := make(map[catKey]forecaster, len(series))
	var lowTotal, highTotal float64
	for k, vals := range series {
		var sum float64
		for _, v := range vals {
			sum += v
		}
		f := chooseForecaster(vals)
		chosen[k] = f
		pred := f.run(vals)
		avg := sum / float64(n)
		last := vals[n-1]

		trend := "stable"
		if avg > 0 {
			if pred > avg*1.05 {
				trend = "up"
			} else if pred < avg*0.95 {
				trend = "down"
			}
		} else if pred > 0 {
			trend = "up"
		}

		low, high, conf := forecastRange(vals, f, pred)
		if k.bucket != futureBucket {
			lowTotal += low
			highTotal += high
		}
		pred = round2(pred)

		catPreds = append(catPreds, CategoryPrediction{
			Category:        k.category,
			Bucket:          k.bucket,
			PredictedAmount: pred,
			AverageAmount:   round2(avg),
			LastMonthAmount: round2(last),
			Trend:           trend,
			Low:             round2(low),
			High:            round2(high),
			Confidence:      conf,
			Method:          f.name,
		})
		bucketTotals[k.bucket] += pred
	}

	sort.Slice(catPreds, func(i, j int) bool {
		return catPreds[i].PredictedAmount > catPreds[j].PredictedAmount
	})

	// Future You is money set aside, not spending: it is reported on its own and kept out of the
	// expense total, the budget and the range. Bucket percentages still use the whole plan.
	var totalPred, totalExp float64
	planTotal := bucketTotals[futureBucket]
	for _, b := range []string{"Fundamentals", "Fun Bucket"} {
		totalPred += bucketTotals[b]
		planTotal += bucketTotals[b]
	}
	savings := bucketTotals[futureBucket]

	var incSum, incWeightTotal float64
	var incCount int
	for i, m := range chrono {
		var monthExp float64 // spending only; Future You deposits are savings
		for _, e := range m.Expenses {
			if e.Bucket != futureBucket {
				monthExp += e.Amount
			}
		}
		totalExp += monthExp
		if m.TotalNetIncome > 0 {
			w := math.Pow(decay, float64(n-1-i))
			incSum += m.TotalNetIncome * w
			incWeightTotal += w
			incCount++
		}
	}

	avgInc := 0.0
	if incCount > 0 && incWeightTotal > 0 {
		avgInc = round2(incSum / incWeightTotal)
	}
	spendSeries := make(map[catKey][]float64, len(series))
	for k, v := range series {
		if k.bucket != futureBucket {
			spendSeries[k] = v
		}
	}
	accuracy, spread := backtestTotal(spendSeries, chosen, n)
	lowTotal, highTotal = totalRange(lowTotal, highTotal, totalPred, spread)
	avgExp := round2(totalExp / float64(n))
	totalPred = round2(totalPred)

	recommendedPct := map[string]float64{
		"Fundamentals": fundPct,
		"Fun Bucket":   funPct,
		"Future You":   futurePct,
	}
	buckets := make([]BucketSummary, 0, 3)
	for _, b := range []string{"Fundamentals", "Fun Bucket", "Future You"} {
		amt := round2(bucketTotals[b])
		pct := 0.0
		// The 40/40/20-style goals are shares of income; fall back to the plan total with no income on record.
		if avgInc > 0 {
			pct = round2((amt / avgInc) * 100)
		} else if planTotal > 0 {
			pct = round2((amt / planTotal) * 100)
		}
		buckets = append(buckets, BucketSummary{
			Bucket:          b,
			PredictedAmount: amt,
			RecommendedPct:  recommendedPct[b],
			PredictedPct:    pct,
		})
	}

	return BudgetPrediction{
		NextMonth:             nextLabel,
		PredictedTotalExpense: totalPred,
		AverageMonthlyExpense: avgExp,
		AverageMonthlyIncome:  avgInc,
		RecommendedBudget:     round2(totalPred * 1.05),
		// Future You is money set aside, so only Fundamentals and Fun count against income.
		ProjectedSavings:    round2(avgInc - bucketTotals["Fundamentals"] - bucketTotals["Fun Bucket"]),
		BucketBreakdown:     buckets,
		CategoryPredictions: catPreds,
		MonthsAnalyzed:      n,
		PredictedSavings:    round2(savings),
		LowTotalExpense:     round2(lowTotal),
		HighTotalExpense:    round2(highTotal),
		AccuracyPct:         accuracy,
	}
}
