// Package index implements a concurrency-safe in-memory inverted index
// with integrated fuzzy matching, prefix/autocomplete dictionaries,
// and snapshot export/import for binary persistence.
package index

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"unicode/utf8"

	"github.com/rexagamer/matn/internal/analysis"
	"github.com/rexagamer/matn/internal/dict"
	"github.com/rexagamer/matn/internal/rank"
	"github.com/rexagamer/matn/internal/storage"
)

// ErrEmptyID is returned when attempting to index a document with an empty ID.
var ErrEmptyID = errors.New("matn: document ID cannot be empty")

// FuzzyMode controls edit-distance tolerance during query expansion.
type FuzzyMode uint8

const (
	// FuzzyAuto applies length-based edit distance limits:
	// 0 for 1-3 runes, 1 for 4-6 runes, and 2 for 7+ runes.
	FuzzyAuto FuzzyMode = iota

	// FuzzyOff disables fuzzy expansion and matches exact terms only.
	FuzzyOff

	// FuzzyMax1 allows at most 1 edit distance for terms of length 3+ runes.
	FuzzyMax1

	// FuzzyMax2 allows at most 2 edit distances for terms of length 4+ runes.
	FuzzyMax2
)

const (
	exactBoost  = 1.0
	prefixBoost = 0.85
	fuzzy1Boost = 0.70
	fuzzy2Boost = 0.45

	minPrefixRunes      = 2
	maxPrefixExpansion  = 32
	maxFuzzyExpansion   = 16
	defaultSuggestLimit = 5
)

// ScoredDoc represents an internal search match paired with its BM25 score.
type ScoredDoc struct {
	ID    string
	Score float64
}

// SearchParams configures how a query is evaluated against an InvertedIndex.
type SearchParams struct {
	Limit         int
	MatchAll      bool
	Fuzzy         FuzzyMode
	DisablePrefix bool
}

type expandedTerm struct {
	term  string
	boost float64
}

// InvertedIndex stores term-to-document postings alongside a BK-Tree and Trie
// in memory, supporting concurrent reads and serialized writes.
type InvertedIndex struct {
	mu       sync.RWMutex
	analyzer analysis.Analyzer
	scorer   rank.BM25

	nextID   uint32
	extToInt map[string]uint32
	intToExt map[uint32]string

	// postings maps Term -> InternalDocID -> Term Frequency.
	postings map[string]map[uint32]int

	// bkTree and trie track the active vocabulary for fuzzy and prefix lookups.
	bkTree *dict.BKTree
	trie   *dict.Trie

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
		bkTree:     dict.NewBKTree(),
		trie:       dict.NewTrie(),
		docTerms:   make(map[uint32][]string),
		docLengths: make(map[uint32]int),
	}
}

// ExportSnapshot captures a consistent, compacted snapshot of the index under
// a read lock so concurrent searches are never blocked during serialization.
// Live document IDs are renumbered contiguously (0..N-1) and terms are sorted
// lexicographically to maximize Delta + Varint compression efficiency.
func (idx *InvertedIndex) ExportSnapshot(disableStopwords bool) *storage.Snapshot {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	docCount := len(idx.intToExt)
	liveIDs := make([]uint32, 0, docCount)
	for id := range idx.intToExt {
		liveIDs = append(liveIDs, id)
	}
	sort.Slice(liveIDs, func(i, j int) bool {
		return liveIDs[i] < liveIDs[j]
	})

	oldToNew := make(map[uint32]uint32, docCount)
	var docs []storage.DocRecord
	if docCount > 0 {
		docs = make([]storage.DocRecord, docCount)
	}
	for newIdx, oldID := range liveIDs {
		oldToNew[oldID] = uint32(newIdx)
		docs[newIdx] = storage.DocRecord{
			ExternalID: idx.intToExt[oldID],
			Length:     uint32(idx.docLengths[oldID]),
		}
	}

	termKeys := make([]string, 0, len(idx.postings))
	for term := range idx.postings {
		termKeys = append(termKeys, term)
	}
	sort.Strings(termKeys)

	var terms []storage.TermRecord
	if len(termKeys) > 0 {
		terms = make([]storage.TermRecord, 0, len(termKeys))
	}
	for _, term := range termKeys {
		postingMap := idx.postings[term]
		if len(postingMap) == 0 {
			continue
		}

		postings := make([]storage.Posting, 0, len(postingMap))
		for oldID, tf := range postingMap {
			postings = append(postings, storage.Posting{
				DocID: oldToNew[oldID],
				TF:    uint32(tf),
			})
		}
		sort.Slice(postings, func(i, j int) bool {
			return postings[i].DocID < postings[j].DocID
		})

		terms = append(terms, storage.TermRecord{
			Term:     term,
			Postings: postings,
		})
	}

	return &storage.Snapshot{
		BM25K1:           idx.scorer.K1,
		BM25B:            idx.scorer.B,
		DisableStopwords: disableStopwords,
		TotalTokens:      uint64(idx.totalTokens),
		Docs:             docs,
		Terms:            terms,
	}
}

