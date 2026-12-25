// Package cashew reads a backup of the Cashew budget app (https://github.com/jameskokoska/Cashew).
// Cashew has no API to read a person's data, but Settings > Export makes a plain SQLite file
// (named .sql or .sqlite) that holds everything.
package cashew

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotCashew is returned for any file that is not a Cashew database.
var ErrNotCashew = errors.New("this is not a Cashew backup. In Cashew open Settings, then Export, and choose the data file (.sql or .sqlite)")

// Transaction types, in the order of Cashew's TransactionSpecialType enum. -1 means an ordinary one.
const (
	typeNone         = -1
	typeUpcoming     = 0
	typeSubscription = 1
	typeRepetitive   = 2
	typeLent         = 3
	typeBorrowed     = 4
)

// correctionCategory is Cashew's built-in "Balance Correction": transfers between accounts and manual fixes.
const correctionCategory = "0"

type wallet struct {
	ID, Name, Currency string
}

type category struct {
	ID, Name, Parent   string
	Color, Icon, Emoji string
	Income             bool
}

type goal struct {
	ID, Name string
	Target   float64
	End      time.Time
	Wallet   string
	Archived bool
	Income   bool // true for a savings goal, false for a "spend up to" goal
	Loan     bool
}

type txn struct {
	ID, Name, Note, Category, Sub, Wallet, Goal, Loan, Pair string
	Amount                                                  float64
	Date                                                    time.Time
	Income, Paid, Skipped                                   bool
	Type                                                    int
	Every, Unit                                             int // repeats every Every × Unit
	End                                                     time.Time
}

type budget struct {
	Amount      float64
	Start       time.Time
	Every, Unit int
	Wallet      string
	Limits      map[string]float64 // category id -> amount
}

// Data is the raw content of a backup.
type Data struct {
	Schema     int
	wallets    []wallet
	categories map[string]category
	goals      []goal
	txns       []txn
	budgets    []budget
	perUSD     map[string]float64 // Cashew's cached exchange rates, units per US dollar
}

// IsSQLite reports whether the bytes start like an SQLite database.
func IsSQLite(head []byte) bool { return bytes.HasPrefix(head, []byte("SQLite format 3\x00")) }

// Read opens the backup at path without ever writing to it.
func Read(path string, loc *time.Location) (*Data, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 16)
	_, err = f.Read(head)
	f.Close()
	if err != nil || !IsSQLite(head) {
		return nil, ErrNotCashew
	}
	// The file comes from an upload: read-only, and no functions or virtual tables from its own schema.
	dsn := (&url.URL{Scheme: "file", Path: path}).String() + "?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=trusted_schema(0)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)

	r := reader{db: conn, loc: loc}
	d, err := r.all()
	if err != nil {
		if errors.Is(err, ErrNotCashew) {
			return nil, err
		}
		return nil, fmt.Errorf("the Cashew backup could not be read: %w", err)
	}
	return d, nil
}

type reader struct {
	db  *sql.DB
	loc *time.Location
}

// columns lists a real table's columns; a view with the same name does not count.
func (r reader) columns(table string) (map[string]bool, error) {
	out := map[string]bool{}
	var n int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n == 0 {
		return out, err
	}
	rows, err := r.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out[c] = true
	}
	return out, rows.Err()
}

