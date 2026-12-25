package cmd

import (
	"budget-predictor/db"
	"net/http"
	"regexp"
	"strings"

	"github.com/labstack/echo/v4"
)

// Response struct formatted perfectly for your Next.js frontend
type TransactionResponse struct {
	ID           string  `json:"id" db:"id"`
	Kind         string  `json:"kind" db:"kind"`
	Amount       float64 `json:"amount" db:"amount"` // negative on an expense means money back
	Description  string  `json:"description" db:"description"`
	Date         string  `json:"date" db:"transaction_date"`
	CategoryName string  `json:"category_name" db:"category_name"`
	Bucket       string  `json:"bucket" db:"bucket"`
	Account      string  `json:"account" db:"account"`
	ToAccount    string  `json:"to_account" db:"to_account"`
	Note         string  `json:"note" db:"note"`
	Goal         string  `json:"goal" db:"goal"` // the goal that paid for it, or that an income went to
	Linked       bool    `json:"linked" db:"linked"`
	// DayTotal is income minus spending for the whole day, however the list is paged. Savings are neither.
	DayTotal float64 `json:"day_total" db:"day_total"`
}

const transactionColumns = `t.id, t.kind, t.amount, t.description, TO_CHAR(t.transaction_date, 'YYYY-MM-DD') AS transaction_date,
	COALESCE(c.name, '') AS category_name, t.bucket, t.account, t.to_account, t.note, t.goal, t.linked`

// TransactionSummary describes the whole filtered list, not just the page shown.
type TransactionSummary struct {
	Spent      float64  `json:"spent"`
	Saved      float64  `json:"saved"` // moved to savings and goals; never part of Spent
	Income     float64  `json:"income"`
	Categories []string `json:"categories"` // every category that has transactions, for the filter menu
}

// entryKind is the kind people see. A Future You entry is stored as an expense, but the money was moved to
// savings or a goal and not spent, so it is listed and summed as 'saving'. Lent and borrowed are 'loan'.
const entryKind = `(CASE WHEN t.kind = 'expense' AND t.bucket = '` + futureBucketName + `' THEN 'saving' WHEN t.kind IN ('lent', 'borrowed') THEN 'loan' ELSE t.kind END)`

type CategoryTotal struct {
	Category string  `json:"category" db:"category"`
	Total    float64 `json:"total" db:"total"`
}

// GetTransactionTotalsHandler returns spending per category (largest 20) for charts.
func GetTransactionTotalsHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	list := []CategoryTotal{}
	if err := db.DB.Select(&list, `
		SELECT COALESCE(c.name, 'Uncategorized') AS category, SUM(t.amount) AS total
		FROM transactions t LEFT JOIN categories c ON t.category_id = c.id
		WHERE t.user_id = $1 AND t.is_deleted = false AND `+entryKind+` = 'expense'
		GROUP BY COALESCE(c.name, 'Uncategorized') ORDER BY total DESC LIMIT $2`, userID, maxPageSize); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, list)
}

type CategoryDTO struct {
	ID               string  `json:"id" db:"id"`
	Name             string  `json:"name" db:"name"`
	IsDefault        bool    `json:"is_default" db:"is_default"`
	Icon             string  `json:"icon" db:"icon"`
	Color            string  `json:"color" db:"color"`
	Bucket           string  `json:"bucket" db:"bucket"`
	TransactionCount int     `json:"transaction_count" db:"transaction_count"`
	TotalAmount      float64 `json:"total_amount" db:"total_amount"`
}

// CategorySummary holds totals for the whole category list.
type CategorySummary struct {
	TotalTracked float64 `json:"total_tracked"`
	DefaultCount int     `json:"default_count"`
	CustomCount  int     `json:"custom_count"`
}

