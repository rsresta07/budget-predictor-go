package db

import (
	"log"

	"budget-predictor/migration"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/pressly/goose/v3"
)

var DB *sqlx.DB

func InitDB(dataSourceName string) {
	var err error
	DB, err = sqlx.Connect("postgres", dataSourceName)
	if err != nil {
		log.Fatalln("Failed to connect to database:", err)
	}

	// Verify connection
	if err = DB.Ping(); err != nil {
		log.Fatalln("Database is unreachable:", err)
	}

	// Every migration is safe to re-run, so a fresh cloud database and an older local one both end up
	// on the current schema without a manual step.
	goose.SetBaseFS(migration.FS)
	if err = goose.SetDialect("postgres"); err != nil {
		log.Fatalln("Migrations:", err)
	}
	if err = goose.Up(DB.DB, "."); err != nil {
		log.Fatalln("Could not update the database schema:", err)
	}

	// Keep older databases that never ran migration 00005 working.
	if _, err = DB.Exec(`ALTER TABLE transactions ADD COLUMN IF NOT EXISTS is_deleted BOOLEAN NOT NULL DEFAULT false`); err != nil {
		log.Printf("Warning: could not ensure transactions.is_deleted column: %v", err)
	}

	if _, err = DB.Exec(`CREATE TABLE IF NOT EXISTS recurring_items (
		id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
		user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		kind TEXT NOT NULL CHECK (kind IN ('expense', 'income')),
		name TEXT NOT NULL,
		bucket TEXT NOT NULL DEFAULT '',
		amount NUMERIC(12, 2) NOT NULL CHECK (amount > 0),
		created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(user_id, kind, name, bucket)
	)`); err != nil {
		log.Printf("Warning: could not ensure recurring_items table: %v", err)
	}

	for _, stmt := range []string{
		`ALTER TABLE recurring_items ADD COLUMN IF NOT EXISTS frequency TEXT NOT NULL DEFAULT 'monthly'`,
		`ALTER TABLE recurring_items ADD COLUMN IF NOT EXISTS due_day INT NOT NULL DEFAULT 1`,
		`ALTER TABLE recurring_items ADD COLUMN IF NOT EXISTS due_month INT NOT NULL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS category_allowances (
			id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			category TEXT NOT NULL,
			amount NUMERIC(12, 2) NOT NULL CHECK (amount >= 0),
			rollover BOOLEAN NOT NULL DEFAULT false,
			created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, category)
		)`,
		`CREATE TABLE IF NOT EXISTS debts (
			id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			balance NUMERIC(14, 2) NOT NULL CHECK (balance >= 0),
			apr NUMERIC(6, 2) NOT NULL DEFAULT 0 CHECK (apr >= 0),
			min_payment NUMERIC(12, 2) NOT NULL DEFAULT 0 CHECK (min_payment >= 0),
			created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, name)
		)`,
		`CREATE TABLE IF NOT EXISTS debt_balances (
			debt_id UUID NOT NULL REFERENCES debts(id) ON DELETE CASCADE,
			month_start DATE NOT NULL,
			balance NUMERIC(14, 2) NOT NULL,
			PRIMARY KEY (debt_id, month_start)
		)`,
		`CREATE TABLE IF NOT EXISTS spend_tags (
			id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			tag TEXT NOT NULL,
			amount NUMERIC(12, 2) NOT NULL CHECK (amount > 0),
			category TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			spent_on DATE NOT NULL,
			created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
		)`,
		`ALTER TABLE month_accounts ADD COLUMN IF NOT EXISTS currency TEXT NOT NULL DEFAULT 'NPR'`,
		`CREATE TABLE IF NOT EXISTS exchange_rates (
			currency TEXT PRIMARY KEY,
			npr_per_unit NUMERIC(18, 6) NOT NULL CHECK (npr_per_unit > 0),
			source TEXT NOT NULL,
			rate_date DATE,
			fetched_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS savings_ledger (
			id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			month_start DATE NOT NULL,
			delta NUMERIC(12, 2) NOT NULL,
			kind TEXT NOT NULL DEFAULT 'deposit',
			created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS savings_ledger_user_month_idx ON savings_ledger (user_id, month_start)`,
		`ALTER TABLE savings_plans ADD COLUMN IF NOT EXISTS target_date DATE`,
		`CREATE TABLE IF NOT EXISTS user_settings (
			user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			backup_enabled BOOLEAN NOT NULL DEFAULT TRUE,
			last_backup_at TIMESTAMP WITH TIME ZONE
		)`,
		`CREATE TABLE IF NOT EXISTS household_members (
			owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			member_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
			PRIMARY KEY (owner_id, member_id),
			CHECK (owner_id <> member_id)
		)`,
		`CREATE TABLE IF NOT EXISTS entry_log (
			id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
			owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			actor_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			month_id UUID NOT NULL REFERENCES budget_months(id) ON DELETE CASCADE,
			category TEXT NOT NULL,
			bucket TEXT NOT NULL,
			delta NUMERIC(14,2) NOT NULL,
			created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS account_prefs (
			user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			account TEXT NOT NULL,
			savings BOOLEAN NOT NULL DEFAULT FALSE
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS account_prefs_user_account_idx ON account_prefs (user_id, LOWER(account))`,
		`CREATE INDEX IF NOT EXISTS entry_log_owner_month_idx ON entry_log (owner_id, month_id)`,
		`CREATE INDEX IF NOT EXISTS spend_tags_user_tag_idx ON spend_tags (user_id, tag)`,
	} {
		if _, err = DB.Exec(stmt); err != nil {
			log.Printf("Warning: schema ensure failed: %v", err)
		}
	}

	log.Println("Database connection established")
}
