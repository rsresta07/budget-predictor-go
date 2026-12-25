package xlsx

import (
	"math"
	"sort"
	"strings"
)

// CategoryOutlook is where one category is likely to end this month.
type CategoryOutlook struct {
	Category  string  `json:"category"`
	Bucket    string  `json:"bucket"`
	Spent     float64 `json:"spent"`
	Usual     float64 `json:"usual"`
	Projected float64 `json:"projected"`
}

// Outlook answers "how will this month end?" from what is spent so far and what is usual.
type Outlook struct {
	Month       string  `json:"month"`
	Days        int     `json:"days"`
	DaysElapsed int     `json:"days_elapsed"` // counting today
	DaysLeft    int     `json:"days_left"`    // counting today
	Spent       float64 `json:"spent"`
	Saved       float64 `json:"saved"`
	Income      float64 `json:"income"`
	// IncomeToCome is the usual income not entered yet this month. It is not counted in what is safe to spend.
	IncomeToCome float64 `json:"income_to_come"`
	Budget       float64 `json:"budget"`
	Projected    float64 `json:"projected"`
	Low          float64 `json:"low"`
	High         float64 `json:"high"`
	// ProjectedLeft is the cash that should remain on the last day, before any further saving.
	ProjectedLeft float64 `json:"projected_left"`
	// SafeToSpend is what can still go out without breaking the budget, running out of money or
	// touching what is still owed to Future You.
	SafeToSpend float64 `json:"safe_to_spend"`
	SafePerDay  float64 `json:"safe_per_day"`
	KeptBack    float64 `json:"kept_back"` // still to be set aside for Future You
	Planned     float64 `json:"planned"`   // one-time costs planned for this month and not paid yet
	// Status is good, tight, over, or unknown when there is not enough to go on.
	Status string `json:"status"`
	// Limit is what Status compares against: the budget or, when none is set, the money the month will
	// have, counting steady pay that has not arrived yet.
	Limit      float64           `json:"limit"`
	Categories []CategoryOutlook `json:"categories"`
	Festival   string            `json:"festival"`
}

// minPaceDays: before this many days, spending so far says nothing about the month without history.
const minPaceDays = 5

// ProjectMonth blends spending so far with the forecast made for this month. What is already spent
// counts in full; for the days still to come, each category adds its usual share. A category that is
// normally one bill (known, or very steady and already paid) is not charged again.
func ProjectMonth(m MonthlySheet, usual BudgetPrediction, days, daysLeft int, futurePct float64) Outlook {
	elapsed := days - daysLeft + 1
	o := Outlook{Month: m.Month, Days: days, DaysElapsed: elapsed, DaysLeft: daysLeft, Income: m.TotalNetIncome, Budget: m.Budget, Status: "unknown", Planned: usual.PlannedTotal, Festival: usual.Festival, Categories: []CategoryOutlook{}}
	remaining := 0.0
	if days > 0 {
		remaining = float64(daysLeft-1) / float64(days) // today counts as gone: it is mostly entered already
	}

	type key struct{ category, bucket string }
	expected := map[key]CategoryPrediction{}
	for _, p := range usual.CategoryPredictions {
		if p.Bucket != futureBucket {
			expected[key{strings.ToLower(p.Category), p.Bucket}] = p
		}
	}
	o.Saved = m.SetAside
	for _, e := range m.Expenses {
		if e.Bucket == futureBucket {
			o.Saved += e.Amount
			continue
		}
		o.Spent += e.Amount
		k := key{strings.ToLower(e.Category), e.Bucket}
		p, ok := expected[k]
		delete(expected, k)
		projected := e.Amount
		if ok {
			// A planned cost is still to come in full; it leaves the plan once it is paid.
			rest := p.PredictedAmount - p.Planned
			paidBill := p.KnownBill || (p.Confidence == "high" && e.Amount >= 0.8*rest)
			if paidBill {
				projected = math.Max(e.Amount, rest) + p.Planned
			} else {
				projected = e.Amount + rest*remaining + p.Planned
			}
		}
		o.Categories = append(o.Categories, CategoryOutlook{e.Category, e.Bucket, round2(e.Amount), p.AverageAmount, round2(projected)})
		o.Projected += projected
	}
	for _, p := range expected {
		projected := (p.PredictedAmount-p.Planned)*remaining + p.Planned
		if p.KnownBill {
			projected = p.PredictedAmount // still to come, in full
		}
		if projected < 1 {
			continue
		}
		o.Categories = append(o.Categories, CategoryOutlook{p.Category, p.Bucket, 0, p.AverageAmount, round2(projected)})
		o.Projected += projected
	}
	sort.Slice(o.Categories, func(i, j int) bool {
		a, b := o.Categories[i], o.Categories[j]
		return a.Projected > b.Projected || (a.Projected == b.Projected && a.Category < b.Category)
	})

	haveHistory := usual.MonthsAnalyzed > 0 && usual.PredictedTotalExpense > 0
	if haveHistory {
		// The unknown part shrinks as the month passes.
		half := math.Max(0, usual.HighTotalExpense-usual.PredictedTotalExpense) * math.Sqrt(remaining)
		o.Low, o.High = math.Max(o.Spent, o.Projected-half), o.Projected+half
	} else if elapsed >= minPaceDays && o.Spent > 0 {
		o.Projected = o.Spent / float64(elapsed) * float64(days)
		o.Low, o.High = o.Spent, o.Projected*1.3
	} else {
		o.Low, o.High = o.Projected, o.Projected
	}

	o.IncomeToCome = round2(math.Max(0, usual.PredictedIncome-m.TotalNetIncome))
	if o.IncomeToCome < usual.PredictedIncome*0.1 {
		o.IncomeToCome = 0 // close enough to usual: nothing is missing
	}
	pool := m.StartingBalance + m.TotalNetIncome
	left := pool - o.Spent - o.Saved
	o.ProjectedLeft = pool - o.Saved - o.Projected
	o.KeptBack = math.Max(0, math.Max(0, pool)*futurePct/100-math.Max(0, o.Saved)) // money taken out of savings is not owed back this month
	o.SafeToSpend = left - o.KeptBack - o.Planned
	o.Limit = pool - o.Saved
	if usual.IncomeSteady {
		o.Limit += o.IncomeToCome // the same pay every month is as good as certain
	}
	o.Limit = math.Max(0, o.Limit)
	if m.Budget > 0 {
		o.SafeToSpend = math.Min(o.SafeToSpend, m.Budget-o.Spent-o.Planned)
		o.Limit = m.Budget
	}
	o.SafeToSpend = math.Max(0, o.SafeToSpend)
	if daysLeft > 0 {
		o.SafePerDay = round2(o.SafeToSpend / float64(daysLeft))
	}
	canJudge := o.Limit > 0 && (haveHistory || elapsed >= minPaceDays) && o.Projected > 0
	switch {
	case o.Limit > 0 && o.Spent > o.Limit:
		o.Status = "over"
	case !canJudge:
	case o.Projected > o.Limit*1.02:
		o.Status = "over"
	case o.Projected > o.Limit*0.92:
		o.Status = "tight"
	default:
		o.Status = "good"
	}
	for _, v := range []*float64{&o.Spent, &o.Saved, &o.Projected, &o.Low, &o.High, &o.ProjectedLeft, &o.KeptBack, &o.SafeToSpend, &o.Limit} {
		*v = round2(*v)
	}
	return o
}
