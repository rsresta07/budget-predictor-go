package nlp

import (
	"budget-predictor/db"
	"encoding/csv"
	"io"
	"strconv"
	"sync"
)

type BulkResult struct {
	Description string
	Amount      float64
	CategoryID  string
	Score       float64
}

func ProcessCSV(reader io.Reader, userID string) []BulkResult {
	// 1. Fetch categories ONCE for the entire CSV
	var categories []CatSchema
	db.DB.Select(&categories, "SELECT id, name FROM categories WHERE user_id = $1 OR is_default = true", userID)

	csvReader := csv.NewReader(reader)
	_, _ = csvReader.Read() // Skip header

	// Channels
	jobs := make(chan []string, 100)
	resultsChan := make(chan BulkResult, 100)

	var wg sync.WaitGroup

	// 2. Start exactly 10 Worker Goroutines
	const numWorkers = 10
	for w := 1; w <= numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for record := range jobs {
				description := record[0]
				amount, _ := strconv.ParseFloat(record[1], 64)

				// Use the optimized math function (no DB calls)
				catID, score := MatchAgainstCategories(description, categories)

				resultsChan <- BulkResult{
					Description: description,
					Amount:      amount,
					CategoryID:  catID,
					Score:       score,
				}
			}
		}()
	}

	// 3. Reader Goroutine: Read CSV and push to jobs channel
	go func() {
		for {
			record, err := csvReader.Read()
			if err == io.EOF {
				break
			}
			if err != nil || len(record) < 2 {
				continue
			}
			jobs <- record
		}
		close(jobs) // Close jobs channel when reading is done
	}()

	// 4. Waiter Goroutine: Wait for workers to finish, then close results channel
	go func() {
		wg.Wait()
		close(resultsChan)
	}()

	// 5. Collect all results
	var results []BulkResult
	for res := range resultsChan {
		results = append(results, res)
	}

	return results
}