// LoadSnapshot reconstructs an InvertedIndex—including postings, reverse
// docTerms, BK-Tree, and Trie—in a single pass from a verified Snapshot.
func LoadSnapshot(snap *storage.Snapshot, analyzer analysis.Analyzer) (*InvertedIndex, error) {
	if snap == nil {
		return nil, fmt.Errorf("%w: nil snapshot", storage.ErrCorruptData)
	}

	docCount := len(snap.Docs)
	termCount := len(snap.Terms)
	scorer := rank.NewBM25(snap.BM25K1, snap.BM25B)

	idx := &InvertedIndex{
		analyzer:    analyzer,
		scorer:      scorer,
		nextID:      uint32(docCount),
		extToInt:    make(map[string]uint32, docCount),
		intToExt:    make(map[uint32]string, docCount),
		postings:    make(map[string]map[uint32]int, termCount),
		bkTree:      dict.NewBKTree(),
		trie:        dict.NewTrie(),
		docTerms:    make(map[uint32][]string, docCount),
		docLengths:  make(map[uint32]int, docCount),
		totalTokens: int(snap.TotalTokens),
	}

	for i, doc := range snap.Docs {
		if doc.ExternalID == "" {
			return nil, fmt.Errorf("%w: empty document ID in snapshot", storage.ErrCorruptData)
		}
		if _, dup := idx.extToInt[doc.ExternalID]; dup {
			return nil, fmt.Errorf("%w: duplicate document ID %q", storage.ErrCorruptData, doc.ExternalID)
		}

		id := uint32(i)
		idx.extToInt[doc.ExternalID] = id
		idx.intToExt[id] = doc.ExternalID
		idx.docLengths[id] = int(doc.Length)
	}

	for _, tr := range snap.Terms {
		if tr.Term == "" {
			return nil, fmt.Errorf("%w: empty term in snapshot", storage.ErrCorruptData)
		}
		if _, dup := idx.postings[tr.Term]; dup {
			return nil, fmt.Errorf("%w: duplicate term %q", storage.ErrCorruptData, tr.Term)
		}
		if len(tr.Postings) == 0 {
			continue
		}

		postingMap := make(map[uint32]int, len(tr.Postings))
		for _, p := range tr.Postings {
			if int(p.DocID) >= docCount || p.TF == 0 {
				return nil, fmt.Errorf("%w: invalid posting for term %q", storage.ErrCorruptData, tr.Term)
			}
			postingMap[p.DocID] = int(p.TF)
			idx.docTerms[p.DocID] = append(idx.docTerms[p.DocID], tr.Term)
		}

		idx.postings[tr.Term] = postingMap
		idx.bkTree.Add(tr.Term)
		idx.trie.SetDocFreq(tr.Term, len(postingMap))
	}

	return idx, nil
}

// Upsert inserts a document into the index or replaces the existing document
// with the same ID, keeping postings, BK-Tree, and Trie synchronized.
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
			idx.bkTree.Add(term)
		}
		posting[internalID] = tf
		idx.trie.SetDocFreq(term, len(posting))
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
			newDF := len(posting)
			if newDF == 0 {
				delete(idx.postings, term)
				idx.bkTree.Remove(term)
			}
			idx.trie.SetDocFreq(term, newDF)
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

// Suggest returns up to limit indexed terms matching the prefix of the final
// analyzed token in prefix, ordered by descending document frequency.
func (idx *InvertedIndex) Suggest(prefix string, limit int) []string {
	if limit <= 0 {
		limit = defaultSuggestLimit
	}

	// Analyze outside the lock so Arabic variants, digits, and case are normalized.
	tokens := idx.analyzer.Analyze(prefix)
	if len(tokens) == 0 {
		return nil
	}
	target := tokens[len(tokens)-1]

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	matches := idx.trie.PrefixSearch(target, limit)
	if len(matches) == 0 {
		return nil
	}

	suggestions := make([]string, len(matches))
	for i, m := range matches {
		suggestions[i] = m.Term
	}
	return suggestions
}

