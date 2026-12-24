package db

import (
	"log"
)

// starterCategory is a category every new account begins with. An empty bucket marks an income category.
type starterCategory struct{ Name, Icon, Color, Bucket string }

// StarterCategories keep the names the bank statement classifier uses (package nlp).
var StarterCategories = []starterCategory{
	{"Groceries", "🥬", "#66bb6a", "Fundamentals"},
	{"Rent & Mortgage", "🏠", "#8d6e63", "Fundamentals"},
	{"Utilities", "🧾", "#4caf50", "Fundamentals"},
	{"Transportation", "🚌", "#ffb300", "Fundamentals"},
	{"Dining Out", "🍔", "#ff7043", "Fun Bucket"},
	{"Entertainment", "🍿", "#2196f3", "Fun Bucket"},
	{"Shopping", "🛍️", "#e91e63", "Fun Bucket"},
	{"Healthcare", "🩺", "#42a5f5", "Fundamentals"},
	{"Personal Care", "💅", "#9c27b0", "Fun Bucket"},
	{"Investment & Savings", "📈", "#3f51b5", "Future You"},
	{"Insurance & Taxes", "🧾", "#607d8b", "Fundamentals"},
	{"Education", "🎓", "#7e57c2", "Fundamentals"},
	{"Salary", "💰", "#26a69a", ""},
	{"Other income", "🪙", "#9575cd", ""},
}

// SeedStarterCategories gives a new account its first categories.
func SeedStarterCategories(userID string) {
	for _, c := range StarterCategories {
		if _, err := DB.Exec(`INSERT INTO categories (name, user_id, is_default, icon, color, bucket)
			SELECT $1::text, $2::uuid, true, $3, $4, $5
			WHERE NOT EXISTS (SELECT 1 FROM categories WHERE LOWER(name) = LOWER($1::text) AND user_id = $2::uuid)`,
			c.Name, userID, c.Icon, c.Color, c.Bucket); err != nil {
			log.Printf("Could not add category %s: %v", c.Name, err)
		}
	}
}