// GetCategoriesHandler lists the user's categories with usage totals, one page at a time.
// Query: page, limit (max 20), search (name).
func GetCategoriesHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	page, limit, offset := pageArgs(c, defaultPageSize)
	term := searchTerm(c)
	pattern := likePattern(term)

	// The summary describes every category; only the page and its total follow the search.
	var sum struct {
		Total   int     `db:"total"`
		Tracked float64 `db:"tracked"`
		Default int     `db:"defaults"`
	}
	if err := db.DB.Get(&sum, `
		SELECT COUNT(*) AS total,
		       COALESCE(SUM((SELECT COALESCE(SUM(t.amount), 0) FROM transactions t
		                     WHERE t.category_id = c.id AND t.user_id = $1 AND COALESCE(t.is_deleted, false) = false)), 0) AS tracked,
		       COUNT(*) FILTER (WHERE COALESCE(c.is_default, false)) AS defaults
		FROM categories c WHERE c.user_id = $1`, userID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	var matching int
	if err := db.DB.Get(&matching, `SELECT COUNT(*) FROM categories c WHERE c.user_id = $1 AND ($2 = '' OR c.name ILIKE $3)`, userID, term, pattern); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	items := []CategoryDTO{}
	if err := db.DB.Select(&items, `
		SELECT c.id, c.name, COALESCE(c.is_default, false) AS is_default, c.icon, c.color, c.bucket,
		       COUNT(t.id) AS transaction_count,
		       COALESCE(SUM(t.amount), 0) AS total_amount
		FROM categories c
		LEFT JOIN transactions t
		  ON t.category_id = c.id
		 AND t.user_id = $1
		 AND COALESCE(t.is_deleted, false) = false
		WHERE c.user_id = $1 AND ($2 = '' OR c.name ILIKE $3)
		GROUP BY c.id
		ORDER BY COUNT(t.id) DESC, c.name ASC
		LIMIT $4 OFFSET $5`, userID, term, pattern, limit, offset); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, makePage(items, matching, page, limit,
		CategorySummary{TotalTracked: sum.Tracked, DefaultCount: sum.Default, CustomCount: sum.Total - sum.Default}))
}

