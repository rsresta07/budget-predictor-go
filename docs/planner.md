# Planner (Backend)

Looking ahead and back: bills, limits, planned costs, debts, tags, cash flow, net worth and unusual spending.

Web side: [planner.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/planner.md).

---

## 1. HTTP Endpoints

| Method | Path | Handler | Notes |
|---|---|---|---|
| GET | `/budget/recurring` | `GetRecurringHandler` | Paged, next due first. `summary`: `{monthly_expense, yearly_expense, monthly_income}` |
| POST | `/budget/recurring` | `CreateRecurringHandler` | Also added to the current month at once. 409 when it exists, or when `calendar` is not the budget's |
| DELETE | `/budget/recurring/:id` | `DeleteRecurringHandler` | Months it was added to keep it |
| GET | `/budget/allowances` | `GetAllowancesHandler` | Paged. `summary`: `{over_count, near_count}` |
| PUT | `/budget/allowances` | `SetAllowanceHandler` | `{category, amount, rollover}` |
| DELETE | `/budget/allowances?category=` | `DeleteAllowanceHandler` | |
| POST | `/budget/planned` | `CreatePlannedHandler` | `{calendar, name, category, bucket, amount, bs_year, bs_month}`. 409 when `calendar` is not the budget's |
| DELETE | `/budget/planned/:id` | `DeletePlannedHandler` | Only while not paid |
| POST | `/budget/planned/:id/paid` | `PayPlannedHandler` | `{amount, date, account}`. Saves the entry |
| GET | `/budget/debts` | `GetDebtsHandler` | Paged, largest first |
| POST | `/budget/debts` | `SaveDebtHandler` | `{name, balance, apr, min_payment}`; the same name is updated |
| DELETE | `/budget/debts/:id` | `DeleteDebtHandler` | |
| GET | `/budget/tags` | `GetTagsHandler` | Paged, largest first |
| POST | `/budget/tags` | `AddTagEntryHandler` | `{tag, amount, category, note, date}` |
| GET | `/budget/tags/:tag` | `GetTagEntriesHandler` | Paged, newest first |
| DELETE | `/budget/tags/entries/:id` | `DeleteTagEntryHandler` | |
| GET | `/budget/cashflow` | `GetCashFlowHandler` | Today to the end of next month |
| GET | `/budget/networth` | `GetNetWorthHandler` | Up to 12 months, oldest first |
| GET | `/budget/insights` | `GetInsightsHandler` | `{month, anomalies, pace, history_months}` |

---

## 2. How each one works

**Bills and pay that repeat** are weekly, monthly, every 3 months or yearly, by the calendar of the budget. `due_day` and `due_month` are counted in it too. Each new month gets the full amount at its start: weekly ones once per weekday in it, the last two only in months they are due. A day past the end of a month means its last day.

**Limits** are the most to spend on a category in a month. With `rollover`, unspent money moves on from the month the limit was made; overspending is never carried. "Near" is 80%.

**Planned costs** are for this month or the next 12, needs or wants only, at most 100 open. They count in full in the forecast. Deleting the entry that paid one brings the plan back. After its month it is `overdue` and no longer counts.

**Debts** record their balance for the current month each time they are saved, which gives net worth its history.

**Tags** are 1 to 30 lowercase letters, numbers, `-` or `_`. A tag is a note of its own and changes no month.

**Cash flow** starts from the accounts you spend from and lays bills and pay on their days, income first. `shortfall` is true when the balance would go below 0.

**Net worth** = accounts + income no account shows yet (newest month only) + goals + open loans - debts. Goals in the past come from `savings_ledger`.

**Insights:** a category is unusual at 30% and at least NPR 500 above its average, when it appears in 2 or more earlier months. `pace` warns from the 5th day when the month heads 15% above usual.

---

## 3. Current Scope & Limitations

- A repeating rule can't be edited; delete it and add it again.
- Repeating entries that are added on their own due day exist only in the phone app.
- Net worth shows foreign balances at today's rate.

---

## 4. Source Files Reference

* [cmd/recurring.go](../cmd/recurring.go): bills and pay
* [cmd/insights.go](../cmd/insights.go): limits and unusual spending
* [cmd/planned.go](../cmd/planned.go): planned costs
* [cmd/planner.go](../cmd/planner.go): debts, net worth, tags, cash flow
* [migration/00007_recurring_frequency_allowances.sql](../migration/00007_recurring_frequency_allowances.sql), [migration/00008_planner.sql](../migration/00008_planner.sql), [migration/00016_planned_costs.sql](../migration/00016_planned_costs.sql)
