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
	// SeasonalFactor is the adjustment applied because this month of the year stood out the same way in both
	// of the last two years; 0 means none was made.
	SeasonalFactor float64 `json:"seasonal_factor"`
	// KnownBill: the amount comes from a recurring rule, not from a guess.
	KnownBill bool `json:"known_bill"`
	// Planned is the part of PredictedAmount that comes from one-time costs the person planned.
	Planned float64 `json:"planned"`
	// Months is how many of the analysed months had this category.
	Months int `json:"months"`
}

// KnownItem is a recurring bill or income and what it comes to in the month being forecast
// (0 when it is not due that month, e.g. a quarterly bill).
type KnownItem struct {
	Name   string
	Bucket string
	Income bool
	Amount float64
}

// PlannedItem is a one-time cost expected in the month being forecast.
type PlannedItem struct {
	Category string
	Bucket   string
	Amount   float64
}

// HistoryPoint is a past month, with what this forecaster would have said before it started.
type HistoryPoint struct {
	Month     string   `json:"month"`
	Spent     float64  `json:"spent"`
	Saved     float64  `json:"saved"`
	Income    float64  `json:"income"`
	Predicted *float64 `json:"predicted"` // nil when there was too little history to forecast it
}

// Options tune a forecast.
type Options struct {
	Target                     string // month to forecast, e.g. "Magh 2083"; empty = after the newest sheet
	FundPct, FunPct, FuturePct float64
	Known                      []KnownItem
	Current                    *MonthlySheet // the month in progress; only its income is used
	Planned                    []PlannedItem
	Festive                    float64 // share of the Dashain and Tihar days in the target month
	Festival                   string  // what to call them, "" for none
}

const (
	// historyWindow is how far back the level of a category looks. Festivals and the time of year look
	// at everything there is. Older habits (another job, student days) would only distort today's.
	historyWindow = 13
	// usualWindow is what "usual" means to a person: the last half year.
	usualWindow = 6
	// historyShown is how many past months are returned for the chart.
	historyShown = 6
)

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
	// Income is what regular pay comes to now (see expectedIncome), not an average.
	PredictedIncome  float64  `json:"predicted_income"`
	LowIncome        float64  `json:"low_income"`
	HighIncome       float64  `json:"high_income"`
	IncomeConfidence string   `json:"income_confidence"`
	IncomeMethod     string   `json:"income_method"`
	IncomeSteady     bool     `json:"income_steady"` // the same pay every month, so it can be stated plainly
	LowTotalExpense  float64  `json:"low_total_expense"`
	HighTotalExpense float64  `json:"high_total_expense"`
	AccuracyPct      *float64 `json:"accuracy_pct"`
	// Shortfall is how much expected spending exceeds expected income (0 when it does not).
	Shortfall float64        `json:"shortfall"`
	History   []HistoryPoint `json:"history"`
	// Festival names the festival in this month; FestivalExtra is what it adds, from past seasons (0
	// while there is none to learn from). FestivalLeftOut is what past festivals would have added to an
	// ordinary month had they been counted in the average.
	Festival        string  `json:"festival"`
	FestivalExtra   float64 `json:"festival_extra"`
	FestivalLeftOut float64 `json:"festival_left_out"`
	// PlannedTotal is the part of PredictedTotalExpense that comes from planned one-time costs.
	PlannedTotal float64 `json:"planned_total"`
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