// CreateCategoryHandler adds a custom category for the authenticated user.
func CreateCategoryHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	var req struct {
		Name   string `json:"name"`
		Icon   string `json:"icon"`
		Color  string `json:"color"`
		Bucket string `json:"bucket"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "category name is required"})
	}

	icon, color, bucket, msg := readLook(req.Icon, req.Color, req.Bucket)
	if msg != "" {
		return bad(c, msg)
	}

	var exists bool
	if err := db.DB.Get(&exists, `SELECT EXISTS(SELECT 1 FROM categories WHERE user_id = $1 AND LOWER(name) = LOWER($2))`, userID, name); err == nil && exists {
		return c.JSON(http.StatusConflict, map[string]string{"error": "category already exists"})
	}

	var cat CategoryDTO
	err := db.DB.QueryRow(`
		INSERT INTO categories (name, user_id, is_default, icon, color, bucket)
		VALUES ($1, $2, false, $3, $4, $5)
		RETURNING id, name, is_default, icon, color, bucket`, name, userID, icon, color, bucket).Scan(&cat.ID, &cat.Name, &cat.IsDefault, &cat.Icon, &cat.Color, &cat.Bucket)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusCreated, cat)
}

// DeleteCategoryHandler removes a user-created category.
func DeleteCategoryHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	catID := c.Param("id")
	res, err := db.DB.Exec(`DELETE FROM categories WHERE id = $1 AND user_id = $2`, catID, userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "category not found"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}

// GetTransactionsHandler lists entries, newest first. Filters: search, category, account, kind (expense,
// saving, income, transfer or loan), goal (everything that went in or came out of it) and from/to dates (both included).
func GetTransactionsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	page, limit, offset := pageArgs(c, defaultPageSize)
	from, to := c.QueryParam("from"), c.QueryParam("to")
	if (from != "" && !validDate(from)) || (to != "" && !validDate(to)) {
		return bad(c, "from and to must be YYYY-MM-DD")
	}
	const base = `
		FROM transactions t
		LEFT JOIN categories c ON t.category_id = c.id
		WHERE t.user_id = $1 AND t.is_deleted = false
		  AND ($2 = '' OR t.description ILIKE $3 OR t.note ILIKE $3 OR COALESCE(c.name, '') ILIKE $3
		       OR t.account ILIKE $3 OR t.to_account ILIKE $3 OR t.goal ILIKE $3)
		  AND ($4 = '' OR COALESCE(c.name, '') = $4)
		  AND ($5 = '' OR t.account = $5 OR t.to_account = $5)
		  AND ($6 = '' OR ` + entryKind + ` = $6)
		  AND ($7 = '' OR t.transaction_date >= NULLIF($7, '')::date)
		  AND ($8 = '' OR t.transaction_date <= NULLIF($8, '')::date)
		  AND ($9 = '' OR LOWER(t.goal) = LOWER($9) OR (` + entryKind + ` = 'saving' AND LOWER(COALESCE(c.name, '')) = LOWER($9)))`
	term := searchTerm(c)
	args := []interface{}{userID, term, likePattern(term), strings.TrimSpace(c.QueryParam("category")),
		strings.TrimSpace(c.QueryParam("account")), strings.TrimSpace(c.QueryParam("kind")), from, to, strings.TrimSpace(c.QueryParam("goal"))}

	var total int
	summary := TransactionSummary{Categories: []string{}}
	if err := db.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(t.amount) FILTER (WHERE `+entryKind+` = 'expense'), 0),
		COALESCE(SUM(t.amount) FILTER (WHERE `+entryKind+` = 'saving'), 0),
		COALESCE(SUM(t.amount) FILTER (WHERE t.kind = 'income'), 0) `+base, args...).Scan(&total, &summary.Spent, &summary.Saved, &summary.Income); err != nil {
		return fail(c, err)
	}
	items := []TransactionResponse{}
	if err := db.DB.Select(&items, `SELECT `+transactionColumns+`,
		SUM(CASE `+entryKind+` WHEN 'income' THEN t.amount WHEN 'expense' THEN -t.amount ELSE 0 END) OVER (PARTITION BY t.transaction_date) AS day_total `+base+`
		ORDER BY t.transaction_date DESC, t.created_at DESC, t.id
		LIMIT $10 OFFSET $11`, append(args, limit, offset)...); err != nil {
		return fail(c, err)
	}
	if err := db.DB.Select(&summary.Categories, `SELECT DISTINCT c.name FROM transactions t JOIN categories c ON t.category_id = c.id
		WHERE t.user_id = $1 AND t.is_deleted = false ORDER BY c.name`, userID); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, makePage(items, total, page, limit, summary))
}

var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// readLook validates the optional icon, color and bucket of a category.
func readLook(icon, color, bucket string) (string, string, string, string) {
	icon, color = strings.TrimSpace(icon), strings.TrimSpace(color)
	if len([]rune(icon)) > 8 {
		return "", "", "", "The icon must be one emoji."
	}
	if color != "" && !colorPattern.MatchString(color) {
		return "", "", "", "The color must look like #1a2b3c."
	}
	if bucket != "" && !validBucket(bucket) {
		return "", "", "", "Choose needs, wants or savings."
	}
	return icon, strings.ToLower(color), bucket, ""
}

// UpdateCategoryHandler changes how a category looks and where its entries normally go. Past entries
// keep the bucket they were saved with.
func UpdateCategoryHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req struct {
		Icon   string `json:"icon"`
		Color  string `json:"color"`
		Bucket string `json:"bucket"`
	}
	if err := c.Bind(&req); err != nil {
		return bad(c, "invalid request")
	}
	icon, color, bucket, msg := readLook(req.Icon, req.Color, req.Bucket)
	if msg != "" {
		return bad(c, msg)
	}
	res, err := db.DB.Exec(`UPDATE categories SET icon = $3, color = $4, bucket = $5 WHERE id::text = $1 AND user_id = $2`, c.Param("id"), userID, icon, color, bucket)
	if err != nil {
		return fail(c, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "category not found"})
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "updated"})
}
