// Package index implements a concurrency-safe in-memory multi-field inverted
// index with BM25F scoring, integrated fuzzy matching, prefix/autocomplete
// dictionaries, Top-K min-heap selection, and v2 snapshot export/import.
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

type docPosting struct {
	docID  uint32
	fields []storage.FieldTF
}

// postingList stores a term's postings in a dense contiguous slice for fast
// cache-friendly Search scans alongside an index map for O(1) swap-remove deletes.
type postingList struct {
	entries []docPosting
	pos     map[uint32]int
}

func newPostingList(capacity int) *postingList {
	if capacity < 1 {
		capacity = 1
	}
	return &postingList{
		entries: make([]docPosting, 0, capacity),
		pos:     make(map[uint32]int, capacity),
	}
}

func (pl *postingList) upsert(docID uint32, fields []storage.FieldTF) {
	if idx, exists := pl.pos[docID]; exists {
		pl.entries[idx].fields = fields
		return
	}
	pl.pos[docID] = len(pl.entries)
	pl.entries = append(pl.entries, docPosting{
		docID:  docID,
		fields: fields,
	})
}

func (pl *postingList) remove(docID uint32) {
	idx, exists := pl.pos[docID]
	if !exists {
		return
	}
	last := len(pl.entries) - 1
	if idx != last {
		moved := pl.entries[last]
		pl.entries[idx] = moved
		pl.pos[moved.docID] = idx
	}
	pl.entries[last] = docPosting{}
	pl.entries = pl.entries[:last]
	delete(pl.pos, docID)
}

type fieldScoringCtx struct {
	allowed      []bool
	weights      []float64
	avgFieldLens []float64
	totalDocs    int
	allAllowed   bool
}

// searchScratch holds reusable per-query scoring buffers obtained from sync.Pool
// so concurrent Search calls avoid repeated hash map and slice allocations.
type searchScratch struct {
	docScores      []float64
	docStamps      []uint32
	docMatchCounts []uint32
	queryStamp     uint32
	touchedDocs    []uint32

	termBest    []float64
	termStamps  []uint32
	termStamp   uint32
	termTouched []uint32

	allowed      []bool
	weights      []float64
	avgFieldLens []float64

	expandBest map[string]float64
	expandPool []expandedTerm
}

func (sc *searchScratch) prepare(numSlots, fieldCount int) (uint32, fieldScoringCtx) {
	if len(sc.docScores) < numSlots {
		sc.docScores = make([]float64, numSlots)
		sc.docStamps = make([]uint32, numSlots)
		sc.docMatchCounts = make([]uint32, numSlots)
		sc.termBest = make([]float64, numSlots)
		sc.termStamps = make([]uint32, numSlots)
	}
	if len(sc.allowed) < fieldCount {
		sc.allowed = make([]bool, fieldCount)
		sc.weights = make([]float64, fieldCount)
		sc.avgFieldLens = make([]float64, fieldCount)
	}
	if sc.expandBest == nil {
		sc.expandBest = make(map[string]float64, 32)
	}

	sc.queryStamp++
	if sc.queryStamp == 0 {
		clear(sc.docStamps)
		sc.queryStamp = 1
	}

	sc.touchedDocs = sc.touchedDocs[:0]
	sc.expandPool = sc.expandPool[:0]

	return sc.queryStamp, fieldScoringCtx{
		allowed:      sc.allowed[:fieldCount],
		weights:      sc.weights[:fieldCount],
		avgFieldLens: sc.avgFieldLens[:fieldCount],
	}
}

func (sc *searchScratch) nextTermStamp() uint32 {
	sc.termStamp++
	if sc.termStamp == 0 {
		clear(sc.termStamps)
		sc.termStamp = 1
	}
	sc.termTouched = sc.termTouched[:0]
	return sc.termStamp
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

	// Dense internal docID tables with free-slot reuse for O(1) lookup during Search.
	extToInt     map[string]uint32
	intToExt     []string
	docTerms     [][]string
	docFieldLens [][]storage.FieldLen
	freeIDs      []uint32

	// postings maps Term -> dense postingList.
	postings map[string]*postingList

	// bkTree and trie track the active vocabulary for fuzzy and prefix lookups.
	bkTree *dict.BKTree
	trie   *dict.Trie

	totalTokens uint64
	scratchPool sync.Pool
}

