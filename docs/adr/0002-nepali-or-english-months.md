# ADR-0002: Nepali or English months

**Status:** Accepted and built. Not deployed yet
**Date:** 2026-12-26
**Decider:** the owner
**Applies to:** the API and the website. The phone app has its own version

## Context

The phone app can run a budget by Nepali or by English months. The website and this API only knew Nepali ones. The owner wanted the same choice here.

What the design has to respect:

- One server works for many people at once, so a setting for the whole program (what the phone uses) can't work.
- A budget can be shared, and open on several devices.
- Some amounts have no date: bills added for a whole month, and totals typed by hand.
- The same data must give the same figures here and on the phone, and Nepali budgets must not change at all.
- Free plans: one instance that sleeps, and a disk that is emptied on restart.
- Rule B-6 in `AGENTS.md` allowed only Nepali months. It was changed with this decision.

**There was already a risk.** `restoreBackup` took any month name, and `normalizeLegacyMonths` then renamed what it did not know, on ordinary requests. Tried before step 1:

| Month in the file | Became |
|---|---|
| October 2026 | Ashwin 2083 |
| November 2026 | Kartik 2083 |
| December 2026 | Poush 2083 |

The dates changed but the totals did not, and Mangsir was missing. So a backup with English months from the phone went wrong without a message.

## Decision

1. **Refuse English months until they are supported**, and never rename them. This goes out first, alone.
2. **The choice belongs to the budget**, in a new column `users.budget_calendar`, Nepali by default. Everyone in a shared budget sees the same months. Only the owner changes it.
3. **A month carries its calendar.** `bs.Month` gets a calendar field, and `bs.Containing` must be told which one, so the compiler finds every place that forgets.
4. **Changing converts the stored months once**, in one transaction, by the same rules as the phone.
5. **Both apps are tested with the same made-up budgets**, before and after a change.

### Contract

| Request | Change |
|---|---|
| `GET /budget/months` | Also returns `calendar`: `nepali` or `english` |
| `PUT /budget/calendar` | New. `{"calendar": "english"}`. Owner only, otherwise 403. Limited per person and hour |
| `POST /budget/months`, `/budget/recurring`, `/budget/planned` | Optional `calendar`; missing means Nepali. 409 when the budget uses the other one, so an old tab can't save a bill on the wrong day |
| `bs_year`, `bs_month`, `due_day`, `due_month` | Same names, read in the budget's calendar |
| Backup file | Optional `calendar`, as the phone writes it. "Replace" follows the file; "merge" is refused when the calendars differ |

### Two requests at once

A request that began before a change could add "Poush 2083" after it. The change locks the owner's row in `users`. Everything that makes or changes a month takes a shared lock on that row and reads the calendar again.

## Options considered

| | A. Convert once (chosen) | B. Work months out on each request | C. Keep both sets of months |
|---|---|---|---|
| Complexity | Medium: one careful change | High: every query and total changes | High: every entry is written twice |
| Amounts without a date | Move with their month | No month to put them in | Need a rule on every write |
| Cost per request | None | More work on a small instance | Twice the rows and writes |
| Switching back | Convert again | Free | Free |
| Risk | In one place, easy to test | Spread over the whole API | The two sets drift apart |

**Where the choice is stored:** `users` rather than `user_settings`, because the row always exists and can be locked. Per viewer instead of per budget was left out: two people would see different totals for one budget.

**One shared conversion, called by the phone:** left out. The phone must work offline and sends nothing.

## Trade-offs

- Switching often is slower than in B, but people will do it once, and ordinary requests stay as they are.
- The conversion exists twice, in Go and TypeScript. The shared test budgets are what keeps them equal.
- There is no undo button. The website offers a backup before the change, and changing back restores the months. When money came back in a later month, the split between those months can differ; the sums do not.

## Consequences

**Easier:** backups move freely between phone and website, whichever months they use.

**Harder:**

- `entry_log` hangs on months and is deleted with them, so its rows must be moved to the new months first.
- `xlsx/` recognises only Nepali names. It needs the English ones too, or the time of year silently stops counting.
- The Excel workbook has Nepali months. Its import is refused for English budgets at first.
- **Once someone uses English months, never go back to a version from before step 1:** it would rename them.

**Look at again:** a real undo if people switch often; one place for the conversion if a third app comes.

## Action items

1. [x] Refuse a restore with English months, stop renaming them, and test both
   - [ ] Deploy it alone
2. [x] Add the column, the calendar in `bs.Month`, and pass it everywhere. Compare Nepali forecasts before and after: they must be identical
3. [x] Add the conversion, the locks, `PUT /budget/calendar` and the shared test budgets
4. [x] Follow `calendar` in backups, the Cashew import and notifications
5. [x] Website: the choice in Settings, date picker, bills, plans, year page and texts
6. [x] Say in B-6 that both calendars work, and change M-15 and M-47 in the phone app. Remove its warning about the website
7. [x] Update `docs/` in all three projects
8. [ ] Deploy the API first, then the website: the new website asks for `PUT /budget/calendar`
