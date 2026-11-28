package cmd

import (
	"budget-predictor/db"
	"budget-predictor/xlsx"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

type IncomeItem struct {
	Source string  `json:"source" db:"source"`
	Amount float64 `json:"amount" db:"amount"`
}

type BudgetMonthDTO struct {
	ID                  string                 `json:"id" db:"id"`
	Name                string                 `json:"name" db:"name"`
	StartDate           string                 `json:"start_date" db:"start_date"`
	EndDate             string                 `json:"end_date" db:"end_date"`
	StartingBalance     float64                `json:"starting_balance" db:"starting_balance"`
	TotalNetIncome      float64                `json:"total_net_income" db:"total_net_income"`
	Budget              float64                `json:"budget" db:"budget"`
	GoalFundamentalsPct float64                `json:"goal_fundamentals_pct" db:"goal_fundamentals_pct"`
	GoalFunPct          float64                `json:"goal_fun_pct" db:"goal_fun_pct"`
	GoalFuturePct       float64                `json:"goal_future_pct" db:"goal_future_pct"`
	Incomes             []IncomeItem           `json:"incomes"`
	Expenses            []xlsx.CategoryExpense `json:"expenses"`
	Accounts            []xlsx.AccountBalance  `json:"accounts"`
}

type CreateMonthRequest struct {
	Name                string  `json:"name"`
	StartYear           int     `json:"start_year"`
	StartMonth          int     `json:"start_month"` // 1-12; start_date becomes 15th, end_date becomes 14th of next month
	StartingBalance     float64 `json:"starting_balance"`
	TotalNetIncome      float64 `json:"total_net_income"`
	Budget              float64 `json:"budget"`
	GoalFundamentalsPct float64 `json:"goal_fundamentals_pct"`
	GoalFunPct          float64 `json:"goal_fun_pct"`
	GoalFuturePct       float64 `json:"goal_future_pct"`
}

type UpdateMonthRequest struct {
	StartingBalance     float64                `json:"starting_balance"`
	TotalNetIncome      float64                `json:"total_net_income"`
	Budget              float64                `json:"budget"`
	GoalFundamentalsPct float64                `json:"goal_fundamentals_pct"`
	GoalFunPct          float64                `json:"goal_fun_pct"`
	GoalFuturePct       float64                `json:"goal_future_pct"`
	Incomes             []IncomeItem           `json:"incomes"`
	Expenses            []xlsx.CategoryExpense `json:"expenses"`
	Accounts            []xlsx.AccountBalance  `json:"accounts"`
}

var nepaliMonthNames = [12]string{
	"Magh", "Falgun", "Chaitra",
	"Baisakh", "Jestha", "Ashadh",
	"Shrawan", "Bhadra", "Ashwin",
	"Kartik", "Mangsir", "Poush",
}

func currentNepaliPeriod(now time.Time) (string, time.Time, time.Time) {
	y, m, d := now.Date()
	if d < 15 {
		prev := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
		y, m = prev.Year(), prev.Month()
	}
	startDate := time.Date(y, m, 15, 0, 0, 0, 0, time.UTC)
	endDate := startDate.AddDate(0, 1, -1)

	bsYear := y + 57
	if m <= time.March {
		bsYear = y + 56
	}
	name := nepaliMonthNames[int(m)-1] + " " + strconv.Itoa(bsYear)
	return name, startDate, endDate
}

// GetBudgetWorkspaceHandler returns all Nepali budget months, expenses, accounts, savings plans, and next-month prediction.
func GetBudgetWorkspaceHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	curName, curStart, curEnd := currentNepaliPeriod(time.Now())
	_, _ = db.DB.Exec(`
		INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct)
		VALUES ($1, $2, $3, $4, 0, 0, 0, 40, 40, 20)
		ON CONFLICT (user_id, name) DO NOTHING`,
		userID, curName, curStart.Format("2006-01-02"), curEnd.Format("2006-01-02"),
	)

	var months []BudgetMonthDTO
	err := db.DB.Select(&months, `
		SELECT id, name, to_char(start_date, 'YYYY-MM-DD') as start_date, to_char(end_date, 'YYYY-MM-DD') as end_date,
		       starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct
		FROM budget_months
		WHERE user_id = $1
		ORDER BY start_date DESC, created_at DESC`, userID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	var wbMonths []xlsx.MonthlySheet
	for i := range months {
		var incs []IncomeItem
		_ = db.DB.Select(&incs, `SELECT source, amount FROM month_incomes WHERE month_id = $1 ORDER BY source`, months[i].ID)
		if incs == nil {
			incs = []IncomeItem{}
		}
		months[i].Incomes = incs

		var exps []xlsx.CategoryExpense
		_ = db.DB.Select(&exps, `SELECT category, bucket, amount FROM month_expenses WHERE month_id = $1 ORDER BY bucket, category`, months[i].ID)
		months[i].Expenses = exps

		var accs []xlsx.AccountBalance
		_ = db.DB.Select(&accs, `SELECT account, amount FROM month_accounts WHERE month_id = $1 ORDER BY account`, months[i].ID)
		months[i].Accounts = accs

		var totalExp float64
		for _, e := range exps {
			totalExp += e.Amount
		}
		wbMonths = append(wbMonths, xlsx.MonthlySheet{
			Month:           months[i].Name,
			StartingBalance: months[i].StartingBalance,
			TotalNetIncome:  months[i].TotalNetIncome,
			Budget:          months[i].Budget,
			TotalExpense:    totalExp,
			Remaining:       months[i].TotalNetIncome - totalExp,
			Expenses:        exps,
			Accounts:        accs,
		})
	}

	var plans []xlsx.SavingsPlanItem
	_ = db.DB.Select(&plans, `SELECT name, target_amount, collected_total, type, remarks FROM savings_plans WHERE user_id = $1 ORDER BY name`, userID)

	fundPct, funPct, futurePct := 40.0, 40.0, 20.0
	if len(months) > 0 {
		fundPct = months[0].GoalFundamentalsPct
		funPct = months[0].GoalFunPct
		futurePct = months[0].GoalFuturePct
	}

	prediction := xlsx.PredictNextMonthWithGoals(&xlsx.WorkbookData{
		Months: wbMonths,
		Plan:   plans,
	}, fundPct, funPct, futurePct)

	return c.JSON(http.StatusOK, map[string]interface{}{
		"months":     months,
		"plan":       plans,
		"prediction": prediction,
	})
}

// CreateBudgetMonthHandler creates a new Nepali month (15th of start_month to 14th of next month).
func CreateBudgetMonthHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	var req CreateMonthRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}
	if req.Name == "" || req.StartYear == 0 || req.StartMonth < 1 || req.StartMonth > 12 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name, start_year, and start_month (1-12) are required"})
	}
	if req.GoalFundamentalsPct == 0 && req.GoalFunPct == 0 && req.GoalFuturePct == 0 {
		req.GoalFundamentalsPct, req.GoalFunPct, req.GoalFuturePct = 40, 40, 20
	}

	startDate := time.Date(req.StartYear, time.Month(req.StartMonth), 15, 0, 0, 0, 0, time.UTC)
	endDate := startDate.AddDate(0, 1, -1) // 14th of next month

	var id string
	err := db.DB.QueryRow(`
		INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget, goal_fundamentals_pct, goal_fun_pct, goal_future_pct)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id`,
		userID, req.Name, startDate.Format("2006-01-02"), endDate.Format("2006-01-02"),
		req.StartingBalance, req.TotalNetIncome, req.Budget,
		req.GoalFundamentalsPct, req.GoalFunPct, req.GoalFuturePct,
	).Scan(&id)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	// Seed default accounts
	for _, acc := range []string{"Cash", "eSewa", "LSL", "PCBL", "Khalti", "GFIL"} {
		_, _ = db.DB.Exec(`INSERT INTO month_accounts (month_id, account, amount) VALUES ($1, $2, 0) ON CONFLICT DO NOTHING`, id, acc)
	}

	return c.JSON(http.StatusCreated, map[string]interface{}{
		"id":         id,
		"name":       req.Name,
		"start_date": startDate.Format("2006-01-02"),
		"end_date":   endDate.Format("2006-01-02"),
	})
}

