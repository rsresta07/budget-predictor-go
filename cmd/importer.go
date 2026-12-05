package cmd

import (
	"budget-predictor/db"
	"budget-predictor/nlp"
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
)

const maxImportBytes = 5 << 20

// ImportMapping says which CSV column holds what. A negative column means "absent".
type ImportMapping struct {
	DateCol   int  `json:"date_col"`
	DescCol   int  `json:"desc_col"`
	AmountCol int  `json:"amount_col"`
	HasHeader bool `json:"has_header"`
}

type importPreview struct {
	Headers   []string      `json:"headers"`
	Rows      [][]string    `json:"rows"`
	Delimiter string        `json:"delimiter"`
	Mapping   ImportMapping `json:"mapping"`
	TotalRows int           `json:"total_rows"`
}

var dateLayouts = []string{
	"2006-01-02", "2006/01/02", "02/01/2006", "02-01-2006", "2/1/2006",
	"2 Jan 2006", "02 Jan 2006", "Jan 2, 2006", "January 2, 2006", "2006-01-02 15:04:05", "2006-01-02T15:04:05Z07:00",
}

// parseImportDate accepts the common bank-export layouts; day-first is preferred for ambiguous numeric dates.
func parseImportDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return dateOnly(t), true
		}
	}
	return time.Time{}, false
}

var numberToken = regexp.MustCompile(`\d[\d,]*(?:\.\d+)?`)

// parseImportAmount handles "1,234.50", "NPR 500", "(250)" and "-250". The sign is dropped: the log tracks spending.
func parseImportAmount(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	tok := numberToken.FindString(s)
	if tok == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(tok, ",", ""), 64)
	if err != nil {
		return 0, false
	}
	if v == 0 {
		return 0, false
	}
	return v, true
}

func detectDelimiter(sample string) rune {
	line := sample
	if i := strings.IndexAny(sample, "\r\n"); i >= 0 {
		line = sample[:i]
	}
	best, bestN := ',', strings.Count(line, ",")
	for _, d := range []rune{';', '\t', '|'} {
		if n := strings.Count(line, string(d)); n > bestN {
			best, bestN = d, n
		}
	}
	return best
}

func readCSV(data []byte) ([][]string, rune, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	delim := detectDelimiter(string(data))
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	var rows [][]string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			continue
		}
		rows = append(rows, rec)
	}
	return rows, delim, nil
}

// guessMapping inspects the header row; falls back to "description, amount".
func guessMapping(header []string) ImportMapping {
	m := ImportMapping{DateCol: -1, DescCol: 0, AmountCol: 1, HasHeader: true}
	foundDesc, foundAmt := false, false
	for i, h := range header {
		h = strings.ToLower(h)
		switch {
		case m.DateCol < 0 && strings.Contains(h, "date"):
			m.DateCol = i
		case !foundDesc && containsAny(h, "desc", "narr", "particular", "detail", "memo", "remark", "merchant", "payee", "reference"):
			m.DescCol, foundDesc = i, true
		case !foundAmt && containsAny(h, "amount", "debit", "withdraw", "paid", "spent"):
			m.AmountCol, foundAmt = i, true
		}
	}
	return m
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

func cell(row []string, i int) string {
	if i < 0 || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}

func readUpload(c echo.Context) ([]byte, error) {
	file, err := c.FormFile("file")
	if err != nil {
		return nil, errors.New("file upload failed")
	}
	if file.Size > maxImportBytes {
		return nil, errors.New("file is larger than 5 MB")
	}
	src, err := file.Open()
	if err != nil {
		return nil, errors.New("could not open file")
	}
	defer src.Close()
	return io.ReadAll(io.LimitReader(src, maxImportBytes+1))
}

// PreviewImportHandler returns the headers, a few sample rows and a guessed column mapping.
func PreviewImportHandler(c echo.Context) error {
	if uid, _ := c.Get("user_id").(string); uid == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	data, err := readUpload(c)
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	rows, delim, _ := readCSV(data)
	if len(rows) == 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "the file is empty"})
	}
	p := importPreview{Delimiter: string(delim), Mapping: guessMapping(rows[0]), TotalRows: len(rows) - 1}
	p.Headers = rows[0]
	p.Rows = rows[1:]
	if len(p.Rows) > 5 {
		p.Rows = p.Rows[:5]
	}
	// A first row whose amount cell is numeric is data, not a header.
	if _, ok := parseImportAmount(cell(rows[0], p.Mapping.AmountCol)); ok && !containsAny(strings.ToLower(strings.Join(rows[0], " ")), "amount", "debit", "desc") {
		p.Mapping.HasHeader = false
		p.TotalRows = len(rows)
		p.Rows = rows
		if len(p.Rows) > 5 {
			p.Rows = p.Rows[:5]
		}
		p.Headers = make([]string, len(rows[0]))
		for i := range p.Headers {
			p.Headers[i] = "Column " + strconv.Itoa(i+1)
		}
	}
	return c.JSON(http.StatusOK, p)
}

