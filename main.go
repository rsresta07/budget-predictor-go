package main

import (
	"budget-predictor/cmd"
	"budget-predictor/db"
	"budget-predictor/nlp"
	"net/http"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

func main() {
	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		connStr = "user=postgres password=password dbname=budget_db sslmode=disable"
	}
	db.InitDB(connStr)
	db.Seed()

	nlp.InitEngine()

	e := echo.New()

	e.Use(middleware.Logger())
	e.Use(middleware.Recover())
	e.Use(middleware.CORS())

	e.GET("/health", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "healthy"})
	})
	e.GET("/transactions", cmd.GetTransactionsHandler)

	e.POST("/transactions", cmd.CreateTransactionHandler)
	e.POST("/transactions/bulk", cmd.BulkUploadHandler)

	// Start Server (This must be the LAST line)
	e.Logger.Fatal(e.Start(":8080"))
}