// UpdateBudgetMonthHandler updates income, budget, target %, expenses, and bank balances for a month.
func UpdateBudgetMonthHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	monthID := c.Param("id")
	if userID == "" || monthID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	var req UpdateMonthRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid body"})
	}

	tx, err := db.DB.Beginx()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	totalIncome := req.TotalNetIncome
	if len(req.Incomes) > 0 {
		totalIncome = 0
		for _, inc := range req.Incomes {
			totalIncome += inc.Amount
		}
	}

	_, err = tx.Exec(`
		UPDATE budget_months
		SET starting_balance = $1, total_net_income = $2, budget = $3,
		    goal_fundamentals_pct = $4, goal_fun_pct = $5, goal_future_pct = $6
		WHERE id = $7 AND user_id = $8`,
		req.StartingBalance, totalIncome, req.Budget,
		req.GoalFundamentalsPct, req.GoalFunPct, req.GoalFuturePct,
		monthID, userID,
	)
	if err != nil {
		_ = tx.Rollback()
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	_, _ = tx.Exec(`DELETE FROM month_incomes WHERE month_id = $1`, monthID)
	for _, inc := range req.Incomes {
		_, _ = tx.Exec(`
			INSERT INTO month_incomes (month_id, source, amount)
			VALUES ($1, $2, $3)
			ON CONFLICT (month_id, source) DO UPDATE SET amount = EXCLUDED.amount`,
			monthID, inc.Source, inc.Amount,
		)
	}

	_, _ = tx.Exec(`DELETE FROM month_expenses WHERE month_id = $1`, monthID)
	for _, exp := range req.Expenses {
		_, _ = tx.Exec(`
			INSERT INTO month_expenses (month_id, category, bucket, amount)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (month_id, category, bucket) DO UPDATE SET amount = EXCLUDED.amount`,
			monthID, exp.Category, exp.Bucket, exp.Amount,
		)
	}

	_, _ = tx.Exec(`DELETE FROM month_accounts WHERE month_id = $1`, monthID)
	for _, acc := range req.Accounts {
		_, _ = tx.Exec(`
			INSERT INTO month_accounts (month_id, account, amount)
			VALUES ($1, $2, $3)
			ON CONFLICT (month_id, account) DO UPDATE SET amount = EXCLUDED.amount`,
			monthID, acc.Account, acc.Amount,
		)
	}

	if err := tx.Commit(); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]string{"status": "updated"})
}

