package cmd

import (
	"budget-predictor/db"
	"budget-predictor/xlsx"
	"net/http"
	"os"

	"github.com/labstack/echo/v4"
)

// GetXlsxPredictionHandler reads the local Budget Tracking.xlsx (or path from env) and returns parsed months, plan, and next-month prediction.
func GetXlsxPredictionHandler(c echo.Context) error {
	xlsxPath := os.Getenv("BUDGET_XLSX_PATH")
	if xlsxPath == "" {
		xlsxPath = "../Budget Tracking.xlsx"
	}

	f, err := os.Open(xlsxPath)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "Budget Tracking.xlsx not found: " + err.Error()})
	}
	defer f.Close()

	wb, err := xlsx.ParseReader(f)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to parse xlsx: " + err.Error()})
	}

	prediction := xlsx.PredictNextMonth(wb)
	return c.JSON(http.StatusOK, map[string]interface{}{
		"workbook":   wb,
		"prediction": prediction,
	})
}

// ImportXlsxHandler accepts an uploaded .xlsx file, parses all monthly sheets & savings plan,
// imports category expenses into the transactions table, and returns the parsed workbook + prediction.
func ImportXlsxHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	file, err := c.FormFile("file")
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "file upload required"})
	}

	src, err := file.Open()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "could not open file"})
	}
	defer src.Close()

	wb, err := xlsx.ParseReader(src)
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid xlsx file: " + err.Error()})
	}

	importedCount := 0
	if db.DB != nil {
		tx, err := db.DB.Beginx()
		if err == nil {
			for _, m := range wb.Months {
				for _, exp := range m.Expenses {
					if exp.Amount <= 0 {
						continue
					}
					// Ensure category exists for user
					var catID string
					err := tx.QueryRow(`SELECT id FROM categories WHERE LOWER(name) = LOWER($1) AND (user_id = $2 OR is_default = true) LIMIT 1`, exp.Category, userID).Scan(&catID)
					if err != nil {
						_ = tx.QueryRow(`INSERT INTO categories (name, user_id, is_default) VALUES ($1, $2, false) RETURNING id`, exp.Category, userID).Scan(&catID)
					}
					var catPtr *string
					if catID != "" {
						catPtr = &catID
					}
					desc := exp.Category + " (" + m.Month + " - " + exp.Bucket + ")"
					res, err := tx.Exec(`INSERT INTO transactions (user_id, category_id, amount, description, transaction_date)
						SELECT $1::uuid, $2::uuid, $3::numeric, $4::text, CURRENT_DATE
						WHERE NOT EXISTS (SELECT 1 FROM transactions WHERE user_id = $1::uuid AND description = $4::text AND amount = $3::numeric AND is_deleted = false)`,
						userID, catPtr, exp.Amount, desc)
					if err == nil {
						if n, _ := res.RowsAffected(); n > 0 {
							importedCount++
						}
					}
				}
			}
			_ = tx.Commit()
		}
	}

	prediction := xlsx.PredictNextMonth(wb)
	return c.JSON(http.StatusOK, map[string]interface{}{
		"imported_count": importedCount,
		"workbook":       wb,
		"prediction":     prediction,
	})
}
