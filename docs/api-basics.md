# API Basics (Backend)

What every endpoint has in common: who is asking, whose budget it is, how lists and errors look. Routes are mounted in [main.go](../main.go).

---

## 1. Path of a request

```
request
├── CORS                       only matters when a browser calls the API directly
├── LimitVisitors              per internet address
├── JWTMiddleware              401 without a valid session, 403 for a budget not shared with you
├── LimitPeople                per signed-in person
├── costly / PerMinute / ...   on a few routes
└── handler
```

Public routes: `GET /health`, `GET /auth/config`, `POST /auth/google`, `POST /logout`. Everything else needs a session.

| Method | Path | Handler | Notes |
|---|---|---|---|
| GET | `/health` | in `main.go` | `{"status":"healthy"}`. Not rate limited; does not check the database |

---

## 2. Session

The session is a token in an HttpOnly cookie named `token`. `Authorization: Bearer <token>` works too, for tools such as Postman. See [Sign-in and shared budgets](./sign-in-and-sharing.md).

To work in a budget someone shared with you, send `X-Workspace: <owner's user id>`.

---

## 3. Lists

`?page=1&limit=20&search=...`. A page holds 1 to 20 items.

```json
{ "items": [], "total": 0, "page": 1, "limit": 20, "has_more": false, "summary": {} }
```

- `summary` describes the whole list, not only the page. Lists without totals leave it out.
- `/budget/history`, `/budget/bucket-categories` and `/budget/months/:id/expenses` give 10 a page unless you ask for more.
- Not paged: `/loans`, `/transactions/totals` (largest 20), `/budget/networth`, `/budget/calendar`, `/household`, `/notifications/preferences`.
- `/budget/cashflow` pages its `events` and has no `items`.

---

## 4. Values

| Kind | Form |
|---|---|
| Money | A number in NPR with up to 2 decimals. Account balances are in the account's own `currency` |
| Date | `"YYYY-MM-DD"` |
| Month | `bs_year` and `bs_month` in the calendar of the budget: `2083` and 1 = Baisakh to 12 = Chaitra, or `2026` and 1 = January to 12 = December. Send `calendar` (`nepali` or `english`) with them; left out means Nepali |
| Bucket | `"Fundamentals"` (needs), `"Fun Bucket"` (wants), `"Future You"` (savings) |

---

## 5. Errors

`{"error": "A sentence that can be shown as it is."}`

| Status | Means |
|---|---|
| 400 | Something in the request is wrong or not allowed |
| 401 | Not signed in, or the session ended |
| 403 | That budget is not shared with you, or only the owner may do this |
| 404 | It does not exist, or is not yours |
| 409 | It exists already, can't be done now, or was meant for the other kind of months |
| 429 | Too many requests; `Retry-After` says how many seconds to wait |
| 500 | A server fault |
| 502 | Firebase refused a test message |
| 503 | Google sign-in or notifications are not set up on this server |

---

## 6. Rate limits

| Who | Routes | Limit |
|---|---|---|
| Address | All except `/health` | 30 a second, bursts of 180 |
| Address | `POST /auth/google` | 20 a minute |
| Person | All signed-in routes | 10 a second, bursts of 60 |
| Person | Imports, previews, export, server backups, together | 10 a minute |
| Person | `POST /household/members` | 20 an hour |
| Person | `PUT /budget/calendar` | 10 an hour |
| Person | Push subscribe, unsubscribe / test | 30 each / 5 a minute |

The first and third follow `RATE_LIMIT_PER_REQUEST`. Counts live in memory. Reasons: [ADR 1](./adr/0001-rate-limiting.md).

---

## 7. Current Scope & Limitations

- There is no version in the paths. A change that breaks the web app must ship with it.
- Uploads are limited per import, but there is no limit on the size of other request bodies.
- A 500 answer can contain the database's own error text.
- [budget-tracker.postman_collection.json](../budget-tracker.postman_collection.json) holds only a few requests. The tables in these docs are complete.

---

## 8. Source Files Reference

* [main.go](../main.go): routes and middleware
* [cmd/middleware.go](../cmd/middleware.go): session and shared budget
* [cmd/paging.go](../cmd/paging.go): lists
* [cmd/rate_limit.go](../cmd/rate_limit.go): limits
* [cmd/planner.go](../cmd/planner.go): `uid`, `bad` and `fail`, the shared answers
