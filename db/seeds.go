package db

import (
	"log"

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

func Seed() {
	// 1. Create a Default User
	email := "rsresta07@gmail.com"
	password := "Password123" // Change this!

	var userID string
	err := DB.Get(&userID, "SELECT id FROM users WHERE email = $1", email)

	if err != nil {
		// User doesn't exist, let's create them
		hashedPassword, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)

		err = DB.QueryRow(
			"INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id",
			email, string(hashedPassword),
		).Scan(&userID)

		if err != nil {
			log.Fatal("Could not seed user:", err)
		}
		log.Println("✅ Seeded user:", email)
	}

	// 2. Standard Categories for TF-IDF Matching
	SeedDefaultCategoriesForUser(userID)
	log.Println("✅ Default categories ready for NLP matching")
}