// each selects the wanted columns. A column missing in an older Cashew version is replaced by its
// default, so one query works across schema versions. want holds "column" or "column|default".
func (r reader) each(table string, want []string, row func(scan func(...any) error) error) error {
	have, err := r.columns(table)
	if err != nil || len(have) == 0 {
		return err
	}
	sel := make([]string, len(want))
	for i, w := range want {
		name, def, _ := strings.Cut(w, "|")
		if def == "" {
			def = "''"
		}
		if have[name] {
			sel[i] = fmt.Sprintf(`COALESCE("%s", %s)`, name, def)
		} else {
			sel[i] = def
		}
	}
	rows, err := r.db.Query(`SELECT ` + strings.Join(sel, ", ") + ` FROM "` + table + `"`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (r reader) at(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).In(r.loc)
}

func (r reader) all() (*Data, error) {
	for _, t := range []string{"wallets", "categories", "transactions"} {
		cols, err := r.columns(t)
		if err != nil {
			return nil, err
		}
		if len(cols) == 0 {
			return nil, ErrNotCashew
		}
	}
	d := &Data{categories: map[string]category{}, perUSD: map[string]float64{}}
	if err := r.db.QueryRow(`PRAGMA user_version`).Scan(&d.Schema); err != nil {
		return nil, err
	}
	if err := r.each("wallets", []string{"wallet_pk", "name", "currency"}, func(scan func(...any) error) error {
		var w wallet
		err := scan(&w.ID, &w.Name, &w.Currency)
		w.Currency = strings.ToUpper(strings.TrimSpace(w.Currency))
		d.wallets = append(d.wallets, w)
		return err
	}); err != nil {
		return nil, err
	}
	if err := r.each("categories", []string{"category_pk", "name", "main_category_pk", "income|0", "colour", "icon_name", "emoji_icon_name"}, func(scan func(...any) error) error {
		var c category
		err := scan(&c.ID, &c.Name, &c.Parent, &c.Income, &c.Color, &c.Icon, &c.Emoji)
		d.categories[c.ID] = c
		return err
	}); err != nil {
		return nil, err
	}
	if err := r.each("objectives", []string{"objective_pk", "name", "amount|0", "end_date|0", "wallet_fk", "archived|0", "income|0", "type|0"}, func(scan func(...any) error) error {
		var g goal
		var end, kind int64
		err := scan(&g.ID, &g.Name, &g.Target, &end, &g.Wallet, &g.Archived, &g.Income, &kind)
		g.End, g.Loan = r.at(end), kind != 0
		d.goals = append(d.goals, g)
		return err
	}); err != nil {
		return nil, err
	}
	if err := r.each("transactions", []string{
		"transaction_pk", "name", "note", "category_fk", "sub_category_fk", "wallet_fk", "objective_fk", "objective_loan_fk", "paired_transaction_fk",
		"amount|0", "date_created|0", "income|0", "paid|0", "skip_paid|0", "type|-1", "period_length|0", "reoccurrence|0", "end_date|0",
	}, func(scan func(...any) error) error {
		var t txn
		var date, end int64
		err := scan(&t.ID, &t.Name, &t.Note, &t.Category, &t.Sub, &t.Wallet, &t.Goal, &t.Loan, &t.Pair,
			&t.Amount, &date, &t.Income, &t.Paid, &t.Skipped, &t.Type, &t.Every, &t.Unit, &end)
		t.Date, t.End = r.at(date), r.at(end)
		d.txns = append(d.txns, t)
		return err
	}); err != nil {
		return nil, err
	}
	if err := r.budgets(d); err != nil {
		return nil, err
	}
	d.readRates(r.db)
	return d, nil
}

// budgets keeps budgets that cover all spending: one limited to a few categories or to hand-picked
// transactions says nothing about the whole month.
func (r reader) budgets(d *Data) error {
	limits := map[string]map[string]float64{}
	if err := r.each("category_budget_limits", []string{"category_fk", "budget_fk", "amount|0"}, func(scan func(...any) error) error {
		var cat, bud string
		var amt float64
		err := scan(&cat, &bud, &amt)
		if limits[bud] == nil {
			limits[bud] = map[string]float64{}
		}
		limits[bud][cat] = amt
		return err
	}); err != nil {
		return err
	}
	return r.each("budgets", []string{"budget_pk", "amount|0", "start_date|0", "period_length|0", "reoccurrence|0", "wallet_fk",
		"income|0", "archived|0", "added_transactions_only|0", "category_fks"}, func(scan func(...any) error) error {
		var b budget
		var id, only string
		var start int64
		var income, archived, added bool
		if err := scan(&id, &b.Amount, &start, &b.Every, &b.Unit, &b.Wallet, &income, &archived, &added, &only); err != nil {
			return err
		}
		var picked []string
		_ = json.Unmarshal([]byte(only), &picked)
		if income || archived || added || len(picked) > 0 || b.Amount <= 0 {
			return nil
		}
		b.Start, b.Limits = r.at(start), limits[id]
		d.budgets = append(d.budgets, b)
		return nil
	})
}

// readRates is best effort: without rates only accounts in the home currency convert.
func (d *Data) readRates(db *sql.DB) {
	var raw string
	if db.QueryRow(`SELECT settings_j_s_o_n FROM app_settings LIMIT 1`).Scan(&raw) != nil {
		return
	}
	var s struct {
		Rates map[string]any `json:"cachedCurrencyExchange"`
	}
	if json.Unmarshal([]byte(raw), &s) != nil {
		return
	}
	for k, v := range s.Rates {
		if f, ok := v.(float64); ok && f > 0 {
			d.perUSD[strings.ToUpper(k)] = f
		}
	}
}
