package db

import (
	"log"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// DefaultCategories lists the standard categories seeded for each user.
var DefaultCategories = []string{
	"Groceries",
	"Rent & Mortgage",
	"Utilities",
	"Transportation",
	"Dining Out",
	"Entertainment",
	"Shopping",
	"Healthcare",
	"Personal Care",
	"Investment & Savings",
	"Insurance & Taxes",
	"Education",
}

// SeedDefaultCategoriesForUser ensures all default NLP categories exist for a user.
func SeedDefaultCategoriesForUser(userID string) {
	for _, name := range DefaultCategories {
		var exists bool
		err := DB.Get(&exists, "SELECT EXISTS(SELECT 1 FROM categories WHERE name = $1 AND user_id = $2)", name, userID)
		if err == nil && !exists {
			_, err = DB.Exec(
				"INSERT INTO categories (name, user_id, is_default) VALUES ($1, $2, $3)",
				name, userID, true,
			)
			if err != nil {
				log.Printf("Could not seed category %s: %v", name, err)
			}
		}
	}
}

// Seed creates the optional first user from SEED_USER_EMAIL / SEED_USER_PASSWORD and
// makes sure default categories exist. With no seed credentials configured it does nothing.
func Seed() {
	email := strings.ToLower(strings.TrimSpace(os.Getenv("SEED_USER_EMAIL")))
	password := os.Getenv("SEED_USER_PASSWORD")
	if email == "" || password == "" {
		log.Println("SEED_USER_EMAIL / SEED_USER_PASSWORD not set; skipping seed user")
		return
	}

	var userID string
	err := DB.Get(&userID, "SELECT id FROM users WHERE LOWER(email) = $1", email)
	if err != nil {
		hashedPassword, hashErr := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if hashErr != nil {
			log.Fatal("Could not hash seed password:", hashErr)
		}
		err = DB.QueryRow(
			"INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id",
			email, string(hashedPassword),
		).Scan(&userID)
		if err != nil {
			log.Fatal("Could not seed user:", err)
		}
		log.Println("Seeded user:", email)
	}

	SeedDefaultCategoriesForUser(userID)
}
