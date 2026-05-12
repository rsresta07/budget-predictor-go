package nlp

import (
	"math"
	"regexp"
	"strings"
)

// Common banking and filler words that ruin NLP accuracy
var stopWords = map[string]bool{
	"pos": true, "debit": true, "credit": true, "card": true,
	"transaction": true, "at": true, "the": true, "and": true,
	"payment": true, "pur": true, "purchase": true, "visa": true,
	"mastercard": true, "fee": true, "transfer": true,
}

// Tokenize cleans the string, removes stop words, and splits into useful tokens
func Tokenize(text string) []string {
	// 1. Remove special characters and numbers (You already had this!)
	re := regexp.MustCompile(`[^a-zA-Z\s]+`)
	clean := re.ReplaceAllString(strings.ToLower(text), "")

	// 2. Split into words
	words := strings.Fields(clean)

	// 3. Remove stop words and single-letter garbage (like "a" or initials)
	var filtered []string
	for _, word := range words {
		if !stopWords[word] && len(word) > 1 {
			filtered = append(filtered, word)
		}
	}

	return filtered
}

// CosineSimilarity calculates how similar two "word count" maps are
func CosineSimilarity(vecA, vecB map[string]float64) float64 {
	var dotProduct, magA, magB float64

	for word, valA := range vecA {
		dotProduct += valA * vecB[word]
		magA += valA * valA
	}

	for _, valB := range vecB {
		magB += valB * valB
	}

	if magA == 0 || magB == 0 {
		return 0
	}

	return dotProduct / (math.Sqrt(magA) * math.Sqrt(magB))
}

// ToVector converts tokens into a frequency map (Basic TF)
func ToVector(tokens []string) map[string]float64 {
	vec := make(map[string]float64)
	for _, t := range tokens {
		vec[t]++
	}
	return vec
}
