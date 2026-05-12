package nlp

import (
	"math"
	"sync"
)

// TFIDF holds the state of our corpus to calculate weights
type TFIDF struct {
	mu         sync.RWMutex
	corpusSize int
	df         map[string]int     // Document Frequency: how many documents contain this word
	idf        map[string]float64 // Inverse Document Frequency cache
}

// NewTFIDF initializes the engine
func NewTFIDF() *TFIDF {
	return &TFIDF{
		df:  make(map[string]int),
		idf: make(map[string]float64),
	}
}

// AddDocument processes a single document (category keywords) and updates frequencies
func (t *TFIDF) AddDocument(tokens []string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	// Track unique words in this specific document
	uniqueWords := make(map[string]bool)
	for _, token := range tokens {
		uniqueWords[token] = true
	}

	// Update document frequency for each unique word
	for word := range uniqueWords {
		t.df[word]++
	}
	t.corpusSize++
}

// CalculateIDF must be called after all documents are added to pre-compute the IDF scores
func (t *TFIDF) CalculateIDF() {
	t.mu.Lock()
	defer t.mu.Unlock()

	for word, count := range t.df {
		// IDF formula: log10(Total Documents / Documents containing the word)
		t.idf[word] = math.Log10(float64(t.corpusSize) / float64(count))
	}
}

// Transform takes a new string (e.g., a bank transaction) and converts it to a TF-IDF vector
func (t *TFIDF) Transform(tokens []string) map[string]float64 {
	t.mu.RLock()
	defer t.mu.RUnlock()

	// 1. Calculate Term Frequency (TF) for this specific string
	tf := make(map[string]float64)
	totalTokens := float64(len(tokens))

	if totalTokens == 0 {
		return tf
	}

	for _, token := range tokens {
		tf[token]++
	}

	// 2. Multiply TF by the pre-calculated IDF to get the final vector
	vector := make(map[string]float64)
	for word, count := range tf {
		// Normalizing TF by total words in the string helps handle long vs short descriptions
		normalizedTF := count / totalTokens

		idfVal, exists := t.idf[word]
		if !exists {
			// If the word has never been seen in training, it provides no matching value
			continue
		}
		vector[word] = normalizedTF * idfVal
	}

	return vector
}
