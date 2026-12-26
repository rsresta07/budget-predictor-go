# Months and Budget (Backend)

A budget month is a real calendar month, Nepali or English. Months make themselves, carry their balances forward, and split money into needs, wants and savings.

Web side: [budget-and-months.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/budget-and-months.md).

---

## 1. The calendar

A budget runs by Nepali months (the default) or English ones. The choice is `users.budget_calendar` on the owner's row, so everyone in a shared budget has the same months.

[bs/](../bs/calendar.go) knows both. For the Nepali one it holds the length of every month from BS 2078 to 2089, counted from 1 Baisakh 2078 = 14 April 2021. Years outside the table use the nearest one, so they can be a day off. Names are always `<Month> <year>`, such as `Mangsir 2083` or `December 2026`; other spellings are understood when importing.

---

## 2. HTTP Endpoints

| Method | Path | Handler | Notes |
|---|---|---|---|
| GET | `/budget/months` | `GetBudgetWorkspaceHandler` | Everything Home and Budget need, see below |
| POST | `/budget/months` | `CreateBudgetMonthHandler` | `{calendar, bs_year, bs_month, starting_balance, budget}`, all optional; the month after the latest when left out. 409 when it exists, or when `calendar` is not the budget's |
| PUT | `/budget/months/:id` | `UpdateBudgetMonthHandler` | Replaces the whole month |
| POST | `/budget/months/:id/carry-over` | `SyncCarryOverHandler` | Sets the start to what the month before left |
| GET | `/budget/months/:id/expenses` | `GetMonthExpensesHandler` | Paged, `search` |
| GET | `/budget/history` | `GetBudgetHistoryHandler` | Months, paged, `search` and `bucket` |
| GET | `/budget/calendar` | `GetBudgetCalendarHandler` | 18 months back to next month, with `exists` and `is_current` |
| PUT | `/budget/calendar` | `SetCalendarHandler` | `{"calendar": "english"}` or `"nepali"`. Owner only, else 403. 10 an hour |
| GET | `/budget/bucket-categories` | `GetWorkbookBucketCategoriesHandler` | Categories of all months with totals, paged |

`GET /budget/months` answers:

| Field | Is |
|---|---|
| `calendar` | `nepali` or `english` |
| `months` | Every month, newest first, with incomes, expenses and accounts |
| `outlook` | How this month will likely end ([Forecast](./forecast.md)) |
| `prediction` | What next month will likely cost |
| `plan` | Savings goals |
| `planned` | One-time costs not paid yet |
| `looks` | Icon, color and usual bucket of each category |
| `rates` | NPR per unit of each currency |

---

## 3. The sum of a month

```
left (closing_balance) = starting_balance + income - spending - savings - lent
money to spend at the start = starting_balance - set_aside_start
money to spend left         = closing_balance  - set_aside
```

`set_aside_start` and `set_aside` are what the savings accounts held at the start and hold now.

| Bucket | Shown as | Target |
|---|---|---|
| `Future You` | Savings | Its percentage of all the money: money to spend at the start plus income |
| `Fundamentals`, `Fun Bucket` | Needs, Wants | The `budget`, shared in the ratio of their two percentages |

The percentages must add up to 100. New months without an earlier one start with 40 / 40 / 20.

---

## 4. Workflows & Edge Cases

**A new month** (`EnsureCurrentMonths`) runs when the budget is read and before entries are saved:

1. Months with an old name or old dates are put on the calendar, in Nepali budgets only.
2. Each missing month up to today is made, at most 24.
3. It starts with what the month before left, and copies its budget, percentages and account balances.
4. Bills and pay that repeat are added ([Planner](./planner.md)).

A first month gets six accounts: Cash, eSewa, LSL, PCBL, Khalti, GFIL.

**Editing a month** (`PUT`):

- Lines with the same name are added together. Lines without a name or with an unknown bucket are dropped. Only savings lines may be below 0.
- When there are incomes, their sum becomes the month's income.
- A Future You line named like a goal moves that goal by the change.
- An account sent without a currency keeps the one it had. A currency without a rate is refused.
- The month is no longer marked as Cashew's, so an import leaves it alone.

**Changing between Nepali and English months** (`changeCalendar`), all or nothing:

1. A backup is made on the server. If that fails, nothing changes.
2. An entry goes to the month of its date.
3. Amounts without a date (a bill added for a whole month, a total typed by hand) move with their month: this month becomes this month, the one before it the one before. So no month gets two rents.
4. A category that would fall below zero, because money came back in the next month, is evened out with the nearest months.
5. A bill keeps its next due date. Plans, debts, the history of goals and the activity of a shared budget move with their month.

What is left now, every account and every goal stay the same. Months get new ids, so a tab that was open gets a 404 or 409 and must be reloaded. The phone app does the same; both are tested with the [same made-up budgets](../cmd/testdata/calendar-cases.json).

**Two requests at once:** everything that writes to a month first takes a shared lock on the owner's row in `users`; the change takes the row for itself. Reasons: [ADR 2](./adr/0002-nepali-or-english-months.md).

**Correcting an old month** by hand does not change later months. Use carry-over on the next one. Entries do move later months by themselves.

---

## 5. Current Scope & Limitations

- Months more than one ahead can't be made.
- There is no endpoint to delete a month.
- The Nepali calendar table must be extended before BS 2090.
- Changing the calendar there and back gives the same months, except where step 4 or a bill due on the last days of a long month was involved. There is no undo besides a backup.
- The first month after a change can be a part of a month, which makes the forecast a little low until there are more months.

---

## 6. Source Files Reference

* [cmd/budget_handlers.go](../cmd/budget_handlers.go): the endpoints
* [cmd/month_sync.go](../cmd/month_sync.go): making months, carrying over
* [cmd/calendar.go](../cmd/calendar.go), [cmd/calendar_change.go](../cmd/calendar_change.go): the choice, its locks, and moving everything over
* [cmd/accounts.go](../cmd/accounts.go): what is set aside
* [bs/calendar.go](../bs/calendar.go), [bs/festivals.go](../bs/festivals.go): calendars, Dashain and Tihar
* [migration/00002_budget_sheets.sql](../migration/00002_budget_sheets.sql), [migration/00003_month_incomes.sql](../migration/00003_month_incomes.sql), [migration/00019_budget_calendar.sql](../migration/00019_budget_calendar.sql)
