package cmd

import (
	"budget-predictor/db"
	"budget-predictor/nlp"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

type TransactionRequest struct {
	Description     string  `json:"description"`
	Amount          float64 `json:"amount"`
	TransactionDate string  `json:"date"` // format: YYYY-MM-DD
	UserID          string  `json:"user_id"`
}

func CreateTransactionHandler(c echo.Context) error {
	req := new(TransactionRequest)
	if err := c.Bind(req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	// Grab the secure User ID from the JWT token
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	req.Description = strings.TrimSpace(req.Description)
	if req.Description == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "description is required"})
	}
	if req.Amount <= 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "amount must be greater than zero"})
	}
	if _, err := time.Parse("2006-01-02", req.TransactionDate); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "date must be YYYY-MM-DD"})
	}

	// 1. Run the NLP Engine
	categoryID, score := nlp.FindBestCategory(req.Description, userID)

	var dbCatID *string
	if categoryID != "" {
		dbCatID = &categoryID
	}

	// 2. Insert into DB
	var id string
	query := `INSERT INTO transactions (user_id, category_id, amount, description, transaction_date) 
              VALUES ($1, $2, $3, $4, $5) RETURNING id`

	// Notice we pass dbCatID here instead of categoryID
	err := db.DB.QueryRow(query, userID, dbCatID, req.Amount, req.Description, req.TransactionDate).Scan(&id)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusCreated, map[string]interface{}{
		"id":          id,
		"category_id": categoryID,
		"nlp_score":   score,
		"status":      "categorized",
	})
}

// Response struct formatted perfectly for your Next.js frontend
type TransactionResponse struct {
	ID           string  `json:"id" db:"id"`
	Amount       float64 `json:"amount" db:"amount"`
	Description  string  `json:"description" db:"description"`
	Date         string  `json:"date" db:"transaction_date"`
	CategoryName string  `json:"category_name" db:"category_name"`
}

// TransactionSummary describes the whole filtered list, not just the page shown.
type TransactionSummary struct {
	TotalAmount float64  `json:"total_amount"`
	TopCategory string   `json:"top_category"`
	Categories  []string `json:"categories"` // every category that has transactions, for the filter menu
}

// GetTransactionsHandler lists transactions newest first, one page at a time.
// Query: page, limit (max 20), search (description or category), category (exact name).
func GetTransactionsHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	page, limit, offset := pageArgs(c, defaultPageSize)

	const base = `
		FROM transactions t
		LEFT JOIN categories c ON t.category_id = c.id
		WHERE t.user_id = $1 AND t.is_deleted = false
		  AND ($2 = '' OR t.description ILIKE $3 OR COALESCE(c.name, 'Uncategorized') ILIKE $3)
		  AND ($4 = '' OR COALESCE(c.name, 'Uncategorized') = $4)`
	term := searchTerm(c)
	category := strings.TrimSpace(c.QueryParam("category"))
	args := []interface{}{userID, term, likePattern(term), category}

	var total int
	var totalAmount float64
	if err := db.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(t.amount), 0) `+base, args...).Scan(&total, &totalAmount); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	items := []TransactionResponse{}
	if err := db.DB.Select(&items, `
		SELECT t.id, t.amount, t.description, TO_CHAR(t.transaction_date, 'YYYY-MM-DD') AS transaction_date,
		       COALESCE(c.name, 'Uncategorized') AS category_name `+base+`
		ORDER BY t.transaction_date DESC, t.created_at DESC, t.id
		LIMIT $5 OFFSET $6`, append(args, limit, offset)...); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	summary := TransactionSummary{TotalAmount: totalAmount, TopCategory: "None", Categories: []string{}}
	if err := db.DB.Select(&summary.Categories, `
		SELECT DISTINCT COALESCE(c.name, 'Uncategorized') AS name
		FROM transactions t LEFT JOIN categories c ON t.category_id = c.id
		WHERE t.user_id = $1 AND t.is_deleted = false ORDER BY name`, userID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	var top []string
	if err := db.DB.Select(&top, `
		SELECT COALESCE(c.name, 'Uncategorized') AS name `+base+`
		GROUP BY COALESCE(c.name, 'Uncategorized') ORDER BY SUM(t.amount) DESC, name LIMIT 1`, args...); err == nil && len(top) > 0 {
		summary.TopCategory = top[0]
	}
	return c.JSON(http.StatusOK, makePage(items, total, page, limit, summary))
}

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
		WHERE t.user_id = $1 AND t.is_deleted = false
		GROUP BY COALESCE(c.name, 'Uncategorized') ORDER BY total DESC LIMIT $2`, userID, maxPageSize); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, list)
}

// DeleteTransactionHandler softly deletes a transaction
func DeleteTransactionHandler(c echo.Context) error {
	// The transaction ID comes from the URL (e.g., /transactions/123)
	transactionID := c.Param("id")
	// The user ID comes securely from the JWT
	userID, _ := c.Get("user_id").(string)

	query := `UPDATE transactions SET is_deleted = true WHERE id = $1 AND user_id = $2`
	result, err := db.DB.Exec(query, transactionID, userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to delete transaction"})
	}

	// Check if the transaction actually existed
	rowsAffected, _ := result.RowsAffected()
	if rowsAffected == 0 {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "Transaction not found"})
	}

	return c.JSON(http.StatusOK, map[string]string{"message": "Transaction deleted successfully"})
}

type CategoryDTO struct {
	ID               string  `json:"id" db:"id"`
	Name             string  `json:"name" db:"name"`
	IsDefault        bool    `json:"is_default" db:"is_default"`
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
		SELECT c.id, c.name, COALESCE(c.is_default, false) AS is_default,
		       COUNT(t.id) AS transaction_count,
		       COALESCE(SUM(t.amount), 0) AS total_amount
		FROM categories c
		LEFT JOIN transactions t
		  ON t.category_id = c.id
		 AND t.user_id = $1
		 AND COALESCE(t.is_deleted, false) = false
		WHERE c.user_id = $1 AND ($2 = '' OR c.name ILIKE $3)
		GROUP BY c.id, c.name, c.is_default
		ORDER BY COALESCE(c.is_default, false) DESC, c.name ASC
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
		Name string `json:"name"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "category name is required"})
	}

	var exists bool
	if err := db.DB.Get(&exists, `SELECT EXISTS(SELECT 1 FROM categories WHERE user_id = $1 AND LOWER(name) = LOWER($2))`, userID, name); err == nil && exists {
		return c.JSON(http.StatusConflict, map[string]string{"error": "category already exists"})
	}

	var cat CategoryDTO
	err := db.DB.QueryRow(`
		INSERT INTO categories (name, user_id, is_default)
		VALUES ($1, $2, false)
		RETURNING id, name, is_default`, name, userID).Scan(&cat.ID, &cat.Name, &cat.IsDefault)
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
