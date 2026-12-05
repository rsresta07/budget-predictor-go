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

// BulkUploadHandler accepts a CSV file, processes it concurrently, and saves to DB
func BulkUploadHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	// Read the file
	file, err := c.FormFile("file")
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "File upload failed"})
	}

	src, err := file.Open()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Could not open file"})
	}
	defer src.Close()

	// 1. Run the NLP Engine
	results := nlp.ProcessCSV(src, userID)

	// 2. Start a Database Transaction for Bulk Insert
	tx, err := db.DB.Beginx()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to start DB transaction"})
	}

	// Using CURRENT_DATE since our simple CSV didn't have a date column yet
	query := `INSERT INTO transactions (user_id, category_id, amount, description, transaction_date) 
              VALUES ($1, $2, $3, $4, CURRENT_DATE)`

	for _, res := range results {
		// Only save if we successfully matched a category (you can change this to allow nulls later if you want an "Uncategorized" bucket)
		var catID *string
		if res.CategoryID != "" {
			catID = &res.CategoryID
		}

		_, err := tx.Exec(query, userID, catID, res.Amount, res.Description)
		if err != nil {
			tx.Rollback() // If one fails, undo them all!
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Database insert failed: " + err.Error()})
		}
	}

	// Commit the transaction to save everything permanently
	err = tx.Commit()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to commit data"})
	}

	return c.JSON(http.StatusCreated, map[string]interface{}{
		"message":         "Successfully saved to database",
		"processed_count": len(results),
		"results":         results,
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

// GetTransactionsHandler fetches all transactions for a user
func GetTransactionsHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	var transactions []TransactionResponse

	query := `
		SELECT 
			t.id, 
			t.amount, 
			t.description, 
			TO_CHAR(t.transaction_date, 'YYYY-MM-DD') as transaction_date, 
			COALESCE(c.name, 'Uncategorized') as category_name
		FROM transactions t
		LEFT JOIN categories c ON t.category_id = c.id
		WHERE t.user_id = $1 AND t.is_deleted = false
		ORDER BY t.transaction_date DESC
	`

	// db.DB.Select automatically loops through the rows and populates your slice!
	err := db.DB.Select(&transactions, query, userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	// Return an empty array instead of null if there are no transactions
	if transactions == nil {
		transactions = []TransactionResponse{}
	}

	return c.JSON(http.StatusOK, transactions)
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

// GetCategoriesHandler lists all categories for the authenticated user with usage totals.
func GetCategoriesHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	var categories []CategoryDTO
	err := db.DB.Select(&categories, `
		SELECT c.id, c.name, COALESCE(c.is_default, false) AS is_default,
		       COUNT(t.id) AS transaction_count,
		       COALESCE(SUM(t.amount), 0) AS total_amount
		FROM categories c
		LEFT JOIN transactions t
		  ON t.category_id = c.id
		 AND t.user_id = $1
		 AND COALESCE(t.is_deleted, false) = false
		WHERE c.user_id = $1
		GROUP BY c.id, c.name, c.is_default
		ORDER BY c.is_default DESC, c.name ASC`, userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
	if categories == nil {
		categories = []CategoryDTO{}
	}
	return c.JSON(http.StatusOK, categories)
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
