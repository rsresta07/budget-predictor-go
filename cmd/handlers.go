package cmd

import (
	"budget-predictor/db"
	"budget-predictor/nlp"
	"net/http"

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
		return err
	}

	// Grab the secure User ID from the JWT token
	userID := c.Get("user_id").(string)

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
	userID := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "user_id is required"})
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
	userID := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "user_id is required"})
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
	userID := c.Get("user_id").(string)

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
