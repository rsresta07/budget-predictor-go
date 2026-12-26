# Backup and Export (Backend)

Everything a person owns in one JSON file, which the web app and the phone app can both open. Also a CSV for spreadsheets, and weekly copies on the server.

Web side: [import-and-backup.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/import-and-backup.md). Phone: [backup.md](https://github.com/rsresta07/masanta-app/blob/main/docs/backup.md).

---

## 1. HTTP Endpoints

| Method | Path | Handler | Notes |
|---|---|---|---|
| GET | `/export?format=json` | `ExportHandler` | `masanta-backup-<date>.json` |
| GET | `/export?format=csv` | `ExportHandler` | `masanta-ledger-<date>.csv`; can't be restored |
| POST | `/import/backup?mode=merge` | `RestoreBackupHandler` | Field `file`, up to 20 MB |
| GET | `/settings/backup` | `GetBackupSettingsHandler` | `{enabled, last_backup_at, files}` |
| PUT | `/settings/backup` | `SetBackupSettingsHandler` | `{enabled}` |
| POST | `/settings/backup/run` | `RunBackupNowHandler` | One now |
| GET | `/settings/backup/files/:name` | `DownloadBackupHandler` | Your own files only |

---

## 2. The JSON file

| Key | Holds |
|---|---|
| `exported_at` | When |
| `calendar` | `english` when the months are English ones. Missing for Nepali |
| `months` | Months with incomes, expenses, accounts |
| `transactions` | Entries, except loans |
| `loans` | Lent and borrowed, apart because older versions refuse those kinds |
| `categories`, `savings`, `recurring`, `allowances`, `tags`, `planned` | |
| `debts` | With `history`, the balance in earlier months |
| `account_prefs` | Which accounts are savings |
| `goal_places` | Which account holds how much of each goal |

The phone app adds keys of its own, such as `goal_moves` and `cashew`. The API skips keys it does not know.

**This file is a contract with the phone app.** Adding a field is fine. Renaming or removing one breaks files people already saved.

---

## 3. Workflows & Edge Cases

**Restore**

- `merge` (default) adds what is missing and never changes a month that exists.
- `replace` clears your data first.
- All of it or nothing. The answer counts what was added and what was `skipped`.
- After `replace`, the budget runs by the months of the file, Nepali or English. `merge` is refused with a `400` when the two differ. So is a file that mixes them. The month names count when the file does not say.
- Files from older versions work: missing keys are treated as empty.

**Automatic backups**

1. Checked at start and every hour.
2. Everyone whose last one is a week old gets a new file, unless they turned it off.
3. The newest 8 are kept, in `BACKUP_DIR/<user id>/`.

---

## 4. Current Scope & Limitations

- On Render's free plan the disk is wiped at each restart, so automatic backups do not last there. Download the JSON instead.
- The files are not encrypted.
- `replace` makes no safety copy first. Download a backup before using it.
- Exchange rates, notifications and people you share with are not in the file.

---

## 5. Source Files Reference

* [cmd/export.go](../cmd/export.go): the file's shape, JSON and CSV
* [cmd/restore.go](../cmd/restore.go): reading it back
* [cmd/backup.go](../cmd/backup.go): automatic backups
