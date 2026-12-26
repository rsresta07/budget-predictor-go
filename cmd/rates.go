package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"masanta-api/db"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v4"
)

const (
	baseCurrency     = "NPR"
	ratesTTL         = 12 * time.Hour
	ratesMaxBytes    = 2 << 20
	nrbRatesURL      = "https://www.nrb.org.np/api/forex/v1/rates"
	fallbackRatesURL = "https://open.er-api.com/v6/latest/NPR"
)

var ratesClient = &http.Client{Timeout: 8 * time.Second}

// fetchedRates are NPR per one unit of each currency.
type fetchedRates struct {
	Rates  map[string]float64
	Source string
	Date   string // YYYY-MM-DD, may be empty
}

// parseNRBRates reads the Nepal Rastra Bank forex payload. Rates are quoted per `unit`
// (e.g. 100 INR); the midpoint of buy and sell is used. The newest dated entry wins.
func parseNRBRates(body []byte) (fetchedRates, error) {
	var doc struct {
		Data struct {
			Payload []struct {
				Date  string `json:"date"`
				Rates []struct {
					Currency struct {
						ISO3 string          `json:"iso3"`
						Unit json.RawMessage `json:"unit"`
					} `json:"currency"`
					Buy  json.RawMessage `json:"buy"`
					Sell json.RawMessage `json:"sell"`
				} `json:"rates"`
			} `json:"payload"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return fetchedRates{}, err
	}
	newest := -1
	for i, p := range doc.Data.Payload {
		if len(p.Rates) > 0 && (newest < 0 || p.Date > doc.Data.Payload[newest].Date) {
			newest = i
		}
	}
	if newest < 0 {
		return fetchedRates{}, errors.New("no rates in response")
	}
	p := doc.Data.Payload[newest]
	out := fetchedRates{Rates: map[string]float64{}, Source: "Nepal Rastra Bank", Date: p.Date}
	for _, r := range p.Rates {
		buy, sell, unit := jsonNumber(r.Buy), jsonNumber(r.Sell), jsonNumber(r.Currency.Unit)
		code := strings.ToUpper(strings.TrimSpace(r.Currency.ISO3))
		if code == "" || buy <= 0 || sell <= 0 || unit <= 0 {
			continue
		}
		out.Rates[code] = (buy + sell) / 2 / unit
	}
	if len(out.Rates) == 0 {
		return fetchedRates{}, errors.New("no usable rates in response")
	}
	return out, nil
}

// jsonNumber accepts 1.5, "1.5" or null.
func jsonNumber(raw json.RawMessage) float64 {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}

// parseERAPIRates reads open.er-api.com with NPR as the base: rates[X] is X per 1 NPR, so NPR per X is 1/rate.
func parseERAPIRates(body []byte) (fetchedRates, error) {
	var doc struct {
		Result string             `json:"result"`
		Rates  map[string]float64 `json:"rates"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return fetchedRates{}, err
	}
	if doc.Result != "success" || len(doc.Rates) == 0 {
		return fetchedRates{}, errors.New("rate service returned no rates")
	}
	out := fetchedRates{Rates: map[string]float64{}, Source: "open.er-api.com", Date: time.Now().Format(dateLayout)}
	for code, perNPR := range doc.Rates {
		if code == baseCurrency || perNPR <= 0 {
			continue
		}
		out.Rates[strings.ToUpper(code)] = 1 / perNPR
	}
	if len(out.Rates) == 0 {
		return fetchedRates{}, errors.New("no usable rates in response")
	}
	return out, nil
}

func httpGetLimited(url string) ([]byte, error) {
	resp, err := ratesClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("rate service answered %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, ratesMaxBytes))
}

// fetchLiveRates asks Nepal Rastra Bank first (the official NPR rates), then a general rate service.
// Only public rate data is requested; nothing about the user is sent.
func fetchLiveRates(now time.Time) (fetchedRates, error) {
	from, to := now.AddDate(0, 0, -6).Format(dateLayout), now.Format(dateLayout)
	if body, err := httpGetLimited(fmt.Sprintf("%s?page=1&per_page=7&from=%s&to=%s", nrbRatesURL, from, to)); err == nil {
		if r, err := parseNRBRates(body); err == nil {
			return r, nil
		} else {
			log.Printf("rates: NRB response unusable: %v", err)
		}
	} else {
		log.Printf("rates: NRB unreachable: %v", err)
	}
	body, err := httpGetLimited(fallbackRatesURL)
	if err != nil {
		return fetchedRates{}, err
	}
	return parseERAPIRates(body)
}

type rateTable struct {
	Rates     map[string]float64 `json:"rates"`
	Source    string             `json:"source"`
	RateDate  string             `json:"rate_date"`
	UpdatedAt string             `json:"updated_at"`
	Stale     bool               `json:"stale"`
}

// minRatesRefetch stops repeated taps on refresh from hammering the bank. The rates change once a day.
const minRatesRefetch = time.Minute

var refreshMu sync.Mutex

func loadRates() (rateTable, time.Time, error) {
	var rows []struct {
		Currency string     `db:"currency"`
		Rate     float64    `db:"npr_per_unit"`
		Source   string     `db:"source"`
		RateDate *time.Time `db:"rate_date"`
		Fetched  time.Time  `db:"fetched_at"`
	}
	if err := db.DB.Select(&rows, `SELECT currency, npr_per_unit, source, rate_date, fetched_at FROM exchange_rates`); err != nil {
		return rateTable{}, time.Time{}, err
	}
	t := rateTable{Rates: map[string]float64{baseCurrency: 1}}
	var newest time.Time
	for _, r := range rows {
		t.Rates[r.Currency] = r.Rate
		if r.Fetched.After(newest) {
			newest = r.Fetched
			t.Source = r.Source
			t.UpdatedAt = r.Fetched.UTC().Format(time.RFC3339)
			if r.RateDate != nil {
				t.RateDate = r.RateDate.Format(dateLayout)
			}
		}
	}
	return t, newest, nil
}

// ensureRates returns stored rates, refreshing them from the network when older than the TTL
// (or when force is set). A failed refresh keeps the stored rates and marks them stale.
func ensureRates(force bool) (rateTable, error) {
	t, newest, err := loadRates()
	if err != nil {
		return t, err
	}
	if !force && !newest.IsZero() && time.Since(newest) < ratesTTL {
		return t, nil
	}
	refreshMu.Lock()
	defer refreshMu.Unlock()
	// Another request may have refreshed while we waited.
	fresh := ratesTTL
	if force {
		fresh = minRatesRefetch
	}
	if t2, newest2, err := loadRates(); err == nil && !newest2.IsZero() && time.Since(newest2) < fresh {
		return t2, nil
	}
	live, ferr := fetchLiveRates(time.Now())
	if ferr != nil {
		log.Printf("rates: refresh failed, keeping stored rates: %v", ferr)
		t.Stale = true
		return t, nil
	}
	var date any
	if live.Date != "" {
		date = live.Date
	}
	for code, rate := range live.Rates {
		if _, err := db.DB.Exec(`
			INSERT INTO exchange_rates (currency, npr_per_unit, source, rate_date, fetched_at) VALUES ($1, $2, $3, $4, now())
			ON CONFLICT (currency) DO UPDATE SET npr_per_unit = EXCLUDED.npr_per_unit, source = EXCLUDED.source, rate_date = EXCLUDED.rate_date, fetched_at = now()`,
			code, rate, live.Source, date); err != nil {
			return t, err
		}
	}
	t, _, err = loadRates()
	return t, err
}

// toNPR converts an amount held in `currency`; ok is false when no rate is known.
func toNPR(amount float64, currency string, rates map[string]float64) (float64, bool) {
	c := strings.ToUpper(strings.TrimSpace(currency))
	if c == "" || c == baseCurrency {
		return amount, true
	}
	r, ok := rates[c]
	if !ok || r <= 0 {
		return 0, false
	}
	return amount * r, true
}

// normaliseCurrency uppercases a code, treating empty as NPR.
func normaliseCurrency(c string) string {
	c = strings.ToUpper(strings.TrimSpace(c))
	if c == "" {
		return baseCurrency
	}
	return c
}

// GetRatesHandler returns NPR-per-unit rates. ?refresh=1 forces a fetch.
func GetRatesHandler(c echo.Context) error {
	if _, ok := uid(c); !ok {
		return nil
	}
	t, err := ensureRates(c.QueryParam("refresh") == "1")
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, t)
}
