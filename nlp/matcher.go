package nlp

import (
	"budget-predictor/db"
)

var (
	trainingData = map[string][]string{
		"Groceries":            {"supermarket", "mart", "bhatbhateni", "bigmart", "food", "dairy", "vegetables", "meat", "kirana", "salesberry", "grocery"},
		"Rent & Mortgage":      {"rent", "mortgage", "lease", "landlord", "apartment", "room", "housing"},
		"Utilities":            {"electricity", "water", "internet", "nea", "adsl", "recharge", "ntc", "ncell", "vianet", "worldlink", "khanepani", "garbage", "fohor"},
		"Transportation":       {"uber", "pathao", "indriver", "fuel", "petrol", "gas", "garage", "taxi", "bus", "flight", "airlines", "yatayat", "parking", "toll"},
		"Dining Out":           {"restaurant", "cafe", "coffee", "bakery", "pizza", "burger", "kfc", "momo", "sekuwa", "bar", "foodmandu", "bhojdeals", "syanko"},
		"Entertainment":        {"cinema", "movie", "qfx", "netflix", "spotify", "gaming", "futsal", "concert", "club", "pub", "ticket", "steam", "playstation"},
		"Shopping":             {"mall", "clothing", "shoes", "daraz", "electronics", "fashion", "cosmetics", "miniso", "cg", "store", "apparel"},
		"Healthcare":           {"hospital", "clinic", "pharmacy", "medicine", "doctor", "dentist", "mediciti", "vayodha", "norvic", "lab", "blood", "medical"},
		"Personal Care":        {"salon", "haircut", "spa", "gym", "fitness", "massage", "barber", "parlour"},
		"Investment & Savings": {"stock", "broker", "tms", "sip", "ipo", "capital", "mutual", "fd", "deposit", "saving", "shares", "dividend"},
		"Insurance & Taxes":    {"insurance", "premium", "tax", "vat", "ird", "policy", "life", "vehicle"},
		"Education":            {"college", "school", "university", "tuition", "course", "udemy", "books", "library", "stationery"},
	}

	// Global TFIDF Engine
	Engine *TFIDF
)

// CatSchema represents the DB structure
type CatSchema struct {
	ID   string `db:"id"`
	Name string `db:"name"`
}

// InitEngine runs once when the app starts to train the NLP model
func InitEngine() {
	Engine = NewTFIDF()

	// Feed the training data into the engine as "documents"
	for _, keywords := range trainingData {
		Engine.AddDocument(keywords)
	}

	// Calculate the mathematical weights now that all data is loaded
	Engine.CalculateIDF()
}

// FindBestCategory queries the DB (used for single transactions)
func FindBestCategory(description string, userID string) (string, float64) {
	var categories []CatSchema
	db.DB.Select(&categories, "SELECT id, name FROM categories WHERE user_id = $1 OR is_default = true", userID)

	return MatchAgainstCategories(description, categories)
}

// MatchAgainstCategories does the pure math (used for bulk uploads to prevent DB spam)
func MatchAgainstCategories(description string, categories []CatSchema) (string, float64) {
	tokens := Tokenize(description)
	transactionVec := Engine.Transform(tokens)

	var bestCategoryID string
	var highestScore float64

	for _, cat := range categories {
		keywords, exists := trainingData[cat.Name]
		if !exists {
			continue
		}

		categoryVec := Engine.Transform(keywords)
		score := CosineSimilarity(transactionVec, categoryVec)

		if score > highestScore {
			highestScore = score
			bestCategoryID = cat.ID
		}
	}

	return bestCategoryID, highestScore
}
