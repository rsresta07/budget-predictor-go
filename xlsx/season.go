package xlsx

import "math"

// festive months hold enough of Dashain and Tihar (share of the season's days) to bend their spending.
const festiveShare = 0.15

// ordinaryLevel is what months around i usually cost: the median of up to three ordinary months before it
// and two after. 0 when there is none.
func ordinaryLevel(totals, festive []float64, i int) float64 {
	var near []float64
	for j := i - 1; j >= 0 && len(near) < 3; j-- {
		if festive[j] < festiveShare {
			near = append(near, totals[j])
		}
	}
	before := len(near)
	for j := i + 1; j < len(totals) && len(near) < before+2; j++ {
		if festive[j] < festiveShare {
			near = append(near, totals[j])
		}
	}
	return medianFloat64(near)
}

// withoutFestivals lowers festival months to an ordinary level, so Dashain does not inflate the forecast
// of the months after it.
func withoutFestivals(totals, festive []float64) []float64 {
	out := append([]float64(nil), totals...)
	for i, v := range totals {
		if festive[i] < festiveShare {
			continue
		}
		if level := ordinaryLevel(totals, festive, i); level > 0 {
			out[i] = math.Min(v, level)
		}
	}
	return out
}

// festivalCuts says how much of each category's festival spending is taken out to bring those months to
// their ordinary level: first from what was above the category's own ordinary level (gifts, clothes),
// then evenly from the rest.
func festivalCuts(byKey map[catKey][]float64, totals, ordinary, festive []float64) map[catKey][]float64 {
	cuts := map[catKey][]float64{}
	for k := range byKey {
		cuts[k] = make([]float64, len(totals))
	}
	for i := range totals {
		over := totals[i] - ordinary[i]
		if over <= 0 {
			continue
		}
		var above float64
		for k, vals := range byKey {
			cuts[k][i] = math.Max(0, vals[i]-ordinaryLevel(vals, festive, i))
			above += cuts[k][i]
		}
		part, rest := 1.0, 0.0
		if above > over {
			part = over / above
		} else if totals[i] > above {
			rest = (over - above) / (totals[i] - above)
		}
		for k, vals := range byKey {
			c := cuts[k][i] * part
			cuts[k][i] = c + (vals[i]-c)*rest
		}
	}
	return cuts
}

// comparable says whether spending back then was on today's scale. A first job or a year with half the
// purchases written down says nothing about this year.
func comparable(then, now float64) bool {
	return then > 0 && now > 0 && then >= now*0.5 && then <= now*2
}

// festivalExtra is what the festival days in the coming month should add, learned from this person's own
// past seasons. One season counts half, two count two thirds, and so on; without any it adds nothing.
func festivalExtra(totals, festive []float64, share, now float64) float64 {
	if share < festiveShare {
		return 0
	}
	var sum, seasons float64
	for i := 0; i < len(totals); {
		if festive[i] < festiveShare {
			i++
			continue
		}
		var extra, days float64
		ok := true
		for ; i < len(totals) && festive[i] >= festiveShare; i++ {
			level := ordinaryLevel(totals, festive, i)
			if !comparable(level, now) {
				ok = false
				continue
			}
			extra += (totals[i] - level) * now / level
			days += festive[i]
		}
		if ok && days >= 0.5 {
			sum += math.Max(0, extra/days)
			seasons++
		}
	}
	if seasons == 0 {
		return 0
	}
	return share * sum / seasons * seasons / (seasons + 1)
}

// seasonalFactor compares a category in the same month of the last two years with the half year before
// each. Both years must be on today's scale and stand out the same way: one year is an anecdote, and
// trusting it made real forecasts worse. Returns 0 when nothing is to be adjusted.
func seasonalFactor(vals, totals []float64, years [2]int, now float64) float64 {
	var sum float64
	side := 0
	for _, i := range years {
		if i < 3 {
			return 0
		}
		usual := mean(tail(vals[:i], usualWindow))
		if usual <= 0 || !comparable(mean(tail(totals[:i], usualWindow)), now) {
			return 0
		}
		ratio := vals[i] / usual
		dir := 0
		if ratio >= 1.25 {
			dir = 1
		} else if ratio <= 0.75 {
			dir = -1
		}
		if dir == 0 || (side != 0 && dir != side) {
			return 0
		}
		side = dir
		sum += math.Max(0.5, math.Min(2, ratio))
	}
	return 1 + 0.5*(sum/2-1)
}

// sameMonthBefore returns the index of the target's Nepali month one and two years earlier, -1 if missing.
func sameMonthBefore(months []MonthlySheet, target string) [2]int {
	out := [2]int{-1, -1}
	want, ok := monthIndexOf(target)
	year := yearOf(target)
	if !ok || year == 0 {
		return out
	}
	for i, m := range months {
		if got, ok := monthIndexOf(m.Month); ok && got == want {
			if back := year - yearOf(m.Month); back == 1 || back == 2 {
				out[back-1] = i
			}
		}
	}
	return out
}
