# ADR-0001: Rate limiting

**Status:** Accepted
**Date:** 2026-12-26
**Applies to:** all Masanta projects

## Context

Anyone with a Google account can sign in, and everything runs on free plans: one Render instance that sleeps, one small Neon database. The risk is not large traffic but one person or script using up that instance.

```
browser ──> Vercel (web app, /api/* passed on) ──> Render (Go API) ──> Neon
phone app ──> its own SQLite; only asks the bank for exchange rates, when tapped
```

What was there: one limit per internet address, off when `RATE_LIMIT_PER_REQUEST` was missing, and a per-person limit on notifications only.

- Many homes in Nepal share one address, so counting only addresses can lock out neighbours.
- The address comes from `X-Forwarded-For`. Anyone calling the API directly can make it up.
- An import of 50 MB cost as much of the allowance as reading one line.

## Decision

Limit in the API only, in memory, in layers:

| Who is counted | Routes | Limit |
|---|---|---|
| Address | All except `/health` | 30 a second, bursts of 180 |
| Address | `POST /auth/google` | 20 a minute |
| Signed-in person | All signed-in routes together | 10 a second, bursts of 60 |
| Signed-in person | Imports, previews, exports, server backups (together) | 10 a minute |
| Signed-in person | Adding someone to a budget; it tells whether an email has an account | 20 an hour |
| Signed-in person | Push subscribe and unsubscribe / test | 30 / 5 a minute |
| Everyone together | Fetching exchange rates by hand | Once a minute after one that worked; otherwise the stored ones |

Over a limit, the answer is `429` with `Retry-After` in seconds and `{"error": "..."}` in plain words. `RATE_LIMIT_PER_REQUEST` is the "10 a second" for a person, and an address gets three times that, so neighbours sharing one have room. It is 10 when missing and only `0` turns them off.

The person is taken from the signed session, so that limit cannot be dodged with a made-up address.

### Other projects

- **Web:** nothing to add. It has no server code of its own, already shows the API's message, and keeps offline entries on a `429` to send later.
- **Phone:** nothing to add. No server, and the refresh button is off while it works.
- **Vite (old):** nothing to add. A browser app with no server.

## Options considered

| | A. In the API's memory (chosen) | B. Counters in Redis or Postgres | C. At the edge (Vercel or Cloudflare) |
|---|---|---|---|
| Complexity | Low; libraries already in use | Medium; one more service, or a write per request | Low, but set up outside the code |
| Cost | None | A service, or load on the small database | Depends on the plan |
| Several API instances | Each counts for itself | Counts together | Counts together |
| Knows the person | Yes | Yes | No |
| Survives a restart | No | Yes | Yes |

B solves a problem that one instance does not have. C cannot tell people apart, and the API's own address would still be open.

## Consequences

- One account can no longer keep the server busy with imports, and people sharing an address have room for about three busy homes at once.
- Counts are lost when the instance restarts or sleeps. That is acceptable: nothing here protects a password.
- Someone who calls the API directly with made-up addresses avoids the address limit. They reach only the sign-in check and the "not signed in" answer, neither of which touches the database without a valid token. This does not stop a real flood; that is the host's job.

## Revisit when

- The API runs on more than one instance: move the counters to Redis (option B).
- People report "Too many requests" in normal use: raise `RATE_LIMIT_PER_REQUEST` first.
- The API's own address is abused: have the web app send a shared secret and trust `X-Forwarded-For` only with it.
