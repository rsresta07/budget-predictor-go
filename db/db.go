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

	log.Println("Database connection established")
}
