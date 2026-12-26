# Database (Backend)

PostgreSQL. The API brings the tables up to date by itself each time it starts.

---

## 1. How the schema is made

```
db.InitDB (db/db.go)
├── goose.Up             runs new files from migration/, built into the program
└── "ensure" statements  CREATE ... IF NOT EXISTS, for databases older than the migrations
```

- A failed migration stops the start. A failed "ensure" statement is only logged.
- Add a new numbered file for every change. Never edit one that has run.
- The database user must be allowed to create tables and the `uuid-ossp` extension.

---

## 2. Tables

Every table about money belongs to a user, directly or through its month, and is removed with that user.

| Table | Holds | Worth knowing |
|---|---|---|
| `users` | Google account: `email`, `google_sub`, `name`, `picture`; `budget_calendar` | `budget_calendar` is `nepali` or `english`, for the budget this person owns. The row is locked while months change. `password_hash` and `budget_start_day` are left from older versions and unused |
| `user_settings` | `backup_enabled`, `last_backup_at` | No row means backups are on |
| `household_members` | `owner_id` shares with `member_id` | |
| `budget_months` | One month, Nepali or English: dates, `starting_balance`, `total_net_income`, `budget`, three percentages, `lent` | One per `name` and user. `source = 'cashew'` while it is exactly as the last import wrote it |
| `month_incomes` | Income by source | Adds up to `total_net_income` |
| `month_expenses` | Amount per category and bucket | A `Future You` line is savings and may be below 0 |
| `month_accounts` | Balance per account, in its `currency` | Goal money is not in it |
| `account_prefs` | `savings`: kept apart from money to spend | |
| `transactions` | Every entry | `linked = false`: only listed, never counted. `is_deleted`: deleted entries stay as rows. `external_id`: the entry's id in Cashew |
| `categories` | `icon`, `color`, `bucket` | An empty bucket means income |
| `savings_plans` | Goals: `target_amount`, `collected_total`, `target_date` | |
| `savings_ledger` | Every movement of a goal, by month | Net worth in the past comes from it |
| `goal_places` | NPR of each goal in each account | On top of `month_accounts.amount` |
| `recurring_items` | Bills and pay that repeat | `due_day` is a weekday (0 = Sunday) for weekly ones, else a day in the calendar of the budget; `due_month` likewise |
| `category_allowances` | Limit per category, `rollover` | `created_at` decides from when unspent money carries over |
| `planned_costs` | One-time costs, by month | `entry_id` is the entry that paid it |
| `debts`, `debt_balances` | What you owe, now and per month | |
| `spend_tags` | Tagged amounts | A list of its own, not joined to `transactions` |
| `exchange_rates` | NPR per unit | Shared by everyone |
| `entry_log` | Who changed which category by how much | For shared budgets |
| `push_tokens`, `notifications`, `notification_prefs`, `notification_deliveries` | See [Notifications](./notifications.md) | |

---

## 3. Migrations

| File | Adds |
|---|---|
| [00001](../migration/00001_initial_schema.sql) | `users`, `categories`, `transactions` |
| [00002](../migration/00002_budget_sheets.sql) | `budget_months`, `month_expenses`, `month_accounts`, `savings_plans` |
| [00003](../migration/00003_month_incomes.sql) | `month_incomes` |
| [00004](../migration/00004_user_budget_start_day.sql) | `users.budget_start_day`, no longer used |
| [00005](../migration/00005_transactions_soft_delete.sql) | `transactions.is_deleted` |
| [00006](../migration/00006_recurring_items.sql) | `recurring_items` |
| [00007](../migration/00007_recurring_frequency_allowances.sql) | How often a rule repeats; `category_allowances` |
| [00008](../migration/00008_planner.sql) | `debts`, `debt_balances`, `spend_tags` |
| [00009](../migration/00009_multi_currency.sql) | `month_accounts.currency`, `exchange_rates` |
| [00010](../migration/00010_savings_ledger.sql) | `savings_ledger` |
| [00011](../migration/00011_goal_target_date.sql) | `savings_plans.target_date` |
| [00012](../migration/00012_user_settings.sql) | `user_settings` |
| [00013](../migration/00013_household.sql) | `household_members`, `entry_log` |
| [00014](../migration/00014_google_auth_cashew.sql) | Google sign-in fields, `transactions.external_id` |
| [00015](../migration/00015_entries.sql) | Kinds, accounts and notes on entries; how categories look; `budget_months.source` |
| [00016](../migration/00016_planned_costs.sql) | `planned_costs` |
| [00017](../migration/00017_notifications.sql) | Notification tables |
| [00018](../migration/00018_goal_places_loans.sql) | Lent and borrowed, `transactions.goal`, `goal_places` |
| [00019](../migration/00019_budget_calendar.sql) | `users.budget_calendar` |

---

## 4. Current Scope & Limitations

- `account_prefs` has no migration: only the "ensure" list in [db/db.go](../db/db.go) creates it.
- Most amounts are `NUMERIC(12, 2)`: up to 9,999,999,999.99.

---

## 5. Source Files Reference

* [db/db.go](../db/db.go): connection, migrations, "ensure" statements
* [db/seeds.go](../db/seeds.go): starter categories
* [migration/embed.go](../migration/embed.go): builds the SQL files into the program
* [env.go](../env.go): turns `DB_*` into an address