func formInt(c echo.Context, name string, def int) int {
	v := c.FormValue(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// BulkUploadHandler imports a CSV bank statement using the given (or default) column mapping.
// Without mapping fields it behaves like the original "description, amount" format dated today.
func BulkUploadHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	if userID == "" {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	data, err := readUpload(c)
	if err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	}
	rows, _, _ := readCSV(data)

	m := ImportMapping{DateCol: formInt(c, "date_col", -1), DescCol: formInt(c, "desc_col", 0), AmountCol: formInt(c, "amount_col", 1), HasHeader: c.FormValue("has_header") != "false"}
	if m.DescCol < 0 || m.AmountCol < 0 || m.DescCol == m.AmountCol {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "choose a description column and a different amount column"})
	}
	if m.HasHeader && len(rows) > 0 {
		rows = rows[1:]
	}
	if len(rows) == 0 {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "the file has no rows"})
	}

	var categories []nlp.CatSchema
	_ = db.DB.Select(&categories, "SELECT id, name FROM categories WHERE user_id = $1 OR is_default = true", userID)

	tx, err := db.DB.Beginx()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to start DB transaction"})
	}
	defer func() { _ = tx.Rollback() }()

	// Re-importing overlapping statements must not double-count: skip an identical live transaction on the same day.
	// clock_timestamp() (not the transaction's start time) keeps the file order for rows that share a date,
	// so "newest first" is stable.
	const query = `INSERT INTO transactions (user_id, category_id, amount, description, transaction_date, created_at)
		SELECT $1::uuid, $2::uuid, $3::numeric, $4::text, $5::date, clock_timestamp()
		WHERE NOT EXISTS (
			SELECT 1 FROM transactions
			WHERE user_id = $1::uuid AND description = $4::text AND amount = $3::numeric
			  AND transaction_date = $5::date AND is_deleted = false)`

	today := dateOnly(time.Now())
	imported, duplicates, invalid := 0, 0, 0
	for _, row := range rows {
		desc := trimLabel(cell(row, m.DescCol))
		amount, ok := parseImportAmount(cell(row, m.AmountCol))
		if desc == "" || !ok {
			invalid++
			continue
		}
		date := today
		if m.DateCol >= 0 {
			d, ok := parseImportDate(cell(row, m.DateCol))
			if !ok {
				invalid++
				continue
			}
			date = d
		}
		var catID *string
		if id, _ := nlp.MatchAgainstCategories(desc, categories); id != "" {
			catID = &id
		}
		res, err := tx.Exec(query, userID, catID, amount, desc, date.Format(dateLayout))
		if err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Database insert failed: " + err.Error()})
		}
		if n, _ := res.RowsAffected(); n > 0 {
			imported++
		} else {
			duplicates++
		}
	}
	if err := tx.Commit(); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to commit data"})
	}
	return c.JSON(http.StatusCreated, map[string]interface{}{
		"message":         "Import finished",
		"processed_count": len(rows),
		"imported_count":  imported,
		"duplicate_count": duplicates,
		"invalid_count":   invalid,
	})
}
