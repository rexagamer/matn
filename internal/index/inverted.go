// Package index implements a concurrency-safe in-memory multi-field inverted
// index with BM25F scoring, integrated fuzzy matching, prefix/autocomplete
// dictionaries, and v2 snapshot export/import for binary persistence.
package index

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"unicode/utf8"

	"github.com/rexagamer/matn/internal/analysis"
	"github.com/rexagamer/matn/internal/dict"
	"github.com/rexagamer/matn/internal/rank"
	"github.com/rexagamer/matn/internal/storage"
)

var (
	// ErrEmptyID is returned when attempting to index a document with an empty ID.
	ErrEmptyID = errors.New("matn: document ID cannot be empty")

	// ErrEmptyFieldName is returned when a multi-field document contains an empty field key.
	ErrEmptyFieldName = errors.New("matn: field name cannot be empty")

	// ErrTooManyFields is returned when registering a field exceeds the 256-field limit.
	ErrTooManyFields = errors.New("matn: field limit exceeded (max 256)")
)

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

// ScoredDoc represents an internal search match paired with its BM25F score.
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
	Fields        []string
	FieldWeights  map[string]float64
}

type expandedTerm struct {
	term  string
	boost float64
}

type analyzedField struct {
	name   string
	tokens []string
}

type resolvedField struct {
	id     uint8
	tokens []string
}

// InvertedIndex stores multi-field term postings alongside a BK-Tree and Trie
// in memory, supporting concurrent reads and serialized writes.
type InvertedIndex struct {
	mu       sync.RWMutex
	analyzer analysis.Analyzer
	scorer   rank.BM25

	// Field schema arrays indexed by compact uint8 FieldID.
	fieldNames     []string
	fieldIDs       map[string]uint8
	fieldWeights   []float64
	fieldTokens    []uint64
	fieldDocCounts []int

	nextID   uint32
	extToInt map[string]uint32
	intToExt map[uint32]string

	// postings maps Term -> InternalDocID -> sorted per-field term frequencies.
	postings map[string]map[uint32][]storage.FieldTF

	// bkTree and trie track the active vocabulary for fuzzy and prefix lookups.
	bkTree *dict.BKTree
	trie   *dict.Trie

	// docTerms tracks unique terms per document to support O(k) delete and upsert.
	docTerms map[uint32][]string

	// docFieldLens tracks sparse, FieldID-sorted token counts per document.
	docFieldLens map[uint32][]storage.FieldLen
	totalTokens  uint64
}

// NewInvertedIndex creates an empty InvertedIndex with optional pre-configured
// field weights. Invalid entries (empty names or non-positive/non-finite weights)
// are ignored.
func NewInvertedIndex(analyzer analysis.Analyzer, scorer rank.BM25, fieldWeights map[string]float64) *InvertedIndex {
	idx := &InvertedIndex{
		analyzer:     analyzer,
		scorer:       scorer,
		fieldIDs:     make(map[string]uint8),
		extToInt:     make(map[string]uint32),
		intToExt:     make(map[uint32]string),
		postings:     make(map[string]map[uint32][]storage.FieldTF),
		bkTree:       dict.NewBKTree(),
		trie:         dict.NewTrie(),
		docTerms:     make(map[uint32][]string),
		docFieldLens: make(map[uint32][]storage.FieldLen),
	}

	if len(fieldWeights) > 0 {
		names := make([]string, 0, len(fieldWeights))
		for name, w := range fieldWeights {
			if name == "" || math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
				continue
			}
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if len(idx.fieldNames) >= storage.MaxFields {
				break
			}
			idx.registerFieldLocked(name, fieldWeights[name])
		}
	}

	return idx
}

func (idx *InvertedIndex) registerFieldLocked(name string, weight float64) uint8 {
	if fid, ok := idx.fieldIDs[name]; ok {
		return fid
	}
	fid := uint8(len(idx.fieldNames))
	idx.fieldIDs[name] = fid
	idx.fieldNames = append(idx.fieldNames, name)
	idx.fieldWeights = append(idx.fieldWeights, weight)
	idx.fieldTokens = append(idx.fieldTokens, 0)
	idx.fieldDocCounts = append(idx.fieldDocCounts, 0)
	return fid
}

