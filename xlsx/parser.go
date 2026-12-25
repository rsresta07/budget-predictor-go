package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type CategoryExpense struct {
	Category string  `json:"category"`
	Bucket   string  `json:"bucket"` // Fundamentals, Fun Bucket, Future You
	Amount   float64 `json:"amount"`
}

type AccountBalance struct {
	Account string  `json:"account"`
	Amount  float64 `json:"amount"`
	// Currency is the ISO code the balance is held in; empty means NPR.
	Currency string `json:"currency" db:"currency"`
	// Savings: the person keeps this account apart from the money they spend.
	Savings bool `json:"savings" db:"savings"`
	// InGoals is goal money this account holds on top of Amount, in its currency. Only for the running month.
	InGoals float64 `json:"in_goals,omitempty" db:"in_goals"`
}

type MonthlySheet struct {
	Month           string            `json:"month"`
	StartingBalance float64           `json:"starting_balance"`
	TotalNetIncome  float64           `json:"total_net_income"`
	Budget          float64           `json:"budget"`
	TotalAllocated  float64           `json:"total_allocated"`
	TotalExpense    float64           `json:"total_expense"`
	Remaining       float64           `json:"remaining"`
	Expenses        []CategoryExpense `json:"expenses"`
	Accounts        []AccountBalance  `json:"accounts"`
	// SetAside is the change of the savings accounts in this month; StartingBalance is without them.
	SetAside float64 `json:"-"`
	// Incomes is income by source; empty when only the total is known.
	Incomes map[string]float64 `json:"-"`
	// Festive is the share of the year's Dashain and Tihar days in this month.
	Festive float64 `json:"-"`
	// OneOffs are planned one-time costs that were paid in this month; they are part of Expenses.
	OneOffs []CategoryExpense `json:"-"`
}

type SavingsPlanItem struct {
	Name           string  `json:"name" db:"name"`
	TargetAmount   float64 `json:"target_amount" db:"target_amount"`
	CollectedTotal float64 `json:"collected_total" db:"collected_total"`
	Type           string  `json:"type" db:"type"`
	Remarks        string  `json:"remarks" db:"remarks"`
}

type WorkbookData struct {
	Months []MonthlySheet    `json:"months"`
	Plan   []SavingsPlanItem `json:"plan"`
}

// XML structs for minimal xlsx parsing
type xmlWorkbook struct {
	Sheets []struct {
		Name string `xml:"name,attr"`
		RID  string `xml:"id,attr"`
	} `xml:"sheets>sheet"`
}

type xmlRels struct {
	Relationships []struct {
		ID     string `xml:"Id,attr"`
		Target string `xml:"Target,attr"`
	} `xml:"Relationship"`
}

type xmlSST struct {
	SI []struct {
		T string `xml:"t"`
		R []struct {
			T string `xml:"t"`
		} `xml:"r"`
	} `xml:"si"`
}

type xmlWorksheet struct {
	Rows []struct {
		R     int `xml:"r,attr"`
		Cells []struct {
			Ref string `xml:"r,attr"`
			T   string `xml:"t,attr"`
			V   string `xml:"v"`
		} `xml:"c"`
	} `xml:"sheetData>row"`
}

