# masanta-api

The server behind [Masanta](https://github.com/rsresta07/masanta-ui), a budget app for Nepali or English months that predicts what this month and the next will cost. *Masanta* (मसान्त) means the end of the month.

A REST API in Go. It keeps the budget, works out the forecast, imports from Cashew, Excel and bank statements, and sends reminders. The [phone app](https://github.com/rsresta07/masanta-app) works offline and never calls it.

```
browser ──> masanta-ui (Next.js, passes /api/* on) ──> masanta-api (Go) ──> PostgreSQL
                                                         ├──> Google: checks sign-ins
                                                         ├──> Nepal Rastra Bank: exchange rates
                                                         └──> Firebase: push messages (optional)
```

## Quick start

You need Go 1.25.5 or newer, PostgreSQL, and a Google client ID ([how to get one](./docs/deploy.md#1-google-sign-in)).

```sh
make configure     # makes .env from .env.example and downloads packages
createdb budget_db # or any name; put it in .env
make dev           # http://localhost:8080, restarts on changes when air is installed
curl localhost:8080/health
```

There is nothing else to run: the API creates and updates its tables when it starts. Then start [masanta-ui](https://github.com/rsresta07/masanta-ui).

## Environment variables

Read from the environment, then from `.env`. Never commit `.env`.

| Name | Default | Purpose |
|---|---|---|
| `DB_HOST`, `DB_USER`, `DB_NAME` | none, **required** | Database |
| `DB_PASSWORD` | empty | Database password |
| `DB_PORT` | `5432` | |
| `DB_SSLMODE` | `require`; `disable` on this computer | Encryption to the database |
| `JWT_SECRET` | none, **required** | Signs sessions. Long and random; changing it signs everyone out |
| `GOOGLE_CLIENT_ID` | empty | Without it nobody can sign in |
| `PORT` | `8080` | |
| `TZ` | `Asia/Kathmandu` | When a day and a month begin |
| `RATE_LIMIT_PER_REQUEST` | `10` | Requests a second for one person; `0` turns general limits off |
| `ALLOWED_ORIGINS` | `http://localhost:3000,http://127.0.0.1:3000` | Only when a browser calls the API directly |
| `BACKUP_DIR` | `backups` | Where automatic backups go |
| `FIREBASE_SERVICE_ACCOUNT` | empty | **Secret.** Service account key, as JSON or base64 |
| `FIREBASE_WEB_API_KEY`, `FIREBASE_WEB_APP_ID`, `FIREBASE_WEB_VAPID_KEY` | empty | With the one above, all four or none: notifications |

`TEST_DATABASE_URL` is only for tests, see [Commands](#commands).

## Structure

```
.
├── main.go                # Settings, routes, middleware, start
├── env.go                 # .env and the database address
├── cmd/                   # HTTP handlers and the budget rules
├── bs/                    # Nepali (Bikram Sambat) and English calendar, festival days
├── xlsx/                  # Reads the Excel workbook, and holds the forecast
├── cashew/                # Reads Cashew's export file
├── nlp/                   # Guesses a category for bank statement lines
├── notify/                # Notification queue and Firebase
├── db/                    # Connection and starter categories
├── migration/             # SQL migrations, built into the program
├── docs/                  # Developer documentation
└── render.yaml            # Hosting on Render
```

## Developer Documentation (`docs/`)

| Topic | What it covers |
|---|---|
| [API basics](./docs/api-basics.md) | Sessions, shared budgets, lists, errors, rate limits |
| [Database](./docs/database.md) | Every table, and how migrations run |
| [Sign-in and shared budgets](./docs/sign-in-and-sharing.md) | Google sign-in, sessions, sharing a budget |
| [Months and budget](./docs/months-and-budget.md) | Nepali or English months, carry-over, needs, wants and savings |
| [Entries and categories](./docs/entries-and-categories.md) | Spending, income, transfers, loans, categories |
| [Goals and accounts](./docs/goals-and-accounts.md) | Savings goals, savings accounts, currencies |
| [Forecast](./docs/forecast.md) | How this month and next month are predicted |
| [Planner](./docs/planner.md) | Bills, limits, planned costs, debts, tags, cash flow, net worth, insights |
| [Imports](./docs/imports.md) | Cashew, Excel workbook, bank CSV |
| [Backup and export](./docs/backup-and-export.md) | JSON backup, CSV, automatic backups |
| [Notifications](./docs/notifications.md) | Rules, queue, devices |
| [Deploy](./docs/deploy.md) | Putting it online for free |
| [ADR 1: Rate limiting](./docs/adr/0001-rate-limiting.md) | Why the limits are what they are |
| [ADR 2: Nepali or English months](./docs/adr/0002-nepali-or-english-months.md) | Why the choice belongs to a budget, and why changing it converts the months |

How to write these: [DOCS.md](./DOCS.md). Rules for changing the code: [AGENTS.md](./AGENTS.md).

## Commands

| Command | Does |
|---|---|
| `make dev` | Runs the API, with live reload when `air` is installed |
| `make run` | Runs it once |
| `make build` | Builds `build/main` |
| `make test` | Runs the tests |
| `make lint` | `go vet` |
| `make migration_generate name=add_something` | Starts a new migration (needs `goose`) |
| `make migration_status` | Shows which migrations ran (needs `goose`) |

Before pushing:

```sh
go vet ./... && go test ./... && go build ./...
```

Tests that need a database are skipped unless you name one. They change and drop tables, so **only ever use a throwaway database**:

```sh
TEST_DATABASE_URL='postgres://postgres:password@localhost/masanta_test?sslmode=disable' go test ./cmd ./notify
```
