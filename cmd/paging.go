package cmd

import (
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
)

// Every list endpoint pages the same way: ?page=1&limit=20&search=...
// Pages hold between 1 and 20 items; 20 is the default and the ceiling.
const (
	defaultPageSize = 20
	maxPageSize     = 20
)

// Page is the common list envelope. Summary carries whole-list figures (totals, counts)
// that a single page cannot show.
type Page[T any] struct {
	Items   []T  `json:"items"`
	Total   int  `json:"total"`
	Page    int  `json:"page"`
	Limit   int  `json:"limit"`
	HasMore bool `json:"has_more"`
	Summary any  `json:"summary,omitempty"`
}

// pageArgs reads page and limit from the query string and returns them with the SQL offset.
func pageArgs(c echo.Context, defaultLimit int) (page, limit, offset int) {
	page = 1
	if p, err := strconv.Atoi(c.QueryParam("page")); err == nil && p > 0 {
		page = p
	}
	limit = defaultLimit
	if limit < 1 || limit > maxPageSize {
		limit = defaultPageSize
	}
	if l, err := strconv.Atoi(c.QueryParam("limit")); err == nil && l > 0 {
		limit = l
		if limit > maxPageSize {
			limit = maxPageSize
		}
	}
	return page, limit, (page - 1) * limit
}

// searchTerm is the trimmed ?search= value.
func searchTerm(c echo.Context) string { return strings.TrimSpace(c.QueryParam("search")) }

// likePattern turns a search term into an ILIKE pattern, escaping wildcard characters.
func likePattern(term string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(term) + "%"
}

// makePage wraps one page of items. A nil slice becomes [] so clients never see null.
func makePage[T any](items []T, total, page, limit int, summary any) Page[T] {
	if items == nil {
		items = []T{}
	}
	return Page[T]{Items: items, Total: total, Page: page, Limit: limit, HasMore: page*limit < total, Summary: summary}
}

// slicePage returns the items for a page of an already-loaded list (for lists that are
// computed in Go, such as running balances or due dates, rather than read with LIMIT/OFFSET).
func slicePage[T any](all []T, page, limit int) []T {
	start := (page - 1) * limit
	if start >= len(all) {
		return []T{}
	}
	end := start + limit
	if end > len(all) {
		end = len(all)
	}
	return all[start:end]
}
