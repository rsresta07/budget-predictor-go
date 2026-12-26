package cmd

import (
	"fmt"
	"net/http"
	"time"

	"masanta-api/bs"
	"masanta-api/db"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
)

// Which months a budget runs by: docs/adr/0002-nepali-or-english-months.md. The choice sits in the owner's row
// in users. Whatever writes to a month, or anything kept by month, starts with beginBudget: it holds that row,
// so the calendar can't change halfway.

const errOtherCalendar = entryError("The months of this budget were just changed. Reload the page and try again.")

func readCalendar(q sqlx.Queryer, userID, lock string) (bs.Calendar, error) {
	var name string
	if err := sqlx.Get(q, &name, `SELECT budget_calendar FROM users WHERE id = $1`+lock, userID); err != nil {
		return bs.Nepali, err
	}
	cal, ok := bs.ParseCalendar(name)
	if !ok {
		return cal, fmt.Errorf("unknown calendar %q", name)
	}
	return cal, nil
}

func budgetCalendar(q sqlx.Queryer, userID string) (bs.Calendar, error) {
	return readCalendar(q, userID, "")
}

// lockCalendar keeps the calendar as it is until the transaction ends. Others may do the same.
func lockCalendar(tx *sqlx.Tx, userID string) (bs.Calendar, error) {
	return readCalendar(tx, userID, " FOR SHARE")
}

// lockToChange waits for everyone in lockCalendar and keeps them out until the transaction ends.
func lockToChange(tx *sqlx.Tx, userID string) (bs.Calendar, error) {
	return readCalendar(tx, userID, " FOR UPDATE")
}

func beginBudget(userID string) (*sqlx.Tx, bs.Calendar, error) {
	tx, err := db.DB.Beginx()
	if err != nil {
		return nil, bs.Nepali, err
	}
	cal, err := lockCalendar(tx, userID)
	if err != nil {
		_ = tx.Rollback()
		return nil, cal, err
	}
	return tx, cal, nil
}

// sameCalendar checks what a request says its month numbers mean. Clients from before the choice say nothing
// and mean Nepali months.
func sameCalendar(said string, cal bs.Calendar) bool {
	c, ok := bs.ParseCalendar(said)
	return ok && c == cal
}

func title(cal bs.Calendar) string {
	if cal == bs.English {
		return "English"
	}
	return "Nepali"
}

func otherCalendar(c echo.Context, cal bs.Calendar) error {
	return c.JSON(http.StatusConflict, map[string]string{"error": "This budget now runs by " + title(cal) + " months. Reload the page and try again."})
}

// SetCalendarHandler changes which months the budget runs by. Only the owner may: it changes what everyone sees.
func SetCalendarHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	if actorOf(c, userID) != userID {
		return c.JSON(http.StatusForbidden, map[string]string{"error": "Only the budget's owner can change its months."})
	}
	var req struct {
		Calendar string `json:"calendar"`
	}
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	to, known := bs.ParseCalendar(req.Calendar)
	if !known || req.Calendar == "" {
		return bad(c, "calendar must be nepali or english")
	}
	now := time.Now()
	from, err := EnsureCurrentMonths(userID, now)
	if err != nil {
		return fail(c, err)
	}
	if from != to {
		if _, err := runBackup(userID, now); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Nothing was changed: a safety backup could not be made first."})
		}
		rates, err := entryRates()
		if err != nil {
			return fail(c, err)
		}
		tx, err := db.DB.Beginx()
		if err != nil {
			return fail(c, err)
		}
		defer func() { _ = tx.Rollback() }()
		if from, err = lockToChange(tx, userID); err != nil {
			return fail(c, err)
		}
		if from != to { // someone else was not faster
			if err := changeCalendar(tx, userID, from, to, now, rates); err != nil {
				return entryFail(c, err)
			}
			if err := tx.Commit(); err != nil {
				return fail(c, err)
			}
		}
	}
	return c.JSON(http.StatusOK, map[string]string{"calendar": to.String()})
}
