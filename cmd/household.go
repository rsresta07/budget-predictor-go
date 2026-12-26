package cmd

import (
	"errors"
	"masanta-api/db"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v4"
)

// personalPath lists routes that always act on the signed-in person, even inside a shared budget:
// restoring a backup, backup settings, notifications and managing the household itself.
func personalPath(path string) bool {
	for _, p := range []string{"/settings", "/import", "/household", "/me", "/notifications"} {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func isHouseholdMember(ownerID, memberID string) (bool, error) {
	var n int
	err := db.DB.Get(&n, `SELECT COUNT(*) FROM household_members WHERE owner_id = $1 AND member_id = $2`, ownerID, memberID)
	return n > 0, err
}

type spendRow struct {
	Category string
	Bucket   string
	Amount   float64
}

// entryDeltas is how each (category, bucket) changed between the stored month and the incoming one.
func entryDeltas(old, incoming []spendRow) []spendRow {
	key := func(r spendRow) string { return strings.ToLower(r.Category) + "\x00" + r.Bucket }
	sum := map[string]*spendRow{}
	add := func(r spendRow, sign float64) {
		k := key(r)
		if cur, ok := sum[k]; ok {
			cur.Amount += sign * r.Amount
			return
		}
		sum[k] = &spendRow{Category: r.Category, Bucket: r.Bucket, Amount: sign * r.Amount}
	}
	for _, r := range old {
		add(r, -1)
	}
	for _, r := range incoming {
		add(r, 1)
	}
	var out []spendRow
	for _, r := range sum {
		if math.Abs(r.Amount) >= 0.005 {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Category < out[j].Category })
	return out
}

// logEntries records who changed what in a month so a shared budget can show who spent what.
func logEntries(tx *sqlx.Tx, ownerID, actorID, monthID string, incoming []spendRow) error {
	var stored []struct {
		Category string  `db:"category"`
		Bucket   string  `db:"bucket"`
		Amount   float64 `db:"amount"`
	}
	if err := tx.Select(&stored, `SELECT category, bucket, amount FROM month_expenses WHERE month_id = $1`, monthID); err != nil {
		return err
	}
	old := make([]spendRow, 0, len(stored))
	for _, s := range stored {
		old = append(old, spendRow{s.Category, s.Bucket, s.Amount})
	}
	for _, d := range entryDeltas(old, incoming) {
		if _, err := tx.Exec(`INSERT INTO entry_log (owner_id, actor_id, month_id, category, bucket, delta) VALUES ($1, $2, $3, $4, $5, $6)`,
			ownerID, actorID, monthID, d.Category, d.Bucket, d.Amount); err != nil {
			return err
		}
	}
	return nil
}

type householdPerson struct {
	UserID string `json:"user_id" db:"id"`
	Email  string `json:"email" db:"email"`
}

type householdView struct {
	Active     string            `json:"active"`
	You        householdPerson   `json:"you"`
	Owner      householdPerson   `json:"owner"`
	IsOwner    bool              `json:"is_owner"`
	Members    []householdPerson `json:"members"`
	Workspaces []householdPerson `json:"workspaces"`
}

func GetHouseholdHandler(c echo.Context) error {
	actor, _ := c.Get("actor_id").(string)
	ws, _ := c.Get("workspace_id").(string)
	if actor == "" || ws == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	v := householdView{Active: ws, IsOwner: actor == ws, Members: []householdPerson{}, Workspaces: []householdPerson{}}
	if err := db.DB.Get(&v.You, `SELECT id, email FROM users WHERE id = $1`, actor); err != nil {
		return fail(c, err)
	}
	if err := db.DB.Get(&v.Owner, `SELECT id, email FROM users WHERE id = $1`, ws); err != nil {
		return fail(c, err)
	}
	if err := db.DB.Select(&v.Members, `SELECT u.id, u.email FROM household_members h JOIN users u ON u.id = h.member_id WHERE h.owner_id = $1 ORDER BY u.email`, ws); err != nil {
		return fail(c, err)
	}
	if err := db.DB.Select(&v.Workspaces, `SELECT u.id, u.email FROM household_members h JOIN users u ON u.id = h.owner_id WHERE h.member_id = $1 ORDER BY u.email`, actor); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, v)
}

// AddHouseholdMemberHandler lets the budget's owner share it with an existing account.
func AddHouseholdMemberHandler(c echo.Context) error {
	actor, _ := c.Get("actor_id").(string)
	ws, _ := c.Get("workspace_id").(string)
	if actor == "" || actor != ws {
		return c.JSON(http.StatusForbidden, map[string]string{"error": "Only the budget's owner can add people"})
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" {
		return bad(c, "email is required")
	}
	var memberID string
	err := db.DB.Get(&memberID, `SELECT id FROM users WHERE LOWER(email) = $1`, email)
	if errors.Is(err, errNoRows) {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "No account with that email. Ask them to sign up first."})
	}
	if err != nil {
		return fail(c, err)
	}
	if memberID == actor {
		return bad(c, "That is your own account")
	}
	if _, err := db.DB.Exec(`INSERT INTO household_members (owner_id, member_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, actor, memberID); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "added"})
}

// RemoveHouseholdMemberHandler lets the owner remove someone, or a member leave a shared budget.
func RemoveHouseholdMemberHandler(c echo.Context) error {
	actor, _ := c.Get("actor_id").(string)
	ws, _ := c.Get("workspace_id").(string)
	member := c.Param("id")
	if actor == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	var res error
	switch {
	case actor == ws: // owner removing a member
		_, res = db.DB.Exec(`DELETE FROM household_members WHERE owner_id = $1 AND member_id = $2`, actor, member)
	case member == actor: // member leaving the budget they are viewing
		_, res = db.DB.Exec(`DELETE FROM household_members WHERE owner_id = $1 AND member_id = $2`, ws, actor)
	default:
		return c.JSON(http.StatusForbidden, map[string]string{"error": "You can only remove yourself"})
	}
	if res != nil {
		return fail(c, res)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "removed"})
}

type activityLine struct {
	Category string  `json:"category" db:"category"`
	Bucket   string  `json:"bucket" db:"bucket"`
	Amount   float64 `json:"amount" db:"amount"`
}

type activityPerson struct {
	UserID string         `json:"user_id"`
	Email  string         `json:"email"`
	Spent  float64        `json:"spent"`
	Saved  float64        `json:"saved"`
	Lines  []activityLine `json:"lines"`
}

// HouseholdActivityHandler answers who spent what in the budget being viewed, for the current month.
// Spent is Fundamentals + Fun; Saved is Future You and is never added into spending.
func HouseholdActivityHandler(c echo.Context) error {
	ws, _ := c.Get("workspace_id").(string)
	actor, _ := c.Get("actor_id").(string)
	if ws == "" || actor == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	if ws != actor {
		if ok, err := isHouseholdMember(ws, actor); err != nil {
			return fail(c, err)
		} else if !ok {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "no access"})
		}
	}
	cal, err := budgetCalendar(db.DB, ws)
	if err != nil {
		return fail(c, err)
	}
	var rows []struct {
		ActorID  string  `db:"actor_id"`
		Email    string  `db:"email"`
		Category string  `db:"category"`
		Bucket   string  `db:"bucket"`
		Amount   float64 `db:"amount"`
	}
	err = db.DB.Select(&rows, `
		SELECT l.actor_id, u.email, l.category, l.bucket, SUM(l.delta)::float8 AS amount
		FROM entry_log l
		JOIN budget_months m ON m.id = l.month_id
		JOIN users u ON u.id = l.actor_id
		WHERE l.owner_id = $1 AND m.start_date = $2
		GROUP BY l.actor_id, u.email, l.category, l.bucket
		HAVING ABS(SUM(l.delta)) >= 0.005
		ORDER BY u.email, amount DESC`, ws, monthStartFor(cal, time.Now()).Format(dateLayout))
	if err != nil {
		return fail(c, err)
	}
	byActor := map[string]*activityPerson{}
	order := []string{}
	for _, r := range rows {
		p, ok := byActor[r.ActorID]
		if !ok {
			p = &activityPerson{UserID: r.ActorID, Email: r.Email, Lines: []activityLine{}}
			byActor[r.ActorID] = p
			order = append(order, r.ActorID)
		}
		if r.Bucket == "Future You" {
			p.Saved += r.Amount
		} else {
			p.Spent += r.Amount
		}
		p.Lines = append(p.Lines, activityLine{Category: r.Category, Bucket: r.Bucket, Amount: r.Amount})
	}
	people := make([]activityPerson, 0, len(order))
	for _, id := range order {
		people = append(people, *byActor[id])
	}
	return c.JSON(http.StatusOK, map[string]any{"people": people})
}