var nepaliMonthAliasToADMonth = map[string]time.Month{
	"magh":        time.January,
	"falgun":      time.February,
	"phalgun":     time.February,
	"chaitra":     time.March,
	"chait":       time.March,
	"baisakh":     time.April,
	"baishakh":    time.April,
	"vaisakh":     time.April,
	"jestha":      time.May,
	"jetha":       time.May,
	"ashadh":      time.June,
	"assar":       time.June,
	"asar":        time.June,
	"ashad":       time.June,
	"shrawan":     time.July,
	"shawan":      time.July,
	"sawan":       time.July,
	"shravan":     time.July,
	"bhadra":      time.August,
	"bhadau":      time.August,
	"ashwin":      time.September,
	"asoj":        time.September,
	"ashoj":       time.September,
	"kartik":      time.October,
	"mangsir":     time.November,
	"marga":       time.November,
	"margasirsha": time.November,
	"poush":       time.December,
	"pus":         time.December,
	"paush":       time.December,
}

func nepaliMonthToDates(name string, fallbackStart time.Time) (time.Time, time.Time) {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(name)))
	var adMonth time.Month
	var bsYear int

	for _, f := range fields {
		if m, ok := nepaliMonthAliasToADMonth[f]; ok && adMonth == 0 {
			adMonth = m
			continue
		}
		if y, err := strconv.Atoi(f); err == nil && y >= 2000 && y <= 2200 {
			bsYear = y
		}
	}

	if adMonth == 0 {
		return fallbackStart, fallbackStart.AddDate(0, 1, -1)
	}
	if bsYear == 0 {
		bsYear = fallbackStart.Year() + 57
		if adMonth <= time.March {
			bsYear = fallbackStart.Year() + 56
		}
	}

	adYear := bsYear - 57
	if adMonth <= time.March {
		adYear = bsYear - 56
	}

	startDate := time.Date(adYear, adMonth, 15, 0, 0, 0, 0, time.UTC)
	endDate := startDate.AddDate(0, 1, -1)
	return startDate, endDate
}

