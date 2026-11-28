package xlsx

import (
	"os"
	"testing"
)

func TestParseAndPredictBudgetTracking(t *testing.T) {
	f, err := os.Open("../../Budget Tracking.xlsx")
	if err != nil {
		t.Skipf("Budget Tracking.xlsx not found: %v", err)
	}
	defer f.Close()

	wb, err := ParseReader(f)
	if err != nil {
		t.Fatalf("ParseReader failed: %v", err)
	}
	if len(wb.Months) == 0 {
		t.Fatalf("expected monthly sheets, got 0")
	}
	if len(wb.Plan) == 0 {
		t.Fatalf("expected plan items, got 0")
	}

	pred := PredictNextMonth(wb)
	if pred.MonthsAnalyzed != len(wb.Months) {
		t.Fatalf("expected %d months analyzed, got %d", len(wb.Months), pred.MonthsAnalyzed)
	}
	if pred.PredictedTotalExpense <= 0 {
		t.Fatalf("expected positive predicted total expense, got %f", pred.PredictedTotalExpense)
	}
	t.Logf("Parsed %d months, %d plan items. Predicted next month expense: %.2f, recommended budget: %.2f",
		len(wb.Months), len(wb.Plan), pred.PredictedTotalExpense, pred.RecommendedBudget)
}
