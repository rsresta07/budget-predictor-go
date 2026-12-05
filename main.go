package main

import (
	"budget-predictor/cmd"
	"budget-predictor/db"
	"budget-predictor/nlp"
	"log"
	"net/http"
	"os"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

func main() {
	loadEnvFile(".env")

	connStr := os.Getenv("DATABASE_URL")
	if connStr == "" {
		log.Fatal("DATABASE_URL is required (set it in .env or environment)")
	}
	if os.Getenv("JWT_SECRET") == "" {
		log.Fatal("JWT_SECRET is required (set it in .env or environment)")
	}
	db.InitDB(connStr)
	db.Seed()

	nlp.InitEngine()

	e := echo.New()

	e.Use(middleware.Logger())
	e.Use(middleware.Recover())
	e.Pre(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOrigins: []string{"http://localhost:3000", "http://127.0.0.1:3000"},
		AllowMethods: []string{
			http.MethodGet,
			http.MethodHead,
			http.MethodPut,
			http.MethodPatch,
			http.MethodPost,
			http.MethodDelete,
			http.MethodOptions,
		},
		AllowHeaders: []string{
			echo.HeaderOrigin,
			echo.HeaderContentType,
			echo.HeaderAccept,
			echo.HeaderAuthorization,
		},
		AllowCredentials: true,
	}))

	e.GET("/health", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "healthy"})
	})

	e.POST("/login", cmd.LoginHandler)
	e.POST("/register", cmd.RegisterHandler)
	e.POST("/logout", cmd.LogoutHandler)

	meGroup := e.Group("/me")
	meGroup.Use(cmd.JWTMiddleware)
	meGroup.GET("", cmd.MeHandler)

	// Protected Routes Group
	api := e.Group("/transactions")
	api.Use(cmd.JWTMiddleware)

	api.GET("", cmd.GetTransactionsHandler)
	api.POST("", cmd.CreateTransactionHandler)
	api.POST("/bulk", cmd.BulkUploadHandler)
	api.POST("/preview", cmd.PreviewImportHandler)
	api.GET("/totals", cmd.GetTransactionTotalsHandler)
	api.DELETE("/:id", cmd.DeleteTransactionHandler)

	catGroup := e.Group("/categories")
	catGroup.Use(cmd.JWTMiddleware)
	catGroup.GET("", cmd.GetCategoriesHandler)
	catGroup.POST("", cmd.CreateCategoryHandler)
	catGroup.DELETE("/:id", cmd.DeleteCategoryHandler)

	xlsxGroup := e.Group("/xlsx")
	xlsxGroup.Use(cmd.JWTMiddleware)
	xlsxGroup.GET("/predict", cmd.GetXlsxPredictionHandler)
	xlsxGroup.POST("/import", cmd.ImportXlsxHandler)

	exportGroup := e.Group("/export")
	exportGroup.Use(cmd.JWTMiddleware)
	exportGroup.GET("", cmd.ExportHandler)

	importGroup := e.Group("/import")
	importGroup.Use(cmd.JWTMiddleware)
	importGroup.POST("/backup", cmd.RestoreBackupHandler)

	budgetGroup := e.Group("/budget")
	budgetGroup.Use(cmd.JWTMiddleware)
	budgetGroup.GET("/months", cmd.GetBudgetWorkspaceHandler)
	budgetGroup.GET("/history", cmd.GetBudgetHistoryHandler)
	budgetGroup.GET("/bucket-categories", cmd.GetWorkbookBucketCategoriesHandler)
	budgetGroup.GET("/months/:id/expenses", cmd.GetMonthExpensesHandler)
	budgetGroup.POST("/months", cmd.CreateBudgetMonthHandler)
	budgetGroup.PUT("/months/:id", cmd.UpdateBudgetMonthHandler)
	budgetGroup.POST("/months/:id/carry-over", cmd.SyncCarryOverHandler)
	budgetGroup.GET("/calendar", cmd.GetBudgetCalendarHandler)
	budgetGroup.GET("/recurring", cmd.GetRecurringHandler)
	budgetGroup.POST("/recurring", cmd.CreateRecurringHandler)
	budgetGroup.DELETE("/recurring/:id", cmd.DeleteRecurringHandler)
	budgetGroup.GET("/allowances", cmd.GetAllowancesHandler)
	budgetGroup.PUT("/allowances", cmd.SetAllowanceHandler)
	budgetGroup.DELETE("/allowances", cmd.DeleteAllowanceHandler)
	budgetGroup.GET("/insights", cmd.GetInsightsHandler)
	budgetGroup.GET("/rates", cmd.GetRatesHandler)
	budgetGroup.GET("/debts", cmd.GetDebtsHandler)
	budgetGroup.POST("/debts", cmd.SaveDebtHandler)
	budgetGroup.DELETE("/debts/:id", cmd.DeleteDebtHandler)
	budgetGroup.GET("/networth", cmd.GetNetWorthHandler)
	budgetGroup.GET("/cashflow", cmd.GetCashFlowHandler)
	budgetGroup.POST("/tags", cmd.AddTagEntryHandler)
	budgetGroup.GET("/tags", cmd.GetTagsHandler)
	budgetGroup.GET("/tags/:tag", cmd.GetTagEntriesHandler)
	budgetGroup.DELETE("/tags/entries/:id", cmd.DeleteTagEntryHandler)
	budgetGroup.POST("/import-xlsx", cmd.ImportWorkbookToDBHandler)
	budgetGroup.GET("/savings", cmd.GetSavingsPlansHandler)
	budgetGroup.POST("/savings", cmd.UpsertSavingsPlanHandler)
	budgetGroup.DELETE("/savings", cmd.DeleteSavingsPlanHandler)

	// Start Server (This must be the LAST line)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	e.Logger.Fatal(e.Start(":" + port))
}
