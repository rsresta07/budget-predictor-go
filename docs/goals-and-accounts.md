# Goals and Accounts (Backend)

A goal is money put aside for something. It sits in real accounts but is counted apart from what is free to spend. Accounts can also be marked as savings as a whole.

Web side: [goals-and-accounts.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/goals-and-accounts.md).

---

## 1. Two ways to keep money apart

| | Goal | Savings account |
|---|---|---|
| Is | A named amount, with or without a target | A whole account, such as a recurring deposit |
| Stored in | `savings_plans`, `goal_places`, `savings_ledger` | `account_prefs.savings` |
| Account balance | `month_accounts.amount` does **not** include it; months carry it as `in_goals` | The full balance |
| Money to spend | Never part of it | Taken out through `set_aside` |

---

## 2. HTTP Endpoints

| Method | Path | Handler | Notes |
|---|---|---|---|
| GET | `/budget/savings` | `GetSavingsPlansHandler` | Paged, `search`. `summary`: `{total_saved, total_target, toward_target}` |
| POST | `/budget/savings` | `UpsertSavingsPlanHandler` | Makes or changes the goal with that exact `name` |
| DELETE | `/budget/savings?name=` | `DeleteSavingsPlanHandler` | Removes the goal and its history |
| POST | `/budget/savings/move` | `MoveGoalMoneyHandler` | `{goal, account, amount, direction, keep_in}`. `direction` is `to_goal` or `to_account`; `keep_in` is optional |
| PUT | `/budget/accounts/savings` | `SetAccountSavingsHandler` | `{account, savings}`. Moves no money |
| GET | `/budget/rates` | `GetRatesHandler` | `{rates, source, rate_date, updated_at, stale}`. `?refresh=1` asks again |

Accounts themselves are added and corrected by saving the month: [Months and budget](./months-and-budget.md).

A goal in the list also has:

- `places`: the accounts holding it now
- `sources`: the accounts or income it came from. An empty account means it was not written down
- `monthly_pace`: the average put in over the last 3 finished months

---

## 3. Workflows & Edge Cases

**Every change to a goal** goes through `moveGoal`, or for entries `shiftGoal` and then `settleGoal`:

1. `collected_total` moves.
2. The movement is written to `savings_ledger` under its month.
3. `goal_places` follows for the named account.
4. `settleGoal` refuses a goal that ends below 0, and makes sure the places never add up to more than the goal holds.

**Moving money** between an account and a goal is saved as an ordinary savings entry in the current month, negative when it comes back. It is refused when the account or the goal does not hold enough. `keep_in` names the account that holds the goal's money, or held it when it comes back; without it, that is `account`.

**Editing the collected amount by hand** is written down as a movement in the current month. It changes no account.

**Exchange rates:** Nepal Rastra Bank first, using the middle of buying and selling, then open.er-api.com. Stored for 12 hours; a refresh by hand works at most once a minute. If both fail, the old rates stay and `stale` is true. Only public rates are asked for.

---

## 4. Current Scope & Limitations

- Goals are matched by name everywhere. A goal can't be renamed: saving under a new name makes a second one.
- Earlier months are shown with today's exchange rates; old rates are not kept.
- Deleting a goal does not put its money back in an account. Move the money out first.

---

## 5. Source Files Reference

* [cmd/goals.go](../cmd/goals.go): changing goals, where the money is, pace
* [cmd/goal_move.go](../cmd/goal_move.go): moving money
* [cmd/accounts.go](../cmd/accounts.go): savings accounts
* [cmd/rates.go](../cmd/rates.go): exchange rates
* [cmd/budget_handlers.go](../cmd/budget_handlers.go): list, save and delete goals
* [migration/00009_multi_currency.sql](../migration/00009_multi_currency.sql), [migration/00010_savings_ledger.sql](../migration/00010_savings_ledger.sql), [migration/00018_goal_places_loans.sql](../migration/00018_goal_places_loans.sql)