// Search evaluates query against the index with optional fuzzy and last-term
// prefix expansion, returning matching documents sorted by descending score.
func (idx *InvertedIndex) Search(query string, params SearchParams) []ScoredDoc {
	rawTerms := idx.analyzer.Analyze(query)
	if len(rawTerms) == 0 {
		return nil
	}

	lastRawTerm := rawTerms[len(rawTerms)-1]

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

	expandedQueries := make([][]expandedTerm, len(queryTerms))
	for i, term := range queryTerms {
		allowPrefix := !params.DisablePrefix && term == lastRawTerm
		expandedQueries[i] = idx.expandTermLocked(term, allowPrefix, params.Fuzzy)
	}

	var scores map[uint32]float64
	if params.MatchAll {
		scores = idx.searchANDLocked(expandedQueries, totalDocs, avgDocLen)
	} else {
		scores = idx.searchORLocked(expandedQueries, totalDocs, avgDocLen)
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

func (idx *InvertedIndex) expandTermLocked(term string, allowPrefix bool, mode FuzzyMode) []expandedTerm {
	best := make(map[string]float64)
	setBoost := func(candidate string, boost float64) {
		if prev, ok := best[candidate]; !ok || boost > prev {
			best[candidate] = boost
		}
	}

	// 1. Exact term match.
	if _, ok := idx.postings[term]; ok {
		setBoost(term, exactBoost)
	}

	runeLen := utf8.RuneCountInString(term)

	// 2. Prefix expansion for search-as-you-type on the final query term.
	if allowPrefix && runeLen >= minPrefixRunes {
		for _, m := range idx.trie.PrefixSearch(term, maxPrefixExpansion) {
			if m.Term == term {
				setBoost(m.Term, exactBoost)
			} else {
				setBoost(m.Term, prefixBoost)
			}
		}
	}

	// 3. Fuzzy expansion via BK-Tree within the configured edit-distance bound.
	if maxDist := maxFuzzyDist(runeLen, mode); maxDist > 0 {
		for _, m := range idx.bkTree.Search(term, maxDist, maxFuzzyExpansion) {
			switch m.Distance {
			case 0:
				setBoost(m.Term, exactBoost)
			case 1:
				setBoost(m.Term, fuzzy1Boost)
			default:
				setBoost(m.Term, fuzzy2Boost)
			}
		}
	}

	if len(best) == 0 {
		return nil
	}

	out := make([]expandedTerm, 0, len(best))
	for t, boost := range best {
		out = append(out, expandedTerm{term: t, boost: boost})
	}
	return out
}

func maxFuzzyDist(runeLen int, mode FuzzyMode) int {
	switch mode {
	case FuzzyOff:
		return 0
	case FuzzyMax1:
		if runeLen >= 3 {
			return 1
		}
		return 0
	case FuzzyMax2:
		if runeLen >= 4 {
			return 2
		}
		return 0
	default: // FuzzyAuto
		if runeLen <= 3 {
			return 0
		}
		if runeLen <= 6 {
			return 1
		}
		return 2
	}
}

// termScoresLocked applies Disjunction Max scoring across all expansions of a
// single query token and multiplies by a shared union-DF IDF so rare typos
// (df=1) cannot outscore exact matches via an inflated IDF.
func (idx *InvertedIndex) termScoresLocked(expanded []expandedTerm, totalDocs int, avgDocLen float64) map[uint32]float64 {
	bestTF := make(map[uint32]float64)
	for _, exp := range expanded {
		posting, ok := idx.postings[exp.term]
		if !ok {
			continue
		}
		for docID, tf := range posting {
			weighted := idx.scorer.TFNorm(tf, idx.docLengths[docID], avgDocLen) * exp.boost
			if prev, exists := bestTF[docID]; !exists || weighted > prev {
				bestTF[docID] = weighted
			}
		}
	}
	if len(bestTF) == 0 {
		return nil
	}

	idf := idx.scorer.IDF(len(bestTF), totalDocs)
	for docID, weighted := range bestTF {
		bestTF[docID] = idf * weighted
	}
	return bestTF
}

func (idx *InvertedIndex) searchORLocked(expandedQueries [][]expandedTerm, totalDocs int, avgDocLen float64) map[uint32]float64 {
	scores := make(map[uint32]float64)
	for _, expList := range expandedQueries {
		if len(expList) == 0 {
			continue
		}
		for docID, score := range idx.termScoresLocked(expList, totalDocs, avgDocLen) {
			scores[docID] += score
		}
	}
	return scores
}

func (idx *InvertedIndex) searchANDLocked(expandedQueries [][]expandedTerm, totalDocs int, avgDocLen float64) map[uint32]float64 {
	termMaps := make([]map[uint32]float64, len(expandedQueries))
	for i, expList := range expandedQueries {
		if len(expList) == 0 {
			return nil
		}
		m := idx.termScoresLocked(expList, totalDocs, avgDocLen)
		if len(m) == 0 {
			return nil
		}
		termMaps[i] = m
	}

	// Intersect starting from the smallest candidate set to minimize lookups.
	sort.Slice(termMaps, func(i, j int) bool {
		return len(termMaps[i]) < len(termMaps[j])
	})

	scores := make(map[uint32]float64)
	base := termMaps[0]
	for docID, baseScore := range base {
		matchedAll := true
		totalScore := baseScore

		for _, m := range termMaps[1:] {
			s, ok := m[docID]
			if !ok {
				matchedAll = false
				break
			}
			totalScore += s
		}

		if matchedAll {
			scores[docID] = totalScore
		}
	}

	return scores
}