// ExportSnapshot captures a consistent, compacted v2 snapshot of the index under
// a read lock so concurrent searches are never blocked during serialization.
// Live document IDs are renumbered contiguously (0..N-1) and terms are sorted
// lexicographically to maximize Delta + Varint compression efficiency.
func (idx *InvertedIndex) ExportSnapshot(disableStopwords bool) *storage.Snapshot {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var fields []storage.FieldSchema
	if len(idx.fieldNames) > 0 {
		fields = make([]storage.FieldSchema, len(idx.fieldNames))
		for fid, name := range idx.fieldNames {
			fields[fid] = storage.FieldSchema{
				Name:        name,
				Weight:      idx.fieldWeights[fid],
				TotalTokens: idx.fieldTokens[fid],
			}
		}
	}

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
		origLens := idx.docFieldLens[oldID]
		lensCopy := make([]storage.FieldLen, len(origLens))
		copy(lensCopy, origLens)
		docs[newIdx] = storage.DocRecord{
			ExternalID:   idx.intToExt[oldID],
			FieldLengths: lensCopy,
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

		postings := make([]storage.FieldPosting, 0, len(postingMap))
		for oldID, fTFs := range postingMap {
			fCopy := make([]storage.FieldTF, len(fTFs))
			copy(fCopy, fTFs)
			postings = append(postings, storage.FieldPosting{
				DocID:  oldToNew[oldID],
				Fields: fCopy,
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
		TotalTokens:      idx.totalTokens,
		Fields:           fields,
		Docs:             docs,
		Terms:            terms,
	}
}

// LoadSnapshot reconstructs a multi-field InvertedIndex—including field schema,
// postings, reverse docTerms, BK-Tree, and Trie—in a single pass from a verified
// v2 Snapshot.
func LoadSnapshot(snap *storage.Snapshot, analyzer analysis.Analyzer) (*InvertedIndex, error) {
	if snap == nil {
		return nil, fmt.Errorf("%w: nil snapshot", storage.ErrCorruptData)
	}
	if len(snap.Fields) > storage.MaxFields {
		return nil, fmt.Errorf("%w: field count %d exceeds limit %d", storage.ErrCorruptData, len(snap.Fields), storage.MaxFields)
	}

	fieldCount := len(snap.Fields)
	docCount := len(snap.Docs)
	termCount := len(snap.Terms)
	scorer := rank.NewBM25(snap.BM25K1, snap.BM25B)

	idx := &InvertedIndex{
		analyzer:       analyzer,
		scorer:         scorer,
		fieldNames:     make([]string, fieldCount),
		fieldIDs:       make(map[string]uint8, fieldCount),
		fieldWeights:   make([]float64, fieldCount),
		fieldTokens:    make([]uint64, fieldCount),
		fieldDocCounts: make([]int, fieldCount),
		nextID:         uint32(docCount),
		extToInt:       make(map[string]uint32, docCount),
		intToExt:       make(map[uint32]string, docCount),
		postings:       make(map[string]map[uint32][]storage.FieldTF, termCount),
		bkTree:         dict.NewBKTree(),
		trie:           dict.NewTrie(),
		docTerms:       make(map[uint32][]string, docCount),
		docFieldLens:   make(map[uint32][]storage.FieldLen, docCount),
		totalTokens:    snap.TotalTokens,
	}

	for fid, f := range snap.Fields {
		if f.Name == "" {
			return nil, fmt.Errorf("%w: empty field name in snapshot", storage.ErrCorruptData)
		}
		if _, dup := idx.fieldIDs[f.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate field name %q", storage.ErrCorruptData, f.Name)
		}
		if math.IsNaN(f.Weight) || math.IsInf(f.Weight, 0) || f.Weight <= 0 {
			return nil, fmt.Errorf("%w: invalid field weight %v", storage.ErrCorruptData, f.Weight)
		}
		idx.fieldIDs[f.Name] = uint8(fid)
		idx.fieldNames[fid] = f.Name
		idx.fieldWeights[fid] = f.Weight
		idx.fieldTokens[fid] = f.TotalTokens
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

		lensCopy := make([]storage.FieldLen, len(doc.FieldLengths))
		for j, fl := range doc.FieldLengths {
			if int(fl.FieldID) >= fieldCount || fl.Length == 0 {
				return nil, fmt.Errorf("%w: invalid doc field length for %q", storage.ErrCorruptData, doc.ExternalID)
			}
			lensCopy[j] = fl
			idx.fieldDocCounts[fl.FieldID]++
		}
		idx.docFieldLens[id] = lensCopy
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

		postingMap := make(map[uint32][]storage.FieldTF, len(tr.Postings))
		for _, p := range tr.Postings {
			if int(p.DocID) >= docCount || len(p.Fields) == 0 {
				return nil, fmt.Errorf("%w: invalid posting for term %q", storage.ErrCorruptData, tr.Term)
			}
			fCopy := make([]storage.FieldTF, len(p.Fields))
			for j, ft := range p.Fields {
				if int(ft.FieldID) >= fieldCount || ft.TF == 0 {
					return nil, fmt.Errorf("%w: invalid field posting for term %q", storage.ErrCorruptData, tr.Term)
				}
				fCopy[j] = ft
			}
			postingMap[p.DocID] = fCopy
			idx.docTerms[p.DocID] = append(idx.docTerms[p.DocID], tr.Term)
		}

		idx.postings[tr.Term] = postingMap
		idx.bkTree.Add(tr.Term)
		idx.trie.SetDocFreq(tr.Term, len(postingMap))
	}

	return idx, nil
}

// Upsert inserts or replaces a single-field document stored under the default
// field name ("_default").
func (idx *InvertedIndex) Upsert(id, text string) error {
	return idx.UpsertFields(id, map[string]string{
		storage.DefaultFieldName: text,
	})
}

// UpsertFields inserts or atomically replaces a multi-field document by ID,
// keeping field statistics, postings, BK-Tree, and Trie synchronized.
func (idx *InvertedIndex) UpsertFields(id string, fields map[string]string) error {
	if id == "" {
		return ErrEmptyID
	}

	// Validate field names and run CPU-bound text analysis outside the write lock.
	analyzed := make([]analyzedField, 0, len(fields))
	for name, text := range fields {
		if name == "" {
			return ErrEmptyFieldName
		}
		tokens := idx.analyzer.Analyze(text)
		if len(tokens) == 0 {
			continue
		}
		analyzed = append(analyzed, analyzedField{
			name:   name,
			tokens: tokens,
		})
	}

	// Sort by field name so newly registered field IDs are deterministic.
	sort.Slice(analyzed, func(i, j int) bool {
		return analyzed[i].name < analyzed[j].name
	})

	idx.mu.Lock()
	defer idx.mu.Unlock()

	// Verify field capacity before mutating existing document state.
	newFieldCount := 0
	for _, af := range analyzed {
		if _, exists := idx.fieldIDs[af.name]; !exists {
			newFieldCount++
		}
	}
	if len(idx.fieldNames)+newFieldCount > storage.MaxFields {
		return ErrTooManyFields
	}

	// Remove the previous version if this ID already exists.
	if _, exists := idx.extToInt[id]; exists {
		idx.deleteLocked(id)
	}

	// Skip storing documents that produce no searchable terms after analysis.
	if len(analyzed) == 0 {
		return nil
	}

	resolved := make([]resolvedField, len(analyzed))
	for i, af := range analyzed {
		fid := idx.registerFieldLocked(af.name, storage.DefaultFieldWeight)
		resolved[i] = resolvedField{
			id:     fid,
			tokens: af.tokens,
		}
	}

	// Sort by ascending FieldID so docFieldLens and per-term FieldTF slices
	// maintain strictly ascending FieldID invariants automatically.
	sort.Slice(resolved, func(i, j int) bool {
		return resolved[i].id < resolved[j].id
	})

	internalID := idx.nextID
	idx.nextID++

	idx.extToInt[id] = internalID
	idx.intToExt[internalID] = id

	docFieldLens := make([]storage.FieldLen, len(resolved))
	termFieldTFs := make(map[string][]storage.FieldTF)

	for i, rf := range resolved {
		flen := uint32(len(rf.tokens))
		docFieldLens[i] = storage.FieldLen{
			FieldID: rf.id,
			Length:  flen,
		}
		idx.fieldTokens[rf.id] += uint64(flen)
		idx.fieldDocCounts[rf.id]++
		idx.totalTokens += uint64(flen)

		tfMap := make(map[string]uint32, len(rf.tokens))
		for _, tok := range rf.tokens {
			tfMap[tok]++
		}
		for term, tf := range tfMap {
			termFieldTFs[term] = append(termFieldTFs[term], storage.FieldTF{
				FieldID: rf.id,
				TF:      tf,
			})
		}
	}

	idx.docFieldLens[internalID] = docFieldLens

	uniqueTerms := make([]string, 0, len(termFieldTFs))
	for term, fTFs := range termFieldTFs {
		posting, ok := idx.postings[term]
		if !ok {
			posting = make(map[uint32][]storage.FieldTF)
			idx.postings[term] = posting
			idx.bkTree.Add(term)
		}
		posting[internalID] = fTFs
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

	for _, fl := range idx.docFieldLens[internalID] {
		idx.fieldTokens[fl.FieldID] -= uint64(fl.Length)
		idx.fieldDocCounts[fl.FieldID]--
		idx.totalTokens -= uint64(fl.Length)
	}

	delete(idx.docFieldLens, internalID)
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

// FieldWeights returns a defensive copy of all registered fields and their
// default BM25F weights.
func (idx *InvertedIndex) FieldWeights() map[string]float64 {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	out := make(map[string]float64, len(idx.fieldNames))
	for fid, name := range idx.fieldNames {
		out[name] = idx.fieldWeights[fid]
	}
	return out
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

type fieldScoringCtx struct {
	allowed      []bool
	weights      []float64
	avgFieldLens []float64
	totalDocs    int
}

// Search evaluates query against the index using BM25F with optional field
// scoping, per-query field weight overrides, fuzzy expansion, and last-term
// prefix expansion.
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
	if totalDocs == 0 || len(idx.fieldNames) == 0 {
		return nil
	}

	fctx, ok := idx.buildFieldScoringCtxLocked(params, totalDocs)
	if !ok {
		return nil
	}

	expandedQueries := make([][]expandedTerm, len(queryTerms))
	for i, term := range queryTerms {
		allowPrefix := !params.DisablePrefix && term == lastRawTerm
		expandedQueries[i] = idx.expandTermLocked(term, allowPrefix, params.Fuzzy)
	}

	var scores map[uint32]float64
	if params.MatchAll {
		scores = idx.searchANDLocked(expandedQueries, fctx)
	} else {
		scores = idx.searchORLocked(expandedQueries, fctx)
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

func (idx *InvertedIndex) buildFieldScoringCtxLocked(params SearchParams, totalDocs int) (fieldScoringCtx, bool) {
	fieldCount := len(idx.fieldNames)
	allowed := make([]bool, fieldCount)
	weights := make([]float64, fieldCount)
	avgLens := make([]float64, fieldCount)

	if len(params.Fields) == 0 {
		for fid := 0; fid < fieldCount; fid++ {
			allowed[fid] = true
		}
	} else {
		for _, name := range params.Fields {
			if fid, ok := idx.fieldIDs[name]; ok {
				allowed[fid] = true
			}
		}
	}

	anyActive := false
	for fid := 0; fid < fieldCount; fid++ {
		if !allowed[fid] || idx.fieldDocCounts[fid] == 0 {
			allowed[fid] = false
			continue
		}

		w := idx.fieldWeights[fid]
		if override, ok := params.FieldWeights[idx.fieldNames[fid]]; ok {
			if math.IsNaN(override) || math.IsInf(override, 0) || override <= 0 {
				w = 0
			} else {
				w = override
			}
		}
		if w <= 0 {
			allowed[fid] = false
			continue
		}

		weights[fid] = w
		avgLens[fid] = float64(idx.fieldTokens[fid]) / float64(idx.fieldDocCounts[fid])
		anyActive = true
	}

	return fieldScoringCtx{
		allowed:      allowed,
		weights:      weights,
		avgFieldLens: avgLens,
		totalDocs:    totalDocs,
	}, anyActive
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

// termScoresLocked applies Disjunction Max BM25F scoring across all expansions
// of a single query token and multiplies by a shared union-DF IDF so rare typos
// (df=1) cannot outscore exact matches via an inflated IDF.
func (idx *InvertedIndex) termScoresLocked(expanded []expandedTerm, fctx fieldScoringCtx) map[uint32]float64 {
	bestTF := make(map[uint32]float64)
	for _, exp := range expanded {
		posting, ok := idx.postings[exp.term]
		if !ok {
			continue
		}
		for docID, fieldTFs := range posting {
			docLens := idx.docFieldLens[docID]
			var pseudoTF float64
			for _, ft := range fieldTFs {
				if !fctx.allowed[ft.FieldID] {
					continue
				}
				docLen := lookupFieldLen(docLens, ft.FieldID)
				pseudoTF += idx.scorer.WeightedTF(rank.FieldTermInput{
					TF:        int(ft.TF),
					Weight:    fctx.weights[ft.FieldID],
					DocLen:    docLen,
					AvgDocLen: fctx.avgFieldLens[ft.FieldID],
				})
			}
			if pseudoTF <= 0 {
				continue
			}

			weighted := idx.scorer.Saturate(pseudoTF) * exp.boost
			if prev, exists := bestTF[docID]; !exists || weighted > prev {
				bestTF[docID] = weighted
			}
		}
	}
	if len(bestTF) == 0 {
		return nil
	}

	idf := idx.scorer.IDF(len(bestTF), fctx.totalDocs)
	for docID, weighted := range bestTF {
		bestTF[docID] = idf * weighted
	}
	return bestTF
}

func lookupFieldLen(lens []storage.FieldLen, fid uint8) int {
	for _, fl := range lens {
		if fl.FieldID == fid {
			return int(fl.Length)
		}
	}
	return 0
}

func (idx *InvertedIndex) searchORLocked(expandedQueries [][]expandedTerm, fctx fieldScoringCtx) map[uint32]float64 {
	scores := make(map[uint32]float64)
	for _, expList := range expandedQueries {
		if len(expList) == 0 {
			continue
		}
		for docID, score := range idx.termScoresLocked(expList, fctx) {
			scores[docID] += score
		}
	}
	return scores
}

func (idx *InvertedIndex) searchANDLocked(expandedQueries [][]expandedTerm, fctx fieldScoringCtx) map[uint32]float64 {
	termMaps := make([]map[uint32]float64, len(expandedQueries))
	for i, expList := range expandedQueries {
		if len(expList) == 0 {
			return nil
		}
		m := idx.termScoresLocked(expList, fctx)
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
