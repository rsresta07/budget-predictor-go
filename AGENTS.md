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
| Packages | `cmd/` handlers, `db/` connection & seeding, `nlp/` categorization, `xlsx/` parser & predictor |
| Config | `.env` loaded by `loadEnvFile()` in `env.go`; template at `.env.example` |

---

## 2. BACKEND RULES

- **B-1** All `/transactions`, `/budget`, and `/xlsx` routes MUST be protected by `cmd.JWTMiddleware` and scoped to `user_id` from the JWT context. Never trust `user_id` from the request body or query string.
- **B-2** `xlsx/` package must remain dependency-free (stdlib only: `archive/zip`, `encoding/xml`). Do not add third-party xlsx libraries.
- **B-3** Test `xlsx/` changes against `../Budget Tracking.xlsx`: `go test -v ./xlsx/...`.
- **B-4** Never hardcode secrets. All sensitive config (`DATABASE_URL`, `JWT_SECRET`, `SEED_USER_EMAIL`, `SEED_USER_PASSWORD`, `BUDGET_XLSX_PATH`) comes from environment variables loaded via `.env`.
- **B-5** Fatal startup if `DATABASE_URL` or `JWT_SECRET` is missing. No silent fallback to hardcoded values.
- **B-6** Nepali months always span **15th of the start English month → 14th of the next month**. This logic lives in `CreateBudgetMonthHandler` and must not drift.
- **B-7** Verify every change with `go vet ./... && go test ./... && go build ./...` from `budget-predictor-api/`.

---

## 3. DOMAIN MODEL

| Table | Description |
|---|---|
| `users` | Auth — `email`, `password_hash` |
| `categories` | NLP categories — per user or default |
| `transactions` | Legacy per-transaction log |
| `budget_months` | Nepali monthly sheet — income, budget, goal bucket %, dates |
| `month_expenses` | Category expense rows per month per bucket |
| `month_accounts` | Per-account wallet/bank balance per month |
| `savings_plans` | Goal items — target, collected, type, remarks |
