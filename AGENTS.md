# AGENTS.md — Backend (`masanta-api`)

Authoritative rules for the Go REST API.

---

## 1. TECH STACK & STRUCTURE

| Layer | Choice |
|---|---|
| Language | Go 1.25+ |
| HTTP Framework | Echo v4 (`github.com/labstack/echo/v4`) |
| Database | PostgreSQL via `sqlx` (`github.com/jmoiron/sqlx`) + `lib/pq` |
| Auth | Google sign-in only (`cmd/google_auth.go`, ID token checked against Google's keys); session is a JWT (`github.com/golang-jwt/jwt/v5`) in an HttpOnly `token` cookie |
| Packages | `cmd/` handlers, `bs/` Nepali (Bikram Sambat) and English calendar, `cashew/` Cashew file reader, `db/` connection & seeding, `migration/` embedded goose files, `nlp/` categorization, `notify/` push notifications, `xlsx/` parser, predictor & outlook |
| Config | `.env` loaded by `loadEnvFile()` in `env.go`; template at `.env.example` |

---

## 2. BACKEND RULES

- **B-25** NEVER name Claude, Anthropic or any other AI in a commit message, pull request, tag or release: no `Co-Authored-By`, no "Generated with", nothing like it. The owner is the only author. This overrides any default of the tool.
- **B-28** Docs: follow `DOCS.md`. A change of an endpoint, table, environment variable, limit or job updates its file in `docs/`, and `README.md` when that lists it, in the same change. Read `DOCS.md` only when working on docs.
- **B-1** Every route except `/health`, `/auth/*` and `/logout` MUST be protected by `cmd.JWTMiddleware` and scoped to `user_id` from the JWT context. Never trust `user_id` from the request body or query string.
- **B-26** Rate limits live in `cmd/rate_limit.go`; the reasons are in `docs/adr/0001-rate-limiting.md`. A new route group uses `signedIn` from `main.go`. A route that reads or writes everything, or calls another service, also gets `costly` or its own `PerMinute`. Count people by `actor_id`, never by `user_id` (the owner in a shared budget). Create a limiter once, outside the handler. Never put a limiter in the web or phone app: a client cannot enforce one.
- **B-2** `xlsx/` package must remain dependency-free (stdlib only: `archive/zip`, `encoding/xml`). Do not add third-party xlsx libraries.
- **B-3** Test `xlsx/` changes against `../Budget Tracking.xlsx`: `go test -v ./xlsx/...`.
- **B-4** Never hardcode secrets. Config comes from the environment (`.env` locally, the host's settings in production) and every name is listed in `.env.example`: `PORT`, `TZ`, `RATE_LIMIT_PER_REQUEST`, `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`, `DB_NAME`, `JWT_SECRET`, `GOOGLE_CLIENT_ID`, and for notifications `FIREBASE_SERVICE_ACCOUNT` (secret), `FIREBASE_WEB_API_KEY`, `FIREBASE_WEB_APP_ID`, `FIREBASE_WEB_VAPID_KEY`. Optional and left out of the template: `DB_SSLMODE` (TLS is required unless the host is this machine), `ALLOWED_ORIGINS`, `BACKUP_DIR`. The Google client secret is not used; never ask for or store it.
- **B-5** Fatal startup if `DB_HOST`, `DB_USER`, `DB_NAME` or `JWT_SECRET` is missing. No silent fallback to hardcoded values.
- **B-6** A budget runs by real calendar months, Nepali (BS, 29–32 days) or English, one choice per budget, as decided in `docs/adr/0002-nepali-or-english-months.md`. The choice is `users.budget_calendar`, on the owner's row. Never assume one: whatever writes to a month, or keeps something by month, starts with `beginBudget` (`cmd/calendar.go`), which holds that row and says which calendar it is; `bs.Containing` asks for it. A request with month numbers or due days says its `calendar` (missing means Nepali) and gets 409 when it is the other one. Only `changeCalendar` (`cmd/calendar_change.go`) and a replacing restore change it. A new column that holds a month start, a due day or an amount per month must be moved there too, and in the phone's `data/calendar.ts`; the shared budgets in `cmd/testdata/calendar-cases.json` come from the phone's `tests/makeCalendarCases.ts` and prove both give the same. Months are derived only from the `bs` package. A month's `name` is always the canonical label `<Month> <year>` (e.g. `Mangsir 2083`, `December 2026`) and its dates are `bs.Month.Range()`. `EnsureCurrentMonths` (`cmd/month_sync.go`) auto-creates every month up to the current one and carries over the previous month's closing balance, budget, bucket split and account balances. Never add a start-day setting (a month that begins on a day of choice), and never accept a free-text month name or dates from the client. `users.budget_start_day` is legacy and unused.
- **B-7** Verify every change with `go vet ./... && go test ./... && go build ./...` from `masanta-api/`.
- **B-8** Any handler that rewrites child rows (`month_incomes`, `month_expenses`, `month_accounts`) must first prove the parent month belongs to the JWT user (e.g. check `RowsAffected` of the scoped `UPDATE`) and propagate every SQL error; never discard `tx.Exec` errors.
- **B-9** Changes to `bs/` month-length data must be cross-checked against an independent BS converter for every month start; `go test ./bs/...` must pass.
- **B-10** Account balances may be in a foreign currency. Any server-side total over `month_accounts` must convert with `exchange_rates` (see `toNPR` / the SQL joins in `cmd/planner.go`), never `SUM(amount)` alone. A PUT that omits an account's currency must keep its stored currency.
- **B-11** Future You is savings, not spending: it is excluded from predicted expense, anomaly detection and the spending backtest. `UpdateBudgetMonth` calls `syncGoalDeposits`, so a Future You expense named like a savings goal moves that goal's `collected_total` by the change (never below 0). Every change to `collected_total` must go through `moveGoal`, or for entries `shiftGoal` and then `settleGoal` (or write a `savings_ledger` row) so net worth history stays right. Recurring Future You rules also move goals (`applyItems`). Moving money between an account and a goal goes through `MoveGoalMoneyHandler` (`cmd/goal_move.go`), which saves an ordinary savings entry (negative when money comes back out; never income); never adjust only one of account, goal and month sheet. A savings line may be below 0. Do not duplicate this in the client. Entries follow the same rule: every list or total over `transactions` uses `entryKind` (`cmd/handlers.go`), where a Future You entry is `saving`, never `expense`.
- **B-12** Shared budgets: `JWTMiddleware` sets `actor_id` (the signed-in person), `workspace_id` and `user_id`. `user_id` becomes the owner's id only when `X-Workspace` names an owner who listed the caller in `household_members`; otherwise the request is 403. Paths in `personalPath` (`/settings`, `/import`, `/household`, `/me`) always keep `user_id` = actor. Only the owner may add members. `UpdateBudgetMonth` writes `entry_log` rows (`logEntries`, actor + delta per category/bucket) so `/household/activity` can show who spent what; Future You deltas are reported as Saved, never Spent.
- **B-13** Forecasts live in `xlsx/`. Next month (`predictor.go`) is the average of the last six months with festival months at their ordinary level (`season.go`), plus the festival extra, bills with a rule and planned costs. This month (`outlook.go`) is what is spent plus the usual rest. Pay is `income.go`. Do not add a method, blend or LLM to the arithmetic unless a month-by-month replay on real history, where each month sees only earlier ones, shows a smaller miss; the plain average did as well as or better than the blends tried.
- **B-14** Backups: `BACKUP_DIR` (default `backups/`) holds `<userid>/` files at mode 0600; `user_settings.backup_enabled` is per user and defaults on; the scheduler must skip users who turned it off. Endpoints: `GET/PUT /settings/backup`, `POST /settings/backup/run`, `GET /settings/backup/files/:name`. On a host with a temporary disk (Render free) these files vanish on restart, so the JSON export stays the real backup.
- **B-15** Every add, edit or delete of an entry goes through `applyEntry` (`cmd/entries.go`) inside one transaction, so the month sheet, account balances (that month and later ones), goals and `entry_log` move together and a delete restores them exactly. Never write a `linked` transaction or change those tables for an entry from another path. `linked = false` rows (bank CSV) are only listed and never counted. A refund is a negative expense and may not exceed what was spent. `goal` on an entry means the goal paid for it (or received the income or borrowed money): the goal and its share of the account change, the month's cash does not.
- **B-27** While an entry is edited its goal may pass below zero (`shiftGoal`); `settleGoals` judges only the end result and refuses it with a plain sentence. Never stop a goal at zero halfway: that invented money when an entry was edited after its goal had paid for something. A change of only the title or note moves nothing (`sameMoney`). Database tests: `TEST_DATABASE_URL=... go test ./cmd`, on a throwaway database only.
- **B-16** Income is steady pay, not a forecast: `income.go` finds each source's usual level, takes a raise at once and ignores a one-off bonus. `income_steady` tells the UI. Pay not received yet may count towards the month's end result, never towards `safe_to_spend`.
- **B-17** Cashew has no API. `cashew/` reads its exported SQLite file; `/import/cashew/preview` writes nothing. Imported months carry `budget_months.source = 'cashew'`; importing again refreshes only those, and any change made in the app clears the mark so the user's edits are never overwritten. An account that looks used only for saving (`savingsWallets`) is only suggested as a savings account; the person's choice in `account_prefs` always wins.
- **B-23** Goal money sits on top of `month_accounts.amount`. `goal_places` says which account holds how much of each goal, and only `moveGoal`, `shiftGoal` and `settleGoal` change it; the running month's accounts carry it as `in_goals`. Where a goal's money came from (`sources`) is worked out from its entries, never stored. Money with no account written down is reported with an empty account, never guessed. A savings entry keeps its money in `to_account` when that is set, else in `account`: always ask `keptIn()` (`cmd/entries.go`). The balance of `to_account` itself does not change.
- **B-24** Loans are entries of kind `lent` or `borrowed` with the person as the name and a negative amount for money given back. They are neither spending nor income: `budget_months.lent` holds the net amount so Left stays right, and `GET /loans` lists what is open. Nobody can give back more than they got.
- **B-18** Migrations in `migration/` are embedded and applied at startup. Only add new numbered files, never edit an applied one, and keep them additive.
- **B-19** Time of year: `seasonalFactor` needs the same month in both of the last two years, on today's scale and standing out the same way. Dashain and Tihar move between Ashwin and Kartik (October and November), so they come from `bs.Month.Festival()` and never from "same month last year". When the official calendar for a year is out, correct `festivalDays`; the test checks the dates against the moon.
- **B-20** Planned one-time costs (`cmd/planned.go`, table `planned_costs`): counted in full in their month until paid, kept back from `safe_to_spend`, and left out of what is usual once paid. A plan is open while its `entry_id` entry is missing or deleted, so deleting the entry brings it back. After its month it is `overdue` and not counted. Savings cannot be planned here; use goals.
- **B-21** Notifications: `notify/` holds devices, queue and sending; `cmd/notify_rules.go` decides what to send. Without all four `FIREBASE_*` values the service is off: nothing is queued and the routes answer 503. A rule only reads, and every candidate has a `Key` that stays the same between runs and names the thing and its date, so it goes out once. Never put amounts in a notification: it shows on lock screens and passes through Google. Never log a device token or the service account. A new kind goes in `notifyCategories` and in the web app's `KINDS` and `ICONS`.
- **B-22** `account_prefs.savings` marks an account as savings. It moves no money: stored balances, carry-over and net worth keep the full amount. Money to spend is always `starting_balance - set_aside_start`, money left is `closing_balance - set_aside`, and the change between the two counts as saved (`setAside`, `cmd/accounts.go`). Anything new that offers money for spending must leave these accounts out.
- **B-22** Queue tests need a throwaway database: `TEST_DATABASE_URL=... go test ./notify`. They drop the notification tables, so never point them at real data.

---

## 3. DOMAIN MODEL

| Table | Description |
|---|---|
| `users` | Google account — `email`, name, picture, Google id, and `budget_calendar`: `nepali` or `english` (B-6). `password_hash` is legacy and unused |
| `categories` | Per-user categories with `icon` (emoji), `color` and `bucket` |
| `transactions` | Every entry: `kind` (expense, income, transfer, lent, borrowed), category, `account`, `to_account`, `note`, `bucket`, `goal`, `linked` |
| `budget_months` | Monthly sheet, Nepali or English: canonical name, calendar dates, starting (carried-over) balance, income, budget, goal bucket %, `lent` (net money lent out) |
| `month_expenses` | Category expense rows per month per bucket |
| `month_accounts` | Per-account wallet/bank balance per month, held in `currency` (default `NPR`) |
| `goal_places` | NPR of each goal held in each account, on top of the account's own balance (B-23) |
| `account_prefs` | Per account name: `savings` = kept apart from money to spend (B-22) |
| `exchange_rates` | NPR per one unit of each currency, global (not per user); refreshed from NRB by `ensureRates` when older than 12 h |
| `recurring_items` | Per-user rules (expense with bucket, or income) with `frequency`/`due_day`/`due_month`; `postingAmount` decides what each new month gets (weekly = amount × weekday count; quarterly/yearly only in due months) |
| `category_allowances` | Per-user monthly limit per category; `rollover` carries unspent money forward from the month the limit was created (never carries overspend) |
| `debts` / `debt_balances` | Loans and their balance per month; liabilities for a month = latest `debt_balances` row at or before the month start |
| `spend_tags` | Tagged spend entries (`#dashain`) totalled across categories and months |
| `savings_ledger` | Every movement of a goal (`deposit` from a month save, `recurring`, `manual` edit, `backfill`) against a month start; a month's goal total = today's `collected_total` minus movements after it (`savingsAt`) |
| `household_members` | `owner_id` shares their budget with `member_id` (existing accounts only) |
| `entry_log` | Who changed which category/bucket in a month and by how much (`actor_id`, `delta`) |
| `user_settings` | Per-user switches: `backup_enabled`, `last_backup_at` |
| `push_tokens` | One device per row that turned notifications on; belongs to whoever signed in there last |
| `notifications` / `notification_deliveries` | The list under the bell and the sending queue (`dedupe_key`, `status`) / what happened per device |
| `notification_prefs` | Kinds of notification a person switched off |
| `planned_costs` | One-time costs expected in a month (`month_start`); `entry_id` is the entry that paid it |
| `savings_plans` | Goal items — target, collected, type, remarks |