var englishCycle = [12]string{
	"January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}

// monthIndexOf finds the month in a label: 0 to 11 for Nepali ones, 12 to 23 for English ones, so the two
// never count as the same time of year.
func monthIndexOf(label string) (int, bool) {
	for _, f := range strings.Fields(strings.ToLower(label)) {
		if i, ok := nepaliCycleIndex[f]; ok {
			return i, true
		}
		for i, name := range englishCycle {
			if f == strings.ToLower(name) {
				return 12 + i, true
			}
		}
	}
	return 0, false
}

func inferNextMonth(latestName string) string {
	idx, ok := monthIndexOf(latestName)
	if !ok {
		return "Next Month"
	}
	names := nepaliCycle
	if idx >= 12 {
		names, idx = englishCycle, idx-12
	}
	year, next := yearOf(latestName), (idx+1)%12
	if year == 0 {
		return names[next]
	}
	if next == 0 {
		year++
	}
	return names[next] + " " + strconv.Itoa(year)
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
	return Predict(wb, Options{FundPct: fundPct, FunPct: funPct, FuturePct: futurePct})
}

// Predict forecasts one month from the finished months in wb (newest first).
func Predict(wb *WorkbookData, opt Options) BudgetPrediction {
	if opt.FundPct+opt.FunPct+opt.FuturePct <= 0 {
		opt.FundPct, opt.FunPct, opt.FuturePct = 40, 40, 20
	}
	out := BudgetPrediction{
		NextMonth:           opt.Target,
		BucketBreakdown:     []BucketSummary{},
		CategoryPredictions: []CategoryPrediction{},
		History:             []HistoryPoint{},
	}
	if out.NextMonth == "" {
		out.NextMonth = "Next Month"
		if wb != nil && len(wb.Months) > 0 {
			out.NextMonth = inferNextMonth(wb.Months[0].Month)
		}
	}
	if wb == nil {
		return out
	}

	// Oldest first, skipping completely empty months (e.g. a month that has only just been created).
	var chrono []MonthlySheet
	for i := len(wb.Months) - 1; i >= 0; i-- {
		m := wb.Months[i]
		if len(m.Expenses) > 0 || m.TotalExpense > 0 || m.TotalNetIncome > 0 {
			chrono = append(chrono, m)
		}
	}
	all := chrono
	if len(chrono) > historyWindow {
		chrono = chrono[len(chrono)-historyWindow:]
	}
	n := len(chrono)
	if n == 0 {
		// Nothing to learn from yet, but what is planned is known.
		for _, p := range opt.Planned {
			if p.Bucket != futureBucket && p.Amount > 0 {
				a := round2(p.Amount)
				out.CategoryPredictions = append(out.CategoryPredictions, CategoryPrediction{Category: p.Category, Bucket: p.Bucket, PredictedAmount: a, Low: a, High: a, Planned: a, Confidence: "high", Method: "planned", Trend: "stable"})
				out.PlannedTotal = round2(out.PlannedTotal + a)
			}
		}
		out.PredictedTotalExpense, out.LowTotalExpense, out.HighTotalExpense = out.PlannedTotal, out.PlannedTotal, out.PlannedTotal
		out.Festival = opt.Festival
		return out
	}

	// One series per category, matched without regard to case.
	type entry struct {
		key  catKey
		vals []float64
	}
	skip := len(all) - n
	series := map[catKey]*entry{}
	at := func(category, bucket string) *entry {
		k := catKey{strings.ToLower(category), bucket}
		if series[k] == nil {
			series[k] = &entry{catKey{category, bucket}, make([]float64, n)}
		}
		return series[k]
	}
	income := make([]float64, n)
	spent := make([]float64, n)
	saved := make([]float64, n)
	for i, m := range chrono {
		income[i] = m.TotalNetIncome
		for _, e := range m.Expenses {
			at(e.Category, e.Bucket).vals[i] += e.Amount
			if e.Bucket == futureBucket {
				saved[i] += e.Amount
			} else {
				spent[i] += e.Amount
			}
		}
		// A paid one-time cost will not come again.
		for _, e := range m.OneOffs {
			v := &at(e.Category, e.Bucket).vals[i]
			*v = math.Max(0, *v-e.Amount)
		}
	}

	known := map[catKey]float64{}
	var knownIncome float64
	for _, k := range opt.Known {
		if k.Income {
			knownIncome += k.Amount
			continue
		}
		at(k.Name, k.Bucket)
		known[catKey{strings.ToLower(k.Name), k.Bucket}] += k.Amount
	}

	planned := map[catKey]float64{}
	for _, p := range opt.Planned {
		if p.Bucket == futureBucket || !(p.Amount > 0) {
			continue
		}
		at(p.Category, p.Bucket)
		planned[catKey{strings.ToLower(p.Category), p.Bucket}] += p.Amount
		out.PlannedTotal += p.Amount
	}

	// What each month cost apart from bills with a rule and one-time costs: the only part that can miss.
	guessed, festive := make([]float64, len(all)), make([]float64, len(all))
	byKey := map[catKey][]float64{}
	for i, m := range all {
		festive[i] = m.Festive
		add := func(e CategoryExpense, sign float64) {
			k := catKey{strings.ToLower(e.Category), e.Bucket}
			if _, isKnown := known[k]; isKnown || e.Bucket == futureBucket {
				return
			}
			if byKey[k] == nil {
				byKey[k] = make([]float64, len(all))
			}
			byKey[k][i] += sign * e.Amount
			guessed[i] += sign * e.Amount
		}
		for _, e := range m.Expenses {
			add(e, 1)
		}
		for _, e := range m.OneOffs {
			add(e, -1)
		}
		guessed[i] = math.Max(0, guessed[i])
	}
	ordinary := withoutFestivals(guessed, festive)
	cuts := festivalCuts(byKey, guessed, ordinary, festive)
	level, extra := totalForecast(guessed, festive, opt.Festive)
	out.Festival, out.FestivalExtra = opt.Festival, round2(extra)
	out.FestivalLeftOut = round2(mean(tail(guessed, usualWindow)) - mean(tail(ordinary, usualWindow)))
	years := sameMonthBefore(all, out.NextMonth)
	bucketTotals := map[string]float64{}
	var lowTotal, highTotal float64
	// Months are forecast as a whole first (see totalForecast); categories then share that total.
	type guess struct {
		idx      int // position in CategoryPredictions
		key      catKey
		festival float64 // what the category took in past festival months above its ordinary share
	}
	var guesses []guess
	for k, e := range series {
		if cuts[k] == nil {
			cuts[k] = make([]float64, len(all))
		}
		var festival float64
		last := e.vals[n-1]
		if _, isKnown := known[k]; !isKnown && e.key.bucket != futureBucket {
			// Festival months count at their ordinary size.
			for i := range e.vals {
				cut := math.Min(e.vals[i], cuts[k][i+skip])
				e.vals[i] -= cut
				festival += cut
			}
		}
		usual := mean(tail(e.vals, usualWindow))
		seen := 0
		for _, v := range e.vals {
			if v > 0 {
				seen++
			}
		}
		p := CategoryPrediction{Category: e.key.category, Bucket: e.key.bucket, AverageAmount: round2(usual), LastMonthAmount: round2(last), Months: seen}
		amount, isKnown := known[k]
		if isKnown {
			p.PredictedAmount, p.Low, p.High = round2(amount), round2(amount), round2(amount)
			p.Confidence, p.Method, p.KnownBill = "high", "recurring bill", true
			if amount == 0 && usual == 0 {
				continue
			}
		} else {
			f := chooseForecaster(e.vals)
			pred := f.run(e.vals)
			low, high, conf := forecastRange(e.vals, f, pred)
			p.PredictedAmount, p.Low, p.High = pred, low, high
			p.Confidence, p.Method = conf, f.name
			if e.key.bucket != futureBucket {
				guesses = append(guesses, guess{len(out.CategoryPredictions), k, festival})
			}
		}
		out.CategoryPredictions = append(out.CategoryPredictions, p)
	}

	// Spread the difference between the whole-month forecast and the sum of the parts by how much each
	// category usually takes, so the lines add up to the headline. Steady ones (rent) are already right.
	gap := level
	var sumPred, sumUsual, sumFestival float64
	for _, g := range guesses {
		p := out.CategoryPredictions[g.idx]
		gap -= p.PredictedAmount
		sumFestival += g.festival
		if p.Confidence != "high" {
			sumPred += p.PredictedAmount
			sumUsual += p.AverageAmount
		}
	}
	for _, g := range guesses {
		p := &out.CategoryPredictions[g.idx]
		old := p.PredictedAmount
		switch {
		case p.Confidence == "high":
		case gap > 0 && sumUsual > 0:
			p.PredictedAmount += gap * p.AverageAmount / sumUsual
		case gap < 0 && sumPred > 0:
			p.PredictedAmount *= math.Max(0, sumPred+gap) / sumPred
		}
		if vals := byKey[g.key]; vals != nil && opt.Festive < festiveShare {
			if f := seasonalFactor(vals, guessed, years, level); f > 0 {
				p.PredictedAmount *= f
				p.SeasonalFactor = round2(f)
			}
		}
		switch {
		case sumFestival > 0:
			p.PredictedAmount += extra * g.festival / sumFestival
		case sumUsual > 0 && p.Confidence != "high":
			p.PredictedAmount += extra * p.AverageAmount / sumUsual
		}
		shift := p.PredictedAmount - old
		p.Low, p.High = math.Max(0, p.Low+shift), p.High+shift
	}
	for i := range out.CategoryPredictions {
		p := &out.CategoryPredictions[i]
		if a := planned[catKey{strings.ToLower(p.Category), p.Bucket}]; a > 0 {
			p.Planned = round2(a)
			p.PredictedAmount, p.Low, p.High = p.PredictedAmount+a, p.Low+a, p.High+a
		}
	}
	kept := out.CategoryPredictions[:0]
	for _, p := range out.CategoryPredictions {
		if p.PredictedAmount < 1 && !p.KnownBill {
			continue // faded out: nothing useful to say about it
		}
		p.PredictedAmount, p.Low, p.High = round2(p.PredictedAmount), round2(p.Low), round2(p.High)
		p.Trend = trendOf(p.PredictedAmount-p.Planned, p.AverageAmount)
		if p.Bucket != futureBucket {
			lowTotal += p.Low
			highTotal += p.High
		}
		bucketTotals[p.Bucket] += p.PredictedAmount
		kept = append(kept, p)
	}
	out.CategoryPredictions = kept
	sort.Slice(out.CategoryPredictions, func(i, j int) bool {
		a, b := out.CategoryPredictions[i], out.CategoryPredictions[j]
		if a.PredictedAmount != b.PredictedAmount {
			return a.PredictedAmount > b.PredictedAmount
		}
		return a.Category < b.Category
	})

	// Future You is money set aside, not spending: it is reported on its own and kept out of the
	// expense total, the budget and the range.
	total := bucketTotals["Fundamentals"] + bucketTotals["Fun Bucket"]
	savings := bucketTotals[futureBucket]

	accuracy, spread, replay := backtestTotal(guessed, festive)
	if spread > 0 || accuracy != nil {
		lowTotal, highTotal = math.Max(0, total-1.28*spread), total+1.28*spread
	} else {
		lowTotal, highTotal = totalRange(lowTotal, highTotal, total, 0)
	}

	predIncome, steady := expectedIncome(chrono, opt.Current)
	lowInc, highInc, incConf, incMethod := predIncome, predIncome, "high", "steady income"
	if !steady {
		incConf, incMethod = "low", "usual income"
		for _, v := range tail(income, usualWindow) {
			if v > 0 {
				lowInc, highInc = math.Min(lowInc, v), math.Max(highInc, v)
			}
		}
	}
	if knownIncome > predIncome {
		// A salary rule is a promise; history can only add to it.
		predIncome, lowInc, highInc = knownIncome, knownIncome, math.Max(knownIncome, highInc)
		incConf, incMethod, steady = "high", "recurring income", true
	}
	var incSum float64
	var incCount int
	for _, v := range tail(income, usualWindow) {
		if v > 0 {
			incSum += v
			incCount++
		}
	}
	if incCount > 0 {
		out.AverageMonthlyIncome = round2(incSum / float64(incCount))
	}

	base := incomeBasis(predIncome, out.AverageMonthlyIncome)
	goals := map[string]float64{"Fundamentals": opt.FundPct, "Fun Bucket": opt.FunPct, futureBucket: opt.FuturePct}
	for _, b := range []string{"Fundamentals", "Fun Bucket", futureBucket} {
		pct := 0.0
		// The goals are shares of income; fall back to the plan total with no income on record.
		if base > 0 {
			pct = bucketTotals[b] / base * 100
		} else if total+savings > 0 {
			pct = bucketTotals[b] / (total + savings) * 100
		}
		out.BucketBreakdown = append(out.BucketBreakdown, BucketSummary{Bucket: b, PredictedAmount: round2(bucketTotals[b]), RecommendedPct: goals[b], PredictedPct: round2(pct)})
	}

	for i := max(0, n-historyShown); i < n; i++ {
		h := HistoryPoint{Month: chrono[i].Month, Spent: round2(spent[i]), Saved: round2(saved[i]), Income: round2(income[i])}
		if v, ok := replay[i+skip]; ok {
			// The replay covers guessed categories; known bills were certain, so they count as they were.
			var fixed float64
			for k := range known {
				if k.bucket != futureBucket {
					fixed += series[k].vals[i]
				}
			}
			for _, e := range chrono[i].OneOffs {
				fixed += e.Amount
			}
			v = round2(v + fixed)
			h.Predicted = &v
		}
		out.History = append(out.History, h)
	}

	out.PredictedTotalExpense = round2(total)
	out.LowTotalExpense, out.HighTotalExpense = round2(lowTotal), round2(highTotal)
	// Usual means without festivals and one-time costs.
	usualSpend := append([]float64(nil), spent...)
	for i := range usualSpend {
		usualSpend[i] -= guessed[i+skip] - ordinary[i+skip]
		for _, e := range chrono[i].OneOffs {
			usualSpend[i] -= e.Amount
		}
	}
	out.AverageMonthlyExpense = round2(math.Max(0, mean(tail(usualSpend, usualWindow))))
	out.PredictedIncome, out.LowIncome, out.HighIncome = round2(predIncome), round2(lowInc), round2(highInc)
	out.IncomeConfidence, out.IncomeMethod = incConf, incMethod
	out.IncomeSteady = steady
	out.PlannedTotal = round2(out.PlannedTotal)
	out.PredictedSavings = round2(savings)
	out.ProjectedSavings = round2(base - total)
	out.Shortfall = round2(math.Max(0, total-base))
	if base <= 0 {
		out.Shortfall = 0 // no income on record: nothing to compare with
	}
	out.RecommendedBudget = recommendBudget(total, base, opt.FuturePct)
	out.MonthsAnalyzed = n
	out.AccuracyPct = accuracy
	return out
}

// recommendBudget gives the forecast a little room (5%), but never recommends spending the part of
// income meant for savings. Rounded to the nearest 100.
func recommendBudget(spend, income, futurePct float64) float64 {
	b := spend * 1.05
	if income > 0 {
		b = math.Min(b, income*(1-futurePct/100))
	}
	return math.Round(b/100) * 100
}

func trendOf(pred, usual float64) string {
	switch {
	case pred > usual*1.05:
		return "up"
	case pred < usual*0.95:
		return "down"
	}
	return "stable"
}

func mean(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var s float64
	for _, v := range vals {
		s += v
	}
	return s / float64(len(vals))
}

// incomeBasis prefers the forecast income and falls back to the weighted average.
func incomeBasis(predicted, average float64) float64 {
	if predicted > 0 {
		return predicted
	}
	return average
}

func yearOf(label string) int {
	for _, f := range strings.Fields(label) {
		if y, err := strconv.Atoi(f); err == nil && y >= 2000 && y <= 2200 {
			return y
		}
	}
	return 0
}
