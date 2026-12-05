# AGENTS.md — Backend (`budget-predictor-api`)

Authoritative rules for the Go REST API.

---

## 1. TECH STACK & STRUCTURE

| Layer | Choice |
|---|---|
| Language | Go 1.25+ |
| HTTP Framework | Echo v4 (`github.com/labstack/echo/v4`) |
| Database | PostgreSQL via `sqlx` (`github.com/jmoiron/sqlx`) + `lib/pq` |
| Auth | JWT (`github.com/golang-jwt/jwt/v5`) + bcrypt |
| Packages | `cmd/` handlers, `bs/` Nepali (Bikram Sambat) calendar, `db/` connection & seeding, `nlp/` categorization, `xlsx/` parser & predictor |
| Config | `.env` loaded by `loadEnvFile()` in `env.go`; template at `.env.example` |

---

## 2. BACKEND RULES

- **B-1** All `/transactions`, `/budget`, and `/xlsx` routes MUST be protected by `cmd.JWTMiddleware` and scoped to `user_id` from the JWT context. Never trust `user_id` from the request body or query string.
- **B-2** `xlsx/` package must remain dependency-free (stdlib only: `archive/zip`, `encoding/xml`). Do not add third-party xlsx libraries.
- **B-3** Test `xlsx/` changes against `../Budget Tracking.xlsx`: `go test -v ./xlsx/...`.
- **B-4** Never hardcode secrets. All sensitive config (`DATABASE_URL`, `JWT_SECRET`, `SEED_USER_EMAIL`, `SEED_USER_PASSWORD`, `BUDGET_XLSX_PATH`) comes from environment variables loaded via `.env`.
- **B-5** Fatal startup if `DATABASE_URL` or `JWT_SECRET` is missing. No silent fallback to hardcoded values.
- **B-6** Budget months are real Nepali (BS) calendar months (29–32 days), derived only from the `bs` package. A month's `name` is always the canonical label `<Month> <BS year>` (e.g. `Mangsir 2083`) and its dates are `bs.Month.Range()`. `EnsureCurrentMonths` (`cmd/month_sync.go`) auto-creates every month up to the current one and carries over the previous month's closing balance, budget, bucket split and account balances. Never reintroduce an English start-day setting, and never accept a free-text month name or dates from the client. `users.budget_start_day` is legacy and unused.
- **B-7** Verify every change with `go vet ./... && go test ./... && go build ./...` from `budget-predictor-api/`.
- **B-8** Any handler that rewrites child rows (`month_incomes`, `month_expenses`, `month_accounts`) must first prove the parent month belongs to the JWT user (e.g. check `RowsAffected` of the scoped `UPDATE`) and propagate every SQL error; never discard `tx.Exec` errors.
- **B-9** Changes to `bs/` month-length data must be cross-checked against an independent BS converter for every month start; `go test ./bs/...` must pass.
- **B-10** Account balances may be in a foreign currency. Any server-side total over `month_accounts` must convert with `exchange_rates` (see `toNPR` / the SQL joins in `cmd/planner.go`), never `SUM(amount)` alone. A PUT that omits an account's currency must keep its stored currency.
- **B-11** Future You is savings, not spending: it is excluded from predicted expense, anomaly detection and the spending backtest. `UpdateBudgetMonth` calls `syncGoalDeposits`, so a Future You expense named like a savings goal moves that goal's `collected_total` by the change (never below 0). Every change to `collected_total` must go through `moveGoal` (or write a `savings_ledger` row) so net worth history stays right. Recurring Future You rules also move goals (`applyItems`). Do not duplicate this in the client.

---

## 3. DOMAIN MODEL

| Table | Description |
|---|---|
| `users` | Auth — `email`, `password_hash` |
| `categories` | NLP categories — per user or default |
| `transactions` | Legacy per-transaction log |
| `budget_months` | Nepali monthly sheet — canonical BS name, calendar dates, starting (carried-over) balance, income, budget, goal bucket % |
| `month_expenses` | Category expense rows per month per bucket |
| `month_accounts` | Per-account wallet/bank balance per month, held in `currency` (default `NPR`) |
| `exchange_rates` | NPR per one unit of each currency, global (not per user); refreshed from NRB by `ensureRates` when older than 12 h |
| `recurring_items` | Per-user rules (expense with bucket, or income) with `frequency`/`due_day`/`due_month`; `postingAmount` decides what each new month gets (weekly = amount × weekday count; quarterly/yearly only in due months) |
| `category_allowances` | Per-user monthly limit per category; `rollover` carries unspent money forward from the month the limit was created (never carries overspend) |
| `debts` / `debt_balances` | Loans and their balance per Nepali month; liabilities for a month = latest `debt_balances` row at or before the month start |
| `spend_tags` | Tagged spend entries (`#dashain`) totalled across categories and months |
| `savings_ledger` | Every movement of a goal (`deposit` from a month save, `recurring`, `manual` edit, `backfill`) against a Nepali month start; a month's goal total = today's `collected_total` minus movements after it (`savingsAt`) |
| `savings_plans` | Goal items — target, collected, type, remarks |
