# Imports (Backend)

Three ways to bring data in: Cashew's export, the Excel budget workbook, and a bank statement as CSV. Restoring Masanta's own backup is in [Backup and export](./backup-and-export.md).

Web side: [import-and-backup.md](https://github.com/rsresta07/masanta-ui/blob/main/docs/import-and-backup.md). The phone reads Cashew files [by itself](https://github.com/rsresta07/masanta-app/blob/main/docs/cashew-updates.md).

---

## 1. HTTP Endpoints

All take the file as `multipart/form-data` in the field `file`, and share a limit of 10 a minute.

| Method | Path | Handler | Largest file |
|---|---|---|---|
| POST | `/import/cashew/preview` | `PreviewCashewHandler` | 50 MB. Writes nothing |
| POST | `/import/cashew` | `ImportCashewHandler` | 50 MB. Choices as JSON in `options` |
| POST | `/budget/import-xlsx` | `ImportWorkbookToDBHandler` | No limit of its own |
| POST | `/transactions/preview` | `PreviewImportHandler` | 5 MB. Writes nothing |
| POST | `/transactions/bulk` | `BulkUploadHandler` | 5 MB |

The two `/import` routes always fill your own budget, also inside a shared one.

---

## 2. Cashew

Cashew has no API. Its Settings, Export gives a data file (`.sql` or `.sqlite`) that is a plain SQLite database. The upload is kept in a private temporary file, opened read-only and removed. [cashew/read.go](../cashew/read.go) also reads files of older Cashew versions, and [cashew/build.go](../cashew/build.go) turns the list into the months of your budget, Nepali or English:

- Transfers and balance corrections are neither spending nor income.
- Loans are lines of their own. A settled loan is only listed.
- What a goal paid for is spending, and comes out of the goal.
- Goal money is taken out of the account balances, because Masanta counts it apart.
- The start of a month is worked back from its real end, so "left" matches the real balance.
- An account used only for saving is suggested as a savings account.

| Option | Means |
|---|---|
| `existing` | Months that have figures here: `keep` (default) or `replace` |
| `buckets` | Category to bucket. Left out: how it was used here before, else a guess from the name |
| `transactions`, `goals`, `recurring`, `limits` | What to bring in |
| `savings_accounts` | Accounts kept apart. Left out: earlier choices stay |

**Repeating it is safe.** Months are matched by name and entries by their Cashew id. A month marked `source = 'cashew'` is refreshed each time; any change made in the app removes the mark. Before `replace`, a backup is made on the server; if that fails, nothing changes.

---

## 3. Excel workbook

Each sheet named like a Nepali month becomes that month; a sheet without a year is the latest such month that has begun. Months that exist are updated line by line, and goals from the plan sheet are added or updated. A budget with English months refuses the workbook.

---

## 4. Bank statement (CSV)

1. **Preview** answers the headers, some rows, the delimiter and a guess of which column is what.
2. **Import** takes `date_col`, `desc_col`, `amount_col` and `has_header`. Answers `{imported_count, duplicate_count, invalid_count}`.

- The same description, amount and day is skipped.
- Day comes before month in dates that could be either.
- [nlp/](../nlp/matcher.go) guesses a category by comparing words.
- **Rows are only listed.** They change no month and no forecast.

---

## 5. Current Scope & Limitations

- The bank import drops the sign, so money coming in is listed as spending too.
- The workbook import does not write goals to `savings_ledger`, so net worth in earlier months counts them at today's amount.
- The workbook import does not remove lines that are gone from the sheet.

---

## 6. Source Files Reference

* [cmd/cashew_import.go](../cmd/cashew_import.go): preview, choices, saving
* [cashew/read.go](../cashew/read.go), [cashew/build.go](../cashew/build.go): reading Cashew
* [xlsx/parser.go](../xlsx/parser.go), [cmd/budget_handlers.go](../cmd/budget_handlers.go): workbook
* [cmd/importer.go](../cmd/importer.go), [nlp/matcher.go](../nlp/matcher.go): bank statement
