package xlsx

import (
	"math"
	"sort"
)

// Pay is not forecast like spending: it stays the same from month to month and moves in steps when it
// is raised. So the expected income is the level it is at now, not an average of the past.
const (
	sameLevel = 0.10 // two months within this of each other are the same pay
	raiseMax  = 1.50 // a jump above this in a single month is a bonus or two payments, not a raise
	sideShare = 0.10 // a source smaller than this share of the main one is odd money, not pay
)

func near(a, b float64) bool { return math.Abs(a-b) <= sameLevel*math.Max(a, b) }

// payLevel finds what a source pays now from its months, oldest first. steady is false when no two
// months agree, and the middle month is returned instead. A source silent for two months has stopped.
func payLevel(months []float64) (level float64, steady bool) {
	vals := tail(months, usualWindow)
	if n := len(vals); n == 0 || (n >= 3 && vals[n-1] <= 0 && vals[n-2] <= 0) {
		return 0, false
	}
	var paid []float64 // newest first
	for i := len(vals) - 1; i >= 0; i-- {
		if vals[i] > 0 {
			paid = append(paid, vals[i])
		}
	}
	for i, v := range paid {
		for j, w := range paid {
			if i == j || !near(v, w) {
				continue
			}
			if i > 0 && paid[0] > v && paid[0] <= v*raiseMax {
				return paid[0], true // raised in the newest month
			}
			return v, true
		}
	}
	if len(paid) == 0 {
		return 0, false
	}
	sort.Float64s(paid)
	return paid[(len(paid)-1)/2], false
}

// expectedIncome adds up the sources that pay regularly. current is the month in progress: it counts
// only where pay has already arrived in full, so a raise shows at once and an unpaid month changes nothing.
func expectedIncome(months []MonthlySheet, current *MonthlySheet) (float64, bool) {
	totals := make([]float64, len(months))
	sources := map[string][]float64{}
	named := len(months) > 0
	for i, m := range months {
		totals[i] = m.TotalNetIncome
		if m.TotalNetIncome > 0 && len(m.Incomes) == 0 && i >= len(months)-usualWindow {
			named = false // some months only have a total, so sources cannot be followed
		}
		for name, v := range m.Incomes {
			if sources[name] == nil {
				sources[name] = make([]float64, len(months))
			}
			sources[name][i] = v
		}
	}
	level := func(vals []float64, now float64) (float64, bool) {
		usual, steady := payLevel(vals)
		if now <= 0 || now < usual*(1-sameLevel) {
			return usual, steady
		}
		return payLevel(append(append([]float64{}, vals...), now))
	}
	if !named {
		now := 0.0
		if current != nil {
			now = current.TotalNetIncome
		}
		return level(totals, now)
	}
	if current != nil {
		for name := range current.Incomes {
			if sources[name] == nil {
				sources[name] = make([]float64, len(months))
			}
		}
	}
	type pay struct {
		amount float64
		steady bool
	}
	var pays []pay
	var top float64
	for name, vals := range sources {
		now := 0.0
		if current != nil {
			now = current.Incomes[name]
		}
		if a, ok := level(vals, now); a > 0 {
			pays = append(pays, pay{a, ok})
			if ok {
				top = math.Max(top, a)
			}
		}
	}
	if top == 0 {
		return payLevel(totals)
	}
	var sum float64
	for _, p := range pays {
		if p.steady && p.amount >= top*sideShare {
			sum += p.amount
		}
	}
	return sum, true
}
