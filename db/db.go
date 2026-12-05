package db

import (
	"log"

	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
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

	// Keep older databases that never ran migration 00005 working.
	if _, err = DB.Exec(`ALTER TABLE transactions ADD COLUMN IF NOT EXISTS is_deleted BOOLEAN NOT NULL DEFAULT false`); err != nil {
		log.Printf("Warning: could not ensure transactions.is_deleted column: %v", err)
	}

	log.Println("Database connection established")
}