// ImportWorkbookToDBHandler imports an uploaded .xlsx workbook into budget_months, month_expenses, month_accounts, and savings_plans.
func ImportWorkbookToDBHandler(c echo.Context) error {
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
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid xlsx: " + err.Error()})
	}

	tx, err := db.DB.Beginx()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	now := time.Now().UTC()
	for idx, m := range wb.Months {
		fallbackStart := time.Date(now.Year(), now.Month(), 15, 0, 0, 0, 0, time.UTC).AddDate(0, -idx, 0)
		startDate, endDate := nepaliMonthToDates(m.Month, fallbackStart)

		var monthID string
		err := tx.QueryRow(`
			INSERT INTO budget_months (user_id, name, start_date, end_date, starting_balance, total_net_income, budget)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (user_id, name) DO UPDATE
			SET start_date = EXCLUDED.start_date,
			    end_date = EXCLUDED.end_date,
			    starting_balance = EXCLUDED.starting_balance,
			    total_net_income = EXCLUDED.total_net_income,
			    budget = EXCLUDED.budget
			RETURNING id`,
			userID, m.Month, startDate.Format("2006-01-02"), endDate.Format("2006-01-02"),
			m.StartingBalance, m.TotalNetIncome, m.Budget,
		).Scan(&monthID)
		if err != nil {
			continue
		}

		for _, exp := range m.Expenses {
			_, _ = tx.Exec(`
				INSERT INTO month_expenses (month_id, category, bucket, amount)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (month_id, category, bucket) DO UPDATE SET amount = EXCLUDED.amount`,
				monthID, exp.Category, exp.Bucket, exp.Amount,
			)
		}
		for _, acc := range m.Accounts {
			_, _ = tx.Exec(`
				INSERT INTO month_accounts (month_id, account, amount)
				VALUES ($1, $2, $3)
				ON CONFLICT (month_id, account) DO UPDATE SET amount = EXCLUDED.amount`,
				monthID, acc.Account, acc.Amount,
			)
		}
	}

	for _, p := range wb.Plan {
		_, _ = tx.Exec(`
			INSERT INTO savings_plans (user_id, name, target_amount, collected_total, type, remarks)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (user_id, name) DO UPDATE
			SET target_amount = EXCLUDED.target_amount,
			    collected_total = EXCLUDED.collected_total,
			    type = EXCLUDED.type,
			    remarks = EXCLUDED.remarks`,
			userID, p.Name, p.TargetAmount, p.CollectedTotal, p.Type, p.Remarks,
		)
	}

	if err := tx.Commit(); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]interface{}{
		"status":          "imported",
		"months_imported": len(wb.Months),
		"plans_imported":  len(wb.Plan),
	})
}

type UpsertSavingsPlanRequest struct {
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	TargetAmount   float64 `json:"target_amount"`
	CollectedTotal float64 `json:"collected_total"`
	Remarks        string  `json:"remarks"`
}

// UpsertSavingsPlanHandler creates or updates a savings goal for the authenticated user.
func UpsertSavingsPlanHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	var req UpsertSavingsPlanRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request"})
	}

	name := strings.TrimSpace(req.Name)
	planType := strings.TrimSpace(req.Type)
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}
	if planType == "" {
		planType = "Need"
	}
	if req.TargetAmount < 0 || req.CollectedTotal < 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "amounts must be non-negative"})
	}

	_, err := db.DB.Exec(`
		INSERT INTO savings_plans (user_id, name, target_amount, collected_total, type, remarks)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (user_id, name) DO UPDATE
		SET target_amount = EXCLUDED.target_amount,
		    collected_total = EXCLUDED.collected_total,
		    type = EXCLUDED.type,
		    remarks = EXCLUDED.remarks`,
		userID, name, req.TargetAmount, req.CollectedTotal, planType, strings.TrimSpace(req.Remarks),
	)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]string{"status": "saved"})
}

// DeleteSavingsPlanHandler removes a savings goal by name for the authenticated user.
func DeleteSavingsPlanHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}

	name := strings.TrimSpace(c.QueryParam("name"))
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}

	_, err := db.DB.Exec(`DELETE FROM savings_plans WHERE user_id = $1 AND name = $2`, userID, name)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusOK, map[string]string{"status": "deleted"})
}
