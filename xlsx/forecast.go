package xlsx

import (
	"math"
)

// A forecaster turns a category's monthly history (oldest first) into next month's amount.
type forecaster struct {
	name string
	run  func(vals []float64) float64
}

const ewmaDecay = 0.65

// winsorize pulls one-off spikes (over 2.5x the median of non-zero months) most of the way back.
func winsorize(vals []float64) []float64 {
	var nz []float64
	for _, v := range vals {
		if v > 0 {
			nz = append(nz, v)
		}
	}
	out := append([]float64(nil), vals...)
	if len(nz) < 3 {
		return out
	}
	med := medianFloat64(nz)
	if med <= 0 {
		return out
	}
	limit := med * 2.5
	for i, v := range out {
		if v > limit {
			out[i] = limit + (v-limit)*0.35
		}
	}
	return out
}

func ewma(vals []float64) float64 {
	n := len(vals)
	var sum, wt float64
	for i, v := range winsorize(vals) {
		w := math.Pow(ewmaDecay, float64(n-1-i))
		sum += v * w
		wt += w
	}
	if wt == 0 {
		return 0
	}
	return sum / wt
}

func tail(vals []float64, k int) []float64 {
	if len(vals) > k {
		return vals[len(vals)-k:]
	}
	return vals
}

// trendForecast fits a line to the last six months and projects one step, damping the slope by
// half so a short run of growth does not extrapolate wildly. Never negative.
func trendForecast(vals []float64) float64 {
	t := tail(winsorize(vals), 6)
	n := float64(len(t))
	if n < 3 {
		return ewma(vals)
	}
	var sx, sy, sxx, sxy float64
	for i, v := range t {
		x := float64(i)
		sx, sy, sxx, sxy = sx+x, sy+v, sxx+x*x, sxy+x*v
	}
	den := n*sxx - sx*sx
	if den == 0 {
		return sy / n
	}
	slope := (n*sxy - sx*sy) / den
	level := sy/n + slope*((n-1)/2) // fitted value at the last point
	return math.Max(0, level+slope*0.5)
}

// intermittent suits categories that appear only some months (repairs, gifts): the chance it
// shows up times what it costs when it does.
func intermittent(vals []float64) float64 {
	t := tail(vals, 8)
	var nz []float64
	for _, v := range t {
		if v > 0 {
			nz = append(nz, v)
		}
	}
	if len(nz) == 0 {
		return 0
	}
	return float64(len(nz)) / float64(len(t)) * medianFloat64(nz)
}

var forecasters = []forecaster{
	{"recent average", ewma},
	{"steady median", func(v []float64) float64 { return medianFloat64(tail(v, 6)) }},
	{"last month", func(v []float64) float64 { return v[len(v)-1] }},
	{"trend", trendForecast},
	{"occasional", intermittent},
}

const (
	minTrain      = 3  // months of history needed before a backtest step counts
	backtestSteps = 10 // how many of the latest months the total is replayed for
)

// walkForwardErrors forecasts each month from only the months before it.
func walkForwardErrors(vals []float64, f forecaster) []float64 {
	var errs []float64
	for t := minTrain; t < len(vals); t++ {
		errs = append(errs, vals[t]-f.run(vals[:t]))
	}
	return errs
}

func meanAbs(errs []float64) float64 {
	var s float64
	for _, e := range errs {
		s += math.Abs(e)
	}
	return s / float64(len(errs))
}

// chooseForecaster picks the method that would have missed least on this category's own history.
// With fewer than two backtest steps there is nothing to judge by, so the robust default is used.
func chooseForecaster(vals []float64) forecaster {
	def := forecasters[0]
	if len(vals)-minTrain < 2 {
		if nonZeroShare(vals) < 0.5 {
			return forecasters[4]
		}
		return def
	}
	best, bestErr := def, meanAbs(walkForwardErrors(vals, def))
	for _, f := range forecasters[1:] {
		// A challenger must beat the default clearly, or noise decides the pick.
		if e := meanAbs(walkForwardErrors(vals, f)); e < bestErr*0.9 {
			best, bestErr = f, e
		}
	}
	return best
}

func nonZeroShare(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	c := 0
	for _, v := range vals {
		if v > 0 {
			c++
		}
	}
	return float64(c) / float64(len(vals))
}

// forecastRange gives an ~80% band (1.28 sigma) from past misses, and a confidence label.
func forecastRange(vals []float64, f forecaster, pred float64) (low, high float64, conf string) {
	errs := walkForwardErrors(vals, f)
	var spread float64
	if len(errs) >= 2 {
		var ss float64
		for _, e := range errs {
			ss += e * e
		}
		spread = math.Sqrt(ss / float64(len(errs)))
	} else {
		spread = pred * 0.35 // too little history: be openly uncertain
	}
	low = math.Max(0, pred-1.28*spread)
	high = pred + 1.28*spread

	switch rel := spread / math.Max(pred, 1); {
	case len(vals) < 3 || len(errs) < 2:
		conf = "low"
	case rel <= 0.15 && len(vals) >= 5:
		conf = "high"
	case rel <= 0.40:
		conf = "medium"
	default:
		conf = "low"
	}
	return low, high, conf
}

// totalForecast predicts a whole month's spending: the average of the last six months with festival
// months at their ordinary level, plus what the coming month's festival days usually add. Adding up
// per-category forecasts instead comes out too low, because each irregular purchase looks unlikely on its
// own although some of them happen every month. Weighted, trend and median blends were replayed against
// this on real histories and none was reliably closer.
func totalForecast(totals, festive []float64, share float64) (level, extra float64) {
	level = mean(tail(withoutFestivals(totals, festive), usualWindow))
	return level, festivalExtra(totals, festive, share, level)
}

// backtestTotal replays the forecast month by month and compares it with what was actually spent. Each
// step sees only the months before it; the latest backtestSteps count. Returns accuracy (100 - mean error
// %, nil with under 2 steps), the typical miss in rupees and the replayed totals by month index.
func backtestTotal(totals, festive []float64) (*float64, float64, map[int]float64) {
	replay := map[int]float64{}
	n := len(totals)
	first := max(minTrain, n-backtestSteps)
	if n-first < 2 {
		return nil, 0, replay
	}
	var pctSum, sqSum float64
	steps := 0
	for t := first; t < n; t++ {
		level, extra := totalForecast(totals[:t], festive[:t], festive[t])
		pred, actual := level+extra, totals[t]
		replay[t] = pred
		if actual > 0 {
			pctSum += math.Abs(pred-actual) / actual
			steps++
		}
		sqSum += (pred - actual) * (pred - actual)
	}
	if steps == 0 {
		return nil, 0, replay
	}
	acc := math.Max(0, math.Min(100, round2(100*(1-pctSum/float64(steps)))))
	return &acc, math.Sqrt(sqSum / float64(n-first)), replay
}

// totalRange widens the total from the typical total miss when that is known; summing the
// per-category bands would be far too wide because their misses partly cancel.
func totalRange(sumLow, sumHigh, total, spread float64) (float64, float64) {
	if spread > 0 {
		return math.Max(0, total-1.28*spread), total + 1.28*spread
	}
	return math.Max(sumLow, total*0.7), math.Min(sumHigh, total*1.3+1)
}
