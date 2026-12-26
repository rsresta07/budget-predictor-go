# Notifications (Backend)

Optional reminders through Firebase, sent once each and kept in a list. Without the four `FIREBASE_*` values nothing is queued, and the web app shows nothing about it.

Web side: [notifications.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/notifications.md). Setting it up: [Deploy](./deploy.md#6-notifications-optional).

---

## 1. Overview

```
StartNotifications (cmd/notifications.go)
└── notify.Service.Start
    ├── every 10 minutes   rules look for what should be sent  ->  notifications (PENDING)
    ├── every 30 seconds   takes what is due, sends it          ->  Firebase  ->  devices
    └── every day          removes devices and finished notifications older than 90 days
```

All three also run at start, so a server that slept catches up.

---

## 2. What is sent

| Category | When | Opens |
|---|---|---|
| `bills` | Two days before a repeating bill is due, and on the day | `/planner` |
| `budget` | Needs, wants or a limit at 80% and 100%; up to 2 unusual categories; spending ahead of the usual pace | `/workbook` |
| `idle` | Nothing added for 3 days, and again after 7. Between 19:00 and 22:00. Stops after two weeks | `/?add=1` |
| `summary` | The last two days of a month, once, from 8:00 | `/` |

Texts never hold amounts: they show on lock screens and pass through Google.

---

## 3. Database

| Table | Holds |
|---|---|
| `push_tokens` | One row per device. A device where someone else signs in moves to them |
| `notifications` | The list and the queue. `dedupe_key` makes each one happen once |
| `notification_prefs` | Categories switched off. No row means on |
| `notification_deliveries` | What happened on each device, with only the start of its token |

Migration: [00017_notifications.sql](../migration/00017_notifications.sql).

---

## 4. HTTP Endpoints

They always act on the person who signed in, also inside a shared budget. All but the first answer 503 when notifications are off.

| Method | Path | Handler | Notes |
|---|---|---|---|
| GET | `/notifications/push/config` | `PushConfigHandler` | `{enabled, config}`; nothing in it is secret |
| GET | `/notifications/push/status` | `PushStatusHandler` | `{enabled, devices}` |
| POST | `/notifications/push/subscribe` | `SubscribePushHandler` | `{token, device_type}` |
| POST | `/notifications/push/unsubscribe` | `UnsubscribePushHandler` | `{token}` |
| POST | `/notifications/push/test` | `TestPushHandler` | 409 without a device |
| GET | `/notifications` | `ListNotificationsHandler` | Paged. `summary`: `{unread}` |
| GET | `/notifications/unread-count` | `UnreadNotificationsHandler` | `{count}` |
| POST | `/notifications/read-all` | `ReadNotificationsHandler` | |
| POST | `/notifications/:id/read` | `ReadNotificationsHandler` | |
| GET | `/notifications/preferences` | `GetNotificationPrefsHandler` | |
| PUT | `/notifications/preferences` | `SetNotificationPrefHandler` | `{category, push_enabled}` |

---

## 5. Workflows & Edge Cases

- **Status:** `PENDING` to `PROCESSING`, then `SENT`, `SKIPPED` (switched off, no device, or older than a day) or `FAILED`.
- **Trying again:** up to 5 attempts, with waits of 2, 4, 8 and 16 minutes.
- **Several servers:** rows are locked while being sent, so nothing goes out twice.
- **Dead devices** that Firebase no longer knows are removed.
- **A wrong setting** is named in the log and turns notifications off. The API keeps running.

---

## 6. Current Scope & Limitations

- A sleeping server sends nothing. A timer that opens `/health` twice a day solves it: [Deploy](./deploy.md#6-notifications-optional).
- Times follow `TZ`, the same for everyone.
- Members of a shared budget get reminders about their own budget, not the shared one.

---

## 7. Source Files Reference

* [cmd/notify_rules.go](../cmd/notify_rules.go): what to send and when
* [cmd/notifications.go](../cmd/notifications.go): start and endpoints
* [notify/service.go](../notify/service.go): the loops
* [notify/repository.go](../notify/repository.go): all its SQL
* [notify/sender.go](../notify/sender.go), [notify/config.go](../notify/config.go): Firebase
