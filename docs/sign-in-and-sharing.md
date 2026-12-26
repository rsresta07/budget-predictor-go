# Sign-in and Shared Budgets (Backend)

Google is the only way in. A signed-in person can share their budget with other accounts, who then work in it as if it were theirs.

Web side: [sign-in-and-sharing.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/sign-in-and-sharing.md).

---

## 1. HTTP Endpoints

| Method | Path | Handler | Notes |
|---|---|---|---|
| GET | `/auth/config` | `AuthConfigHandler` | Public. `{google_client_id}`, empty when not set |
| POST | `/auth/google` | `GoogleLoginHandler` | Public. `{credential}`: Google's ID token. Sets the cookie |
| POST | `/logout` | `LogoutHandler` | Public. Clears the cookie |
| GET | `/me` | `MeHandler` | `{user_id, email, name, picture}` |
| GET | `/household` | `GetHouseholdHandler` | `{active, you, owner, is_owner, members, workspaces}` |
| POST | `/household/members` | `AddHouseholdMemberHandler` | `{email}`. Owner only. 404 when there is no such account |
| DELETE | `/household/members/:id` | `RemoveHouseholdMemberHandler` | The owner removes someone, or a member leaves |
| GET | `/household/activity` | `HouseholdActivityHandler` | `{people}`: who spent and saved what this month |

---

## 2. Signing in

1. The web app shows Google's button with the client ID from `/auth/config` and sends the token it gets back.
2. The API checks the signature against Google's public keys, and that the token is for this app, comes from Google, has not expired and has a verified email. Google's keys are kept for as long as Google allows.
3. The account is found by Google's permanent id. If there is none, an older account with the same email is linked, with all its data. Otherwise a new one is made with 14 starter categories.
4. The API signs its own token (HS256, 30 days) and sets it as a cookie: HttpOnly, SameSite=Lax, and Secure over HTTPS.

An email that belongs to a different Google login is refused with 409.

---

## 3. Shared budgets

`JWTMiddleware` puts three ids on each request:

| Id | Is |
|---|---|
| `actor_id` | Who signed in, always |
| `workspace_id` | Whose budget is open |
| `user_id` | Whose data the handler reads and writes: the owner's in a shared budget |

- `X-Workspace` names the owner. Without membership the answer is 403.
- `/settings`, `/import`, `/household`, `/me` and `/notifications` always act on the person who signed in, also inside a shared budget.
- Members can do everything in the budget except add people.
- Each change of a category is written to `entry_log` with who did it. Activity counts Future You as saved, never as spent.

---

## 4. Current Scope & Limitations

- Sessions can't be ended from the server one by one. Changing `JWT_SECRET` ends all of them.
- A person must have signed in once before they can be added. No invitation is sent.
- There are no roles, such as read only.
- There is no endpoint to delete an account.

---

## 5. Source Files Reference

* [cmd/google_auth.go](../cmd/google_auth.go): checking Google's token, finding or making the account
* [cmd/auth.go](../cmd/auth.go): session cookie, sign out, `/me`
* [cmd/middleware.go](../cmd/middleware.go): session and `X-Workspace`
* [cmd/household.go](../cmd/household.go): members and activity
* [migration/00013_household.sql](../migration/00013_household.sql), [migration/00014_google_auth_cashew.sql](../migration/00014_google_auth_cashew.sql)
