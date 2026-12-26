# Entries and Categories (Backend)

An entry is one thing that happened to the money. Saving, changing or deleting one moves the month, the account and the goal together, or nothing at all.

Web side: [entries.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/entries.md). Phone: [entries-and-goals.md](https://github.com/rsresta07/masanta-app/blob/main/docs/entries-and-goals.md).

---

## 1. HTTP Endpoints

| Method | Path | Handler | Notes |
|---|---|---|---|
| POST | `/entries` | `CreateEntriesHandler` | `{entries: [...]}`, 1 to 50, all or none. Answers `{ids}` |
| PUT | `/entries/:id` | `UpdateEntryHandler` | The whole entry |
| GET | `/transactions` | `GetTransactionsHandler` | Paged, newest first. `search`, `category`, `account`, `kind`, `goal`, `from`, `to` |
| DELETE | `/transactions/:id` | `DeleteTransactionHandler` | Undoes what the entry changed |
| GET | `/transactions/totals` | `GetTransactionTotalsHandler` | The 20 categories with the most spending |
| GET | `/loans` | `GetLoansHandler` | `[{kind, person, amount, since}]` still open |
| GET | `/categories` | `GetCategoriesHandler` | Paged, most used first |
| POST | `/categories` | `CreateCategoryHandler` | `{name, icon, color, bucket}` |
| PUT | `/categories/:id` | `UpdateCategoryHandler` | `{icon, color, bucket}`; the name stays |
| DELETE | `/categories/:id` | `DeleteCategoryHandler` | Its entries stay, without a category |

Importing a bank statement: [Imports](./imports.md).

---

## 2. An entry

| Field | Meaning |
|---|---|
| `kind` | `expense`, `income`, `transfer`, `lent` or `borrowed` |
| `amount` | NPR; for a transfer, in the sending account's currency. Below 0: money back on an expense, a loan given back, or money out of savings |
| `date` | Decides the month |
| `category`, `bucket` | Needed for spending; income needs only the category |
| `name` | Title. For a loan, the other person. The category when left out |
| `account`, `to_account` | Where money left or arrived. Optional except for transfers. On a savings entry, `to_account` is the account that keeps the goal's money, when that is another one |
| `goal` | The goal that paid, or that received income or borrowed money |
| `note` | Up to 2000 bytes |

```json
{ "entries": [{ "kind": "expense", "category": "Groceries", "bucket": "Fundamentals", "name": "Vegetables", "amount": 250, "date": "2026-12-25", "account": "Cash" }] }
```

---

## 3. What each kind changes

| Kind | Month | Account | Goal |
|---|---|---|---|
| Spending | Category up | Down | |
| Savings: spending with bucket `Future You` | Savings line up | Down | The goal named like the category, up |
| Income | Source and income up | Up | |
| Transfer | Nothing | One down, the other up, converted | |
| Lent / borrowed | `lent` up / down | Down / up | |
| Spending with a `goal` | Category up, goal's savings line down | Only the goal's share | Down |
| Income or borrowed with a `goal` | Income or loan, and the goal's savings line up | Only the goal's share | Up |

Later months began with what this one left, so their starts and balances move too.

In lists, `kind=saving` finds money moved to savings and `kind=loan` finds lent and borrowed. `kind=expense` leaves savings out. `goal` finds everything into or out of one goal.

---

## 4. Workflows & Edge Cases

1. **Change:** the old version is taken out, the new one put in, and only then are the goals checked. A change of only the title or note moves nothing, so it works when the goal or account is gone.
2. **Delete:** the row stays, marked `is_deleted`.
3. **Goal money kept elsewhere:** a savings entry from Bank with `to_account` Cash lowers Bank and adds to what the goal holds in Cash. Cash's own balance stays as it is, because goal money sits on top of it. Below 0, it comes out of what the goal holds in Cash and arrives in Bank. Without `to_account`, or with the same name twice, it is kept in `account`.
4. **Not counted:** rows from a bank statement (`linked = false`) are listed but change no totals, also when edited.

Refused with a plain sentence:

- a date without a month
- an account that is not in that month, or whose currency has no rate
- a refund larger than what was spent in that category that month
- giving back more than was lent or borrowed
- a goal that would end below 0
- goal money kept in an account that is not in that month, or for a name that is no goal

---

## 5. Current Scope & Limitations

- A category can't be renamed.
- Loans are found by the person's name, so two people with the same name are one loan.

---

## 6. Source Files Reference

* [cmd/entries.go](../cmd/entries.go): `applyEntry` and the endpoints that write
* [cmd/handlers.go](../cmd/handlers.go): lists and categories
* [cmd/goals.go](../cmd/goals.go): `shiftGoal`, `settleGoal`
* [cmd/entries_db_test.go](../cmd/entries_db_test.go): tests against a real database
* [migration/00015_entries.sql](../migration/00015_entries.sql), [migration/00018_goal_places_loans.sql](../migration/00018_goal_places_loans.sql)