// NewInvertedIndex creates an empty InvertedIndex with optional pre-configured
// field weights. Invalid entries (empty names or non-positive/non-finite weights)
// are ignored.
func NewInvertedIndex(analyzer analysis.Analyzer, scorer rank.BM25, fieldWeights map[string]float64) *InvertedIndex {
	idx := &InvertedIndex{
		analyzer: analyzer,
		scorer:   scorer,
		fieldIDs: make(map[string]uint8),
		extToInt: make(map[string]uint32),
		postings: make(map[string]*postingList),
		bkTree:   dict.NewBKTree(),
		trie:     dict.NewTrie(),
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

func (idx *InvertedIndex) getScratch() *searchScratch {
	if v := idx.scratchPool.Get(); v != nil {
		return v.(*searchScratch)
	}
	return &searchScratch{}
}

func (idx *InvertedIndex) putScratch(sc *searchScratch) {
	// Release string references before returning scratch buffers to the pool.
	clear(sc.expandPool)
	sc.expandPool = sc.expandPool[:0]
	clear(sc.expandBest)
	sc.touchedDocs = sc.touchedDocs[:0]
	sc.termTouched = sc.termTouched[:0]
	idx.scratchPool.Put(sc)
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

	docCount := len(idx.extToInt)
	oldToNew := make([]uint32, len(idx.intToExt))
	var docs []storage.DocRecord
	if docCount > 0 {
		docs = make([]storage.DocRecord, docCount)
	}

	newIdx := 0
	for oldID, extID := range idx.intToExt {
		if extID == "" {
			continue
		}
		oldToNew[oldID] = uint32(newIdx)
		origLens := idx.docFieldLens[oldID]
		lensCopy := make([]storage.FieldLen, len(origLens))
		copy(lensCopy, origLens)
		docs[newIdx] = storage.DocRecord{
			ExternalID:   extID,
			FieldLengths: lensCopy,
		}
		newIdx++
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
		pl := idx.postings[term]
		if len(pl.entries) == 0 {
			continue
		}

		postings := make([]storage.FieldPosting, len(pl.entries))
		for i, entry := range pl.entries {
			fCopy := make([]storage.FieldTF, len(entry.fields))
			copy(fCopy, entry.fields)
			postings[i] = storage.FieldPosting{
				DocID:  oldToNew[entry.docID],
				Fields: fCopy,
			}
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
		extToInt:       make(map[string]uint32, docCount),
		intToExt:       make([]string, docCount),
		docTerms:       make([][]string, docCount),
		docFieldLens:   make([][]storage.FieldLen, docCount),
		postings:       make(map[string]*postingList, termCount),
		bkTree:         dict.NewBKTree(),
		trie:           dict.NewTrie(),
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

		pl := newPostingList(len(tr.Postings))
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
			pl.upsert(p.DocID, fCopy)
			idx.docTerms[p.DocID] = append(idx.docTerms[p.DocID], tr.Term)
		}

		idx.postings[tr.Term] = pl
		idx.bkTree.Add(tr.Term)
		idx.trie.SetDocFreq(tr.Term, len(pl.entries))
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

	var internalID uint32
	if n := len(idx.freeIDs); n > 0 {
		internalID = idx.freeIDs[n-1]
		idx.freeIDs = idx.freeIDs[:n-1]
	} else {
		internalID = uint32(len(idx.intToExt))
		idx.intToExt = append(idx.intToExt, "")
		idx.docTerms = append(idx.docTerms, nil)
		idx.docFieldLens = append(idx.docFieldLens, nil)
	}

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
		pl, ok := idx.postings[term]
		if !ok {
			pl = newPostingList(4)
			idx.postings[term] = pl
			idx.bkTree.Add(term)
		}
		pl.upsert(internalID, fTFs)
		idx.trie.SetDocFreq(term, len(pl.entries))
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
		if pl, exists := idx.postings[term]; exists {
			pl.remove(internalID)
			newDF := len(pl.entries)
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

	idx.docFieldLens[internalID] = nil
	idx.docTerms[internalID] = nil
	idx.intToExt[internalID] = ""
	idx.freeIDs = append(idx.freeIDs, internalID)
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

type queryExpansion struct {
	terms []expandedTerm
	estDF int
}

// Search evaluates query against the index using BM25F with optional field
// scoping, per-query field weight overrides, fuzzy expansion, last-term prefix
// expansion, and Top-K min-heap result selection.
func (idx *InvertedIndex) Search(query string, params SearchParams) []ScoredDoc {
	rawTerms := idx.analyzer.Analyze(query)
	if len(rawTerms) == 0 {
		return nil
	}

	lastRawTerm := rawTerms[len(rawTerms)-1]

	// Deduplicate query terms while preserving order. Use stack-backed linear
	// deduplication for typical short queries to avoid map allocations.
	var termStack [8]string
	queryTerms := termStack[:0]
	if len(rawTerms) <= len(termStack) {
		for _, t := range rawTerms {
			dup := false
			for _, existing := range queryTerms {
				if existing == t {
					dup = true
					break
				}
			}
			if !dup {
				queryTerms = append(queryTerms, t)
			}
		}
	} else {
		seen := make(map[string]struct{}, len(rawTerms))
		queryTerms = make([]string, 0, len(rawTerms))
		for _, t := range rawTerms {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				queryTerms = append(queryTerms, t)
			}
		}
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	totalDocs := len(idx.extToInt)
	fieldCount := len(idx.fieldNames)
	if totalDocs == 0 || fieldCount == 0 {
		return nil
	}

	sc := idx.getScratch()
	defer idx.putScratch(sc)

	queryStamp, fctx := sc.prepare(len(idx.intToExt), fieldCount)
	if !idx.populateFieldScoringCtxLocked(&fctx, params, totalDocs) {
		return nil
	}

	var expStack [8]queryExpansion
	expandedQueries := expStack[:0]
	if len(queryTerms) > len(expStack) {
		expandedQueries = make([]queryExpansion, 0, len(queryTerms))
	}

	for _, term := range queryTerms {
		allowPrefix := !params.DisablePrefix && term == lastRawTerm
		terms := idx.expandTermLocked(term, allowPrefix, params.Fuzzy, sc)
		if params.MatchAll && len(terms) == 0 {
			return nil
		}
		estDF := 0
		for _, et := range terms {
			if pl, ok := idx.postings[et.term]; ok {
				estDF += len(pl.entries)
			}
		}
		expandedQueries = append(expandedQueries, queryExpansion{
			terms: terms,
			estDF: estDF,
		})
	}

	if params.MatchAll && len(expandedQueries) > 1 {
		idx.searchANDLocked(expandedQueries, &fctx, sc, queryStamp)
	} else {
		idx.searchORLocked(expandedQueries, &fctx, sc, queryStamp)
	}

	if len(sc.touchedDocs) == 0 {
		return nil
	}

	return idx.selectTopKLocked(sc.touchedDocs, sc.docScores, params.Limit)
}

func (idx *InvertedIndex) populateFieldScoringCtxLocked(fctx *fieldScoringCtx, params SearchParams, totalDocs int) bool {
	fieldCount := len(idx.fieldNames)
	fctx.totalDocs = totalDocs

	if len(params.Fields) == 0 {
		for fid := 0; fid < fieldCount; fid++ {
			fctx.allowed[fid] = true
		}
	} else {
		clear(fctx.allowed)
		for _, name := range params.Fields {
			if fid, ok := idx.fieldIDs[name]; ok {
				fctx.allowed[fid] = true
			}
		}
	}

	anyActive := false
	allAllowed := true
	for fid := 0; fid < fieldCount; fid++ {
		if idx.fieldDocCounts[fid] == 0 {
			fctx.allowed[fid] = false
			continue
		}
		if !fctx.allowed[fid] {
			allAllowed = false
			continue
		}

		w := idx.fieldWeights[fid]
		if len(params.FieldWeights) > 0 {
			if override, ok := params.FieldWeights[idx.fieldNames[fid]]; ok {
				if math.IsNaN(override) || math.IsInf(override, 0) || override <= 0 {
					w = 0
				} else {
					w = override
				}
			}
		}
		if w <= 0 {
			fctx.allowed[fid] = false
			allAllowed = false
			continue
		}

		fctx.weights[fid] = w
		fctx.avgFieldLens[fid] = float64(idx.fieldTokens[fid]) / float64(idx.fieldDocCounts[fid])
		anyActive = true
	}

	fctx.allAllowed = allAllowed
	return anyActive
}

func (idx *InvertedIndex) expandTermLocked(term string, allowPrefix bool, mode FuzzyMode, sc *searchScratch) []expandedTerm {
	runeLen := utf8.RuneCountInString(term)
	needPrefix := allowPrefix && runeLen >= minPrefixRunes
	maxDist := maxFuzzyDist(runeLen, mode)

	// Fast path: exact match only avoids touching expansion maps entirely.
	if !needPrefix && maxDist == 0 {
		if _, ok := idx.postings[term]; !ok {
			return nil
		}
		start := len(sc.expandPool)
		sc.expandPool = append(sc.expandPool, expandedTerm{term: term, boost: exactBoost})
		return sc.expandPool[start : start+1]
	}

	clear(sc.expandBest)
	setBoost := func(candidate string, boost float64) {
		if prev, ok := sc.expandBest[candidate]; !ok || boost > prev {
			sc.expandBest[candidate] = boost
		}
	}

	// 1. Exact term match.
	if _, ok := idx.postings[term]; ok {
		setBoost(term, exactBoost)
	}

	// 2. Prefix expansion for search-as-you-type on the final query term.
	if needPrefix {
		for _, m := range idx.trie.PrefixSearch(term, maxPrefixExpansion) {
			if m.Term == term {
				setBoost(m.Term, exactBoost)
			} else {
				setBoost(m.Term, prefixBoost)
			}
		}
	}

	// 3. Fuzzy expansion via BK-Tree within the configured edit-distance bound.
	if maxDist > 0 {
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

	if len(sc.expandBest) == 0 {
		return nil
	}

	start := len(sc.expandPool)
	for t, boost := range sc.expandBest {
		sc.expandPool = append(sc.expandPool, expandedTerm{term: t, boost: boost})
	}
	return sc.expandPool[start:]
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

func (idx *InvertedIndex) scoreFieldsLocked(docID uint32, fieldTFs []storage.FieldTF, fctx *fieldScoringCtx) float64 {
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
	return idx.scorer.Saturate(pseudoTF)
}

func lookupFieldLen(lens []storage.FieldLen, fid uint8) int {
	for _, fl := range lens {
		if fl.FieldID == fid {
			return int(fl.Length)
		}
	}
	return 0
}

// computeDisjunctionMaxLocked computes the highest boost-weighted BM25FNorm
// per matching document across all expansions of a single query token into
// sc.termTouched / sc.termBest without allocating maps.
func (idx *InvertedIndex) computeDisjunctionMaxLocked(expanded []expandedTerm, fctx *fieldScoringCtx, sc *searchScratch) {
	termStamp := sc.nextTermStamp()
	termBest := sc.termBest
	termStamps := sc.termStamps

	for _, exp := range expanded {
		pl, ok := idx.postings[exp.term]
		if !ok {
			continue
		}
		for _, entry := range pl.entries {
			norm := idx.scoreFieldsLocked(entry.docID, entry.fields, fctx)
			if norm <= 0 {
				continue
			}
			weighted := norm * exp.boost
			docID := entry.docID
			if termStamps[docID] != termStamp {
				termStamps[docID] = termStamp
				termBest[docID] = weighted
				sc.termTouched = append(sc.termTouched, docID)
			} else if weighted > termBest[docID] {
				termBest[docID] = weighted
			}
		}
	}
}

func (idx *InvertedIndex) searchORLocked(queries []queryExpansion, fctx *fieldScoringCtx, sc *searchScratch, queryStamp uint32) {
	docScores := sc.docScores
	docStamps := sc.docStamps

	for _, qe := range queries {
		if len(qe.terms) == 0 {
			continue
		}

		// Fast path: single expansion with all active fields allowed avoids the
		// intermediate Disjunction Max buffer because every posting matches.
		if len(qe.terms) == 1 && fctx.allAllowed {
			exp := qe.terms[0]
			pl, ok := idx.postings[exp.term]
			if !ok || len(pl.entries) == 0 {
				continue
			}
			scale := idx.scorer.IDF(len(pl.entries), fctx.totalDocs) * exp.boost
			for _, entry := range pl.entries {
				docID := entry.docID
				score := scale * idx.scoreFieldsLocked(docID, entry.fields, fctx)
				if docStamps[docID] != queryStamp {
					docStamps[docID] = queryStamp
					docScores[docID] = score
					sc.touchedDocs = append(sc.touchedDocs, docID)
				} else {
					docScores[docID] += score
				}
			}
			continue
		}

		idx.computeDisjunctionMaxLocked(qe.terms, fctx, sc)
		if len(sc.termTouched) == 0 {
			continue
		}

		idf := idx.scorer.IDF(len(sc.termTouched), fctx.totalDocs)
		termBest := sc.termBest
		for _, docID := range sc.termTouched {
			score := idf * termBest[docID]
			if docStamps[docID] != queryStamp {
				docStamps[docID] = queryStamp
				docScores[docID] = score
				sc.touchedDocs = append(sc.touchedDocs, docID)
			} else {
				docScores[docID] += score
			}
		}
	}
}

func (idx *InvertedIndex) searchANDLocked(queries []queryExpansion, fctx *fieldScoringCtx, sc *searchScratch, queryStamp uint32) {
	// Insertion-sort query terms by estimated DF ascending to intersect from the smallest set first.
	for i := 1; i < len(queries); i++ {
		cur := queries[i]
		j := i - 1
		for j >= 0 && queries[j].estDF > cur.estDF {
			queries[j+1] = queries[j]
			j--
		}
		queries[j+1] = cur
	}

	docScores := sc.docScores
	docStamps := sc.docStamps
	docCounts := sc.docMatchCounts

	for qi, qe := range queries {
		if len(qe.terms) == 0 {
			sc.touchedDocs = sc.touchedDocs[:0]
			return
		}
		wantPrev := uint32(qi)
		nextCount := wantPrev + 1

		// Fast path: single expansion with all active fields allowed.
		if len(qe.terms) == 1 && fctx.allAllowed {
			exp := qe.terms[0]
			pl, ok := idx.postings[exp.term]
			if !ok || len(pl.entries) == 0 {
				sc.touchedDocs = sc.touchedDocs[:0]
				return
			}
			scale := idx.scorer.IDF(len(pl.entries), fctx.totalDocs) * exp.boost

			if qi == 0 {
				for _, entry := range pl.entries {
					docID := entry.docID
					docStamps[docID] = queryStamp
					docScores[docID] = scale * idx.scoreFieldsLocked(docID, entry.fields, fctx)
					docCounts[docID] = 1
					sc.touchedDocs = append(sc.touchedDocs, docID)
				}
				continue
			}

			// Adaptive intersection: probe surviving candidates when much smaller than the posting list.
			if len(sc.touchedDocs)*4 < len(pl.entries) {
				w := 0
				for _, docID := range sc.touchedDocs {
					pidx, exists := pl.pos[docID]
					if !exists {
						continue
					}
					entry := pl.entries[pidx]
					docScores[docID] += scale * idx.scoreFieldsLocked(docID, entry.fields, fctx)
					docCounts[docID] = nextCount
					sc.touchedDocs[w] = docID
					w++
				}
				sc.touchedDocs = sc.touchedDocs[:w]
				if w == 0 {
					return
				}
				continue
			}

			for _, entry := range pl.entries {
				docID := entry.docID
				if docStamps[docID] != queryStamp || docCounts[docID] != wantPrev {
					continue
				}
				docScores[docID] += scale * idx.scoreFieldsLocked(docID, entry.fields, fctx)
				docCounts[docID] = nextCount
			}
			w := 0
			for _, docID := range sc.touchedDocs {
				if docCounts[docID] == nextCount {
					sc.touchedDocs[w] = docID
					w++
				}
			}
			sc.touchedDocs = sc.touchedDocs[:w]
			if w == 0 {
				return
			}
			continue
		}

		// General path: multiple expansions or field scoping require exact union-DF IDF.
		idx.computeDisjunctionMaxLocked(qe.terms, fctx, sc)
		if len(sc.termTouched) == 0 {
			sc.touchedDocs = sc.touchedDocs[:0]
			return
		}

		idf := idx.scorer.IDF(len(sc.termTouched), fctx.totalDocs)
		termBest := sc.termBest

		if qi == 0 {
			for _, docID := range sc.termTouched {
				docStamps[docID] = queryStamp
				docScores[docID] = idf * termBest[docID]
				docCounts[docID] = 1
				sc.touchedDocs = append(sc.touchedDocs, docID)
			}
			continue
		}

		for _, docID := range sc.termTouched {
			if docStamps[docID] != queryStamp || docCounts[docID] != wantPrev {
				continue
			}
			docScores[docID] += idf * termBest[docID]
			docCounts[docID] = nextCount
		}
		w := 0
		for _, docID := range sc.touchedDocs {
			if docCounts[docID] == nextCount {
				sc.touchedDocs[w] = docID
				w++
			}
		}
		sc.touchedDocs = sc.touchedDocs[:w]
		if w == 0 {
			return
		}
	}
}

// selectTopKLocked selects up to limit highest-scoring documents with
// deterministic tie-breaking (descending score, ascending external ID).
// When 0 < limit < len(touched), it uses an allocation-free binary min-heap
// of size limit in O(M log K) time instead of sorting all M candidates.
func (idx *InvertedIndex) selectTopKLocked(touched []uint32, docScores []float64, limit int) []ScoredDoc {
	n := len(touched)
	if n == 0 {
		return nil
	}

	if limit <= 0 || limit >= n {
		results := make([]ScoredDoc, n)
		for i, docID := range touched {
			results[i] = ScoredDoc{
				ID:    idx.intToExt[docID],
				Score: docScores[docID],
			}
		}
		sort.Slice(results, func(i, j int) bool {
			if results[i].Score == results[j].Score {
				return results[i].ID < results[j].ID
			}
			return results[i].Score > results[j].Score
		})
		return results
	}

	h := make([]ScoredDoc, 0, limit)
	for _, docID := range touched {
		score := docScores[docID]
		if len(h) < limit {
			h = append(h, ScoredDoc{
				ID:    idx.intToExt[docID],
				Score: score,
			})
			siftUpMin(h, len(h)-1)
			continue
		}

		// Fast-path rejection skips external ID lookup when score is strictly worse than heap root.
		if score < h[0].Score {
			continue
		}
		extID := idx.intToExt[docID]
		if score == h[0].Score && extID >= h[0].ID {
			continue
		}
		h[0] = ScoredDoc{
			ID:    extID,
			Score: score,
		}
		siftDownMin(h, 0, limit)
	}

	// Extract in-place from worst to best so h[0] holds the top-ranked result.
	for end := len(h) - 1; end > 0; end-- {
		h[0], h[end] = h[end], h[0]
		siftDownMin(h, 0, end)
	}

	return h
}

// isWorseHit reports whether a ranks strictly lower than b under the
// deterministic result order (higher Score wins; ties break by smaller ID).
func isWorseHit(a, b ScoredDoc) bool {
	if a.Score == b.Score {
		return a.ID > b.ID
	}
	return a.Score < b.Score
}

func siftUpMin(h []ScoredDoc, i int) {
	for i > 0 {
		parent := (i - 1) / 2
		if !isWorseHit(h[i], h[parent]) {
			break
		}
		h[i], h[parent] = h[parent], h[i]
		i = parent
	}
}

func siftDownMin(h []ScoredDoc, i, n int) {
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		worst := left
		if right := left + 1; right < n && isWorseHit(h[right], h[left]) {
			worst = right
		}
		if !isWorseHit(h[worst], h[i]) {
			break
		}
		h[i], h[worst] = h[worst], h[i]
		i = worst
	}
}