func ParseReader(r io.Reader) (*WorkbookData, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid xlsx zip: %w", err)
	}

	files := make(map[string]*zip.File)
	for _, f := range zr.File {
		files[f.Name] = f
	}

	shared, err := readSharedStrings(files)
	if err != nil {
		return nil, err
	}

	wbBytes, err := readZipFile(files["xl/workbook.xml"])
	if err != nil {
		return nil, err
	}
	var wb xmlWorkbook
	if err := xml.Unmarshal(wbBytes, &wb); err != nil {
		return nil, err
	}

	relsBytes, err := readZipFile(files["xl/_rels/workbook.xml.rels"])
	if err != nil {
		return nil, err
	}
	var rels xmlRels
	if err := xml.Unmarshal(relsBytes, &rels); err != nil {
		return nil, err
	}
	ridToTarget := make(map[string]string)
	for _, rel := range rels.Relationships {
		ridToTarget[rel.ID] = "xl/" + strings.TrimPrefix(rel.Target, "/")
	}

	result := &WorkbookData{}
	skipSheets := map[string]bool{
		"Template":         true,
		"Charts":           true,
		"Category Summary": true,
	}

	for _, s := range wb.Sheets {
		target, ok := ridToTarget[s.RID]
		if !ok {
			continue
		}
		if s.Name == "Plan" {
			cells, err := readSheetCells(files[target], shared)
			if err == nil {
				result.Plan = parsePlanSheet(cells)
			}
			continue
		}
		if skipSheets[s.Name] {
			continue
		}
		cells, err := readSheetCells(files[target], shared)
		if err != nil {
			continue
		}
		ms := parseMonthlySheet(s.Name, cells)
		result.Months = append(result.Months, ms)
	}

	return result, nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	if f == nil {
		return nil, fmt.Errorf("missing file in xlsx")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func readSharedStrings(files map[string]*zip.File) ([]string, error) {
	f, ok := files["xl/sharedStrings.xml"]
	if !ok {
		return nil, nil
	}
	b, err := readZipFile(f)
	if err != nil {
		return nil, err
	}
	var sst xmlSST
	if err := xml.Unmarshal(b, &sst); err != nil {
		return nil, err
	}
	out := make([]string, len(sst.SI))
	for i, si := range sst.SI {
		if si.T != "" {
			out[i] = si.T
		} else if len(si.R) > 0 {
			var sb strings.Builder
			for _, run := range si.R {
				sb.WriteString(run.T)
			}
			out[i] = sb.String()
		}
	}
	return out, nil
}

func readSheetCells(f *zip.File, shared []string) (map[string]string, error) {
	b, err := readZipFile(f)
	if err != nil {
		return nil, err
	}
	var ws xmlWorksheet
	if err := xml.Unmarshal(b, &ws); err != nil {
		return nil, err
	}
	cells := make(map[string]string)
	for _, row := range ws.Rows {
		for _, c := range row.Cells {
			val := c.V
			if c.T == "s" && val != "" {
				idx, err := strconv.Atoi(val)
				if err == nil && idx >= 0 && idx < len(shared) {
					val = shared[idx]
				}
			}
			if val != "" {
				cells[c.Ref] = strings.TrimSpace(val)
			}
		}
	}
	return cells, nil
}

func parseFloat(s string) float64 {
	if s == "" || strings.HasPrefix(s, "#") {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}

func parsePlanSheet(cells map[string]string) []SavingsPlanItem {
	var items []SavingsPlanItem
	for r := 2; r <= 30; r++ {
		name := cells[fmt.Sprintf("B%d", r)]
		if name == "" || strings.EqualFold(name, "Total") {
			continue
		}
		items = append(items, SavingsPlanItem{
			Name:           name,
			TargetAmount:   parseFloat(cells[fmt.Sprintf("C%d", r)]),
			CollectedTotal: parseFloat(cells[fmt.Sprintf("D%d", r)]),
			Type:           cells[fmt.Sprintf("E%d", r)],
			Remarks:        cells[fmt.Sprintf("F%d", r)],
		})
	}
	return items
}

func parseMonthlySheet(name string, cells map[string]string) MonthlySheet {
	ms := MonthlySheet{
		Month:           name,
		StartingBalance: parseFloat(cells["B2"]),
		TotalNetIncome:  parseFloat(cells["B4"]),
		Budget:          parseFloat(cells["B5"]),
		TotalAllocated:  parseFloat(cells["H5"]),
		TotalExpense:    parseFloat(cells["H6"]),
		Remaining:       parseFloat(cells["H7"]),
	}

	buckets := []struct {
		nameCol string
		valCol  string
		bucket  string
	}{
		{"A", "B", "Fundamentals"},
		{"C", "D", "Fun Bucket"},
		{"E", "F", "Future You"},
	}

	for r := 10; r <= 35; r++ {
		for _, b := range buckets {
			cat := cells[fmt.Sprintf("%s%d", b.nameCol, r)]
			amt := parseFloat(cells[fmt.Sprintf("%s%d", b.valCol, r)])
			if cat != "" && amt > 0 {
				ms.Expenses = append(ms.Expenses, CategoryExpense{
					Category: cat,
					Bucket:   b.bucket,
					Amount:   amt,
				})
			}
		}
	}

	for r := 11; r <= 17; r++ {
		acc := cells[fmt.Sprintf("G%d", r)]
		if acc == "" || strings.EqualFold(acc, "Match?") {
			continue
		}
		ms.Accounts = append(ms.Accounts, AccountBalance{
			Account: acc,
			Amount:  parseFloat(cells[fmt.Sprintf("H%d", r)]),
		})
	}

	return ms
}
