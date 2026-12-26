# Forecast (Backend)

What next month will likely cost, and how this month will likely end. Plain arithmetic in [xlsx/](../xlsx/predictor.go), worked out fresh on every `GET /budget/months`; nothing is stored and no AI is involved.

Web side: [home-and-forecast.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/home-and-forecast.md). The phone has [the same calculation](https://github.com/rsresta07/masanta-app/blob/main/docs/forecast.md) in TypeScript.

---

## 1. Overview

```
GetBudgetWorkspaceHandler (cmd/budget_handlers.go)
├── xlsx.Predict        a month from the finished months before it
│   ├── season.go       Dashain and Tihar, time of year
│   ├── forecast.go     one method per category, and the range
│   └── income.go       what regular pay is now
└── xlsx.ProjectMonth   this month: spent so far plus the usual rest
```

The month in progress is left out of the history once two finished months have data. Savings (Future You) are reported apart and are never part of the expense total.

---

## 2. Next month

1. **Level:** the average of the last 6 months. Festival months count at their ordinary size, and planned costs already paid are left out.
2. **Festival:** when the month holds Dashain or Tihar days, what those days added in your own past years. One year counts half, two count two thirds. With no past year it adds nothing.
3. **Bills:** those with a rule count at exactly what they come to in that month.
4. **Planned costs** are added in full.
5. **Categories:** each uses the method that would have missed least on its own past: recent average, steady median, last month, trend or occasional. The difference to the total is then spread over them, so the lines add up.
6. **Time of year:** a category is adjusted only if the same month stood out the same way in both of the last two years.

**Range:** about 80% of months should land inside. It is 1.28 times the typical past miss on either side.

**`accuracy_pct`:** the forecast is replayed on past months, up to 10, each seeing only the months before it. It is empty until there is enough history.

**Income:** pay moves in steps, so the current level is used, not an average. Two months within 10% are the same pay; a jump of more than half in one month is treated as a bonus.

**`recommended_budget`:** the forecast plus 5%, never eating into the part of income meant for savings, to the nearest 100.

---

## 3. This month

- What is spent counts in full. Each category then adds its usual share for the days left. A bill already paid is not added again; one still to come counts in full.
- With no history, the pace so far is used from the 5th day on.
- The range narrows as the month passes.

| Field | Is |
|---|---|
| `projected`, `low`, `high` | Likely total and its range |
| `projected_left` | Cash on the last day |
| `kept_back` | Still to be put aside to reach the savings percentage |
| `safe_to_spend` | The smaller of: money left minus `kept_back` and planned costs, and budget left minus planned costs. Never below 0 |
| `safe_per_day` | That, divided by the days left, today included |
| `income_to_come` | Usual pay not entered yet. Never part of `safe_to_spend` |
| `limit` | The budget. Without one, the money the month will have |
| `status` | `over` above 102% of the limit or already past it, `tight` above 92%, `good`, or `unknown` |

---

## 4. Current Scope & Limitations

- It needs at least one month with data; ranges become useful after about four months.
- Festival dates are a table by year in [bs/festivals.go](../bs/festivals.go). A year that is not in it has no festival. With English months the same days are looked up, in October and November.
- A better method must prove itself: replay it on real history first (`AGENTS.md`, B-13).
- A change here must be made in the phone app too.

---

## 5. Source Files Reference

* [xlsx/predictor.go](../xlsx/predictor.go): next month
* [xlsx/outlook.go](../xlsx/outlook.go): this month
* [xlsx/forecast.go](../xlsx/forecast.go): methods, range, replay
* [xlsx/season.go](../xlsx/season.go): festivals and time of year
* [xlsx/income.go](../xlsx/income.go): pay
* [bs/festivals.go](../bs/festivals.go): Dashain and Tihar dates
