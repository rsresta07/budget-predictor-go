package main

import (
	"budget-predictor/cmd"
	"budget-predictor/db"
	"budget-predictor/nlp"
	"context"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // small servers often have no time zone files

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"
)

func main() {
	loadEnvFile(".env")
	// Nepali months turn over at midnight in Nepal, wherever the server runs (most hosts use UTC).
	tz := os.Getenv("TZ")
	if tz == "" {
		tz = "Asia/Kathmandu"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		log.Fatalf("TZ %q is not a time zone: %v", tz, err)
	}
	time.Local = loc

	connStr, err := databaseURL()
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv("JWT_SECRET") == "" {
		log.Fatal("JWT_SECRET is required (set it in .env or environment)")
	}
	db.InitDB(connStr)

	nlp.InitEngine()

	e := echo.New()

	e.Use(middleware.Logger())
	e.Use(middleware.Recover())
	e.Pre(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOrigins: allowedOrigins(),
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
			"X-Workspace",
		},
		AllowCredentials: true,
	}))

	if perSecond := rateLimit(); perSecond > 0 {
		// One page asks for several things at once, so short bursts are allowed.
		store := middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
			Rate: rate.Limit(perSecond), Burst: perSecond * 6, ExpiresIn: 3 * time.Minute,
		})
		e.Use(middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
			Store: store,
			DenyHandler: func(c echo.Context, _ string, _ error) error {
				return c.JSON(http.StatusTooManyRequests, map[string]string{"error": "Too many requests. Wait a moment and try again."})
			},
		}))
	}

	e.GET("/health", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "healthy"})
	})

	e.GET("/auth/config", cmd.AuthConfigHandler)
	e.POST("/auth/google", cmd.GoogleLoginHandler)
	e.POST("/logout", cmd.LogoutHandler)

	meGroup := e.Group("/me")
	meGroup.Use(cmd.JWTMiddleware)
	meGroup.GET("", cmd.MeHandler)

	// Protected Routes Group
	api := e.Group("/transactions")
	api.Use(cmd.JWTMiddleware)

	api.GET("", cmd.GetTransactionsHandler)
	api.POST("/bulk", cmd.BulkUploadHandler)
	api.POST("/preview", cmd.PreviewImportHandler)
	api.GET("/totals", cmd.GetTransactionTotalsHandler)
	api.DELETE("/:id", cmd.DeleteTransactionHandler)

	entries := e.Group("/entries")
	entries.Use(cmd.JWTMiddleware)
	entries.POST("", cmd.CreateEntriesHandler)
	entries.PUT("/:id", cmd.UpdateEntryHandler)

	loans := e.Group("/loans")
	loans.Use(cmd.JWTMiddleware)
	loans.GET("", cmd.GetLoansHandler)

	catGroup := e.Group("/categories")
	catGroup.Use(cmd.JWTMiddleware)
	catGroup.GET("", cmd.GetCategoriesHandler)
	catGroup.POST("", cmd.CreateCategoryHandler)
	catGroup.PUT("/:id", cmd.UpdateCategoryHandler)
	catGroup.DELETE("/:id", cmd.DeleteCategoryHandler)

	settingsGroup := e.Group("/settings")
	settingsGroup.Use(cmd.JWTMiddleware)
	settingsGroup.GET("/backup", cmd.GetBackupSettingsHandler)
	settingsGroup.PUT("/backup", cmd.SetBackupSettingsHandler)
	settingsGroup.POST("/backup/run", cmd.RunBackupNowHandler)
	settingsGroup.GET("/backup/files/:name", cmd.DownloadBackupHandler)

	cmd.RegisterNotifications(e.Group("/notifications", cmd.JWTMiddleware))

	householdGroup := e.Group("/household")
	householdGroup.Use(cmd.JWTMiddleware)
	householdGroup.GET("", cmd.GetHouseholdHandler)
	householdGroup.POST("/members", cmd.AddHouseholdMemberHandler)
	householdGroup.DELETE("/members/:id", cmd.RemoveHouseholdMemberHandler)
	householdGroup.GET("/activity", cmd.HouseholdActivityHandler)

	exportGroup := e.Group("/export")
	exportGroup.Use(cmd.JWTMiddleware)
	exportGroup.GET("", cmd.ExportHandler)

	importGroup := e.Group("/import")
	importGroup.Use(cmd.JWTMiddleware)
	importGroup.POST("/backup", cmd.RestoreBackupHandler)
	importGroup.POST("/cashew/preview", cmd.PreviewCashewHandler)
	importGroup.POST("/cashew", cmd.ImportCashewHandler)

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
	budgetGroup.POST("/planned", cmd.CreatePlannedHandler)
	budgetGroup.DELETE("/planned/:id", cmd.DeletePlannedHandler)
	budgetGroup.POST("/planned/:id/paid", cmd.PayPlannedHandler)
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
	budgetGroup.PUT("/accounts/savings", cmd.SetAccountSavingsHandler)
	budgetGroup.POST("/savings/move", cmd.MoveGoalMoneyHandler)

	// Start Server (This must be the LAST line)
	cmd.StartBackupScheduler()
	cmd.StartNotifications(context.Background())

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	e.Logger.Fatal(e.Start(":" + port))
}

// rateLimit is RATE_LIMIT_PER_REQUEST, the requests per second one visitor may make; 0 means no limit.
func rateLimit() int {
	raw := os.Getenv("RATE_LIMIT_PER_REQUEST")
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		log.Fatalf("RATE_LIMIT_PER_REQUEST must be a whole number, got %q", raw)
	}
	return n
}

// allowedOrigins is only needed when the browser calls the API directly. The web app normally goes
// through its own /api proxy, which is same-origin.
func allowedOrigins() []string {
	out := []string{}
	for _, o := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			out = append(out, o)
		}
	}
	if len(out) == 0 {
		return []string{"http://localhost:3000", "http://127.0.0.1:3000"}
	}
	return out
}
