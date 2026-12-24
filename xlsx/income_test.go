package xlsx

import "testing"

func pays(name string, vals ...float64) []MonthlySheet {
	var out []MonthlySheet
	for _, v := range vals {
		m := MonthlySheet{TotalNetIncome: v}
		if name != "" && v > 0 {
			m.Incomes = map[string]float64{name: v}
		}
		out = append(out, m)
	}
	return out
}

func TestExpectedIncome(t *testing.T) {
	withOdd := pays("Salary", 20000, 20000, 25000, 25000)
	for i, v := range []float64{70, 38, 100, 95} {
		withOdd[i].Incomes["Deposit"] = v
		withOdd[i].TotalNetIncome += v
	}
	twoJobs := pays("Salary", 20000, 20000, 20000)
	for i := range twoJobs {
		twoJobs[i].Incomes["Rent received"] = 8000
	}
	for _, c := range []struct {
		name    string
		months  []MonthlySheet
		current *MonthlySheet
		want    float64
		steady  bool
	}{
		{"same all year", pays("Salary", 25000, 25000, 25000, 25000), nil, 25000, true},
		{"after a raise", pays("Salary", 20000, 20000, 25000, 25000), nil, 25000, true},
		{"raise in the newest month", pays("Salary", 20000, 20000, 20000, 25000), nil, 25000, true},
		{"raise this month", pays("Salary", 20000, 20000, 20000), &MonthlySheet{TotalNetIncome: 24000, Incomes: map[string]float64{"Salary": 24000}}, 24000, true},
		{"not paid yet this month", pays("Salary", 20000, 20000, 20000), &MonthlySheet{}, 20000, true},
		{"part paid this month", pays("Salary", 20000, 20000, 20000), &MonthlySheet{TotalNetIncome: 5000, Incomes: map[string]float64{"Salary": 5000}}, 20000, true},
		{"double festival pay, then nothing", pays("Salary", 20000, 20000, 25000, 50000, 0, 25000), nil, 25000, true},
		{"double pay in the newest month", pays("Salary", 25000, 25000, 25000, 50000), nil, 25000, true},
		{"totals only", pays("", 20000, 20038, 25100, 25000), nil, 25000, true},
		{"odd deposits are not pay", withOdd, nil, 25000, true},
		{"two regular sources", twoJobs, nil, 28000, true},
		{"irregular work", pays("Freelance", 10000, 30000, 18000), nil, 18000, false},
		{"job ended", pays("Salary", 25000, 25000, 25000, 0, 0), nil, 0, false},
		{"first month", pays("Salary", 25000), nil, 25000, false},
		{"nothing", nil, nil, 0, false},
	} {
		if got, steady := expectedIncome(c.months, c.current); got != c.want || steady != c.steady {
			t.Errorf("%s: got %v steady %v, want %v %v", c.name, got, steady, c.want, c.steady)
		}
	}
}
