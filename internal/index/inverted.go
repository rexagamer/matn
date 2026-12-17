// Package index implements a concurrency-safe in-memory inverted index.
package index

import (
	"errors"
	"sort"
	"sync"

	"github.com/rexagamer/matn/internal/analysis"
	"github.com/rexagamer/matn/internal/rank"
)

// ErrEmptyID is returned when attempting to index a document with an empty ID.
var ErrEmptyID = errors.New("matn: document ID cannot be empty")

// ScoredDoc represents an internal search match paired with its BM25 score.
type ScoredDoc struct {
	ID    string
	Score float64
}

// SearchParams configures how a query is evaluated against an InvertedIndex.
type SearchParams struct {
	Limit    int
	MatchAll bool
}

// InvertedIndex stores term-to-document postings in memory and supports
// concurrent reads alongside serialized writes.
type InvertedIndex struct {
	mu       sync.RWMutex
	analyzer analysis.Analyzer
	scorer   rank.BM25

	nextID   uint32
	extToInt map[string]uint32
	intToExt map[uint32]string

	// postings maps Term -> InternalDocID -> Term Frequency.
	postings map[string]map[uint32]int

	// docTerms tracks unique terms per document to support O(k) delete and upsert.
	docTerms map[uint32][]string

	docLengths  map[uint32]int
	totalTokens int
}

// NewInvertedIndex creates an empty InvertedIndex using the given analyzer and scorer.
func NewInvertedIndex(analyzer analysis.Analyzer, scorer rank.BM25) *InvertedIndex {
	return &InvertedIndex{
		analyzer:   analyzer,
		scorer:     scorer,
		extToInt:   make(map[string]uint32),
		intToExt:   make(map[uint32]string),
		postings:   make(map[string]map[uint32]int),
		docTerms:   make(map[uint32][]string),
		docLengths: make(map[uint32]int),
	}
}

// Upsert inserts a document into the index or replaces the existing document
// with the same ID.
func (idx *InvertedIndex) Upsert(id, text string) error {
	if id == "" {
		return ErrEmptyID
	}

	// Run text analysis outside the write lock to minimize lock contention.
	terms := idx.analyzer.Analyze(text)

	idx.mu.Lock()
	defer idx.mu.Unlock()

	// Remove the previous version if this ID already exists.
	if _, exists := idx.extToInt[id]; exists {
		idx.deleteLocked(id)
	}

	// Skip storing documents that produce no searchable terms after analysis.
	if len(terms) == 0 {
		return nil
	}

	internalID := idx.nextID
	idx.nextID++

	idx.extToInt[id] = internalID
	idx.intToExt[internalID] = id
	idx.docLengths[internalID] = len(terms)
	idx.totalTokens += len(terms)

	// Count term frequencies within this document.
	tfMap := make(map[string]int, len(terms))
	for _, term := range terms {
		tfMap[term]++
	}

	uniqueTerms := make([]string, 0, len(tfMap))
	for term, tf := range tfMap {
		posting, ok := idx.postings[term]
		if !ok {
			posting = make(map[uint32]int)
			idx.postings[term] = posting
		}
		posting[internalID] = tf
		uniqueTerms = append(uniqueTerms, term)
	}

	idx.docTerms[internalID] = uniqueTerms
	return nil
}

// Delete removes the document with the given ID from the index and reports
// whether it existed.
func (idx *InvertedIndex) Delete(id string) bool {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	return idx.deleteLocked(id)
}

func (idx *InvertedIndex) deleteLocked(id string) bool {
	internalID, ok := idx.extToInt[id]
	if !ok {
		return false
	}

	for _, term := range idx.docTerms[internalID] {
		if posting, exists := idx.postings[term]; exists {
			delete(posting, internalID)
			if len(posting) == 0 {
				delete(idx.postings, term)
			}
		}
	}

	idx.totalTokens -= idx.docLengths[internalID]
	delete(idx.docLengths, internalID)
	delete(idx.docTerms, internalID)
	delete(idx.intToExt, internalID)
	delete(idx.extToInt, id)
	return true
}

// Count returns the current number of indexed documents.
func (idx *InvertedIndex) Count() int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return len(idx.extToInt)
}

// Search evaluates query against the index and returns matching documents
// sorted by descending BM25 score.
func (idx *InvertedIndex) Search(query string, params SearchParams) []ScoredDoc {
	rawTerms := idx.analyzer.Analyze(query)
	if len(rawTerms) == 0 {
		return nil
	}

	// Deduplicate query terms while preserving order.
	seen := make(map[string]struct{}, len(rawTerms))
	queryTerms := make([]string, 0, len(rawTerms))
	for _, t := range rawTerms {
		if _, ok := seen[t]; !ok {
			seen[t] = struct{}{}
			queryTerms = append(queryTerms, t)
		}
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	totalDocs := len(idx.extToInt)
	if totalDocs == 0 {
		return nil
	}
	avgDocLen := float64(idx.totalTokens) / float64(totalDocs)

	var scores map[uint32]float64
	if params.MatchAll {
		scores = idx.searchANDLocked(queryTerms, totalDocs, avgDocLen)
	} else {
		scores = idx.searchORLocked(queryTerms, totalDocs, avgDocLen)
	}

	if len(scores) == 0 {
		return nil
	}

	results := make([]ScoredDoc, 0, len(scores))
	for internalID, score := range scores {
		results = append(results, ScoredDoc{
			ID:    idx.intToExt[internalID],
			Score: score,
		})
	}

	// Sort by descending score; break ties deterministically by external ID.
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score == results[j].Score {
			return results[i].ID < results[j].ID
		}
		return results[i].Score > results[j].Score
	})

	if params.Limit > 0 && len(results) > params.Limit {
		results = results[:params.Limit]
	}

	return results
}

func (idx *InvertedIndex) searchORLocked(queryTerms []string, totalDocs int, avgDocLen float64) map[uint32]float64 {
	scores := make(map[uint32]float64)
	for _, term := range queryTerms {
		posting, ok := idx.postings[term]
		if !ok {
			continue
		}
		df := len(posting)
		for docID, tf := range posting {
			scores[docID] += idx.scorer.TermScore(tf, df, idx.docLengths[docID], totalDocs, avgDocLen)
		}
	}
	return scores
}

func (idx *InvertedIndex) searchANDLocked(queryTerms []string, totalDocs int, avgDocLen float64) map[uint32]float64 {
	// Short-circuit immediately if any required term is absent from the index.
	for _, term := range queryTerms {
		if _, ok := idx.postings[term]; !ok {
			return nil
		}
	}

	// Intersect starting from the shortest posting list to minimize candidate checks.
	sort.Slice(queryTerms, func(i, j int) bool {
		return len(idx.postings[queryTerms[i]]) < len(idx.postings[queryTerms[j]])
	})

	shortestPosting := idx.postings[queryTerms[0]]
	scores := make(map[uint32]float64)

	for docID := range shortestPosting {
		matchedAll := true
		var totalScore float64

		for _, term := range queryTerms {
			posting := idx.postings[term]
			tf, ok := posting[docID]
			if !ok {
				matchedAll = false
				break
			}
			totalScore += idx.scorer.TermScore(tf, len(posting), idx.docLengths[docID], totalDocs, avgDocLen)
		}

		if matchedAll {
			scores[docID] = totalScore
		}
	}

	return scores
}
