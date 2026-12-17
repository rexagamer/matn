// Package matn provides a zero-dependency, concurrency-safe embedded full-text
// search engine with native Persian and English normalization, BM25 ranking,
// fuzzy typo tolerance, and prefix autocomplete.
package matn

import (
	"github.com/rexagamer/matn/internal/analysis"
	"github.com/rexagamer/matn/internal/index"
	"github.com/rexagamer/matn/internal/rank"
)

const (
	defaultSearchLimit  = 10
	defaultSuggestLimit = 5
)

// ErrEmptyID is returned when attempting to index a document with an empty ID.
var ErrEmptyID = index.ErrEmptyID

// Index is an embedded full-text search engine with native Persian and English
// support. All exported methods are safe for concurrent use by multiple goroutines.
type Index struct {
	core *index.InvertedIndex
}

// New creates a new zero-config Index configured with optional functional Options.
func New(opts ...Option) *Index {
	cfg := defaultConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	analyzer := analysis.NewDefaultAnalyzer(!cfg.disableStopwords)
	scorer := rank.NewBM25(cfg.k1, cfg.b)

	return &Index{
		core: index.NewInvertedIndex(analyzer, scorer),
	}
}

// Add indexes a document by ID. If a document with the same ID already exists,
// it is replaced atomically (upsert semantics).
func (idx *Index) Add(id, text string) error {
	return idx.core.Upsert(id, text)
}

// AddBatch indexes a slice of documents sequentially, stopping at the first error.
func (idx *Index) AddBatch(docs []Document) error {
	for _, doc := range docs {
		if err := idx.core.Upsert(doc.ID, doc.Text); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes the document with the given ID from the index and reports
// whether it existed.
func (idx *Index) Delete(id string) bool {
	return idx.core.Delete(id)
}

// Count returns the total number of documents currently stored in the index.
func (idx *Index) Count() int {
	return idx.core.Count()
}

// Suggest returns up to limit indexed terms matching the prefix of the final
// analyzed token in prefix, ordered by document frequency for autocomplete UIs.
// A zero or negative limit defaults to 5.
func (idx *Index) Suggest(prefix string, limit int) []string {
	if limit <= 0 {
		limit = defaultSuggestLimit
	}
	return idx.core.Suggest(prefix, limit)
}

// Search queries the index and returns matching documents sorted by descending
// relevance score. Passing nil for opts uses default zero-config settings
// (OR mode, FuzzyAuto, last-term prefix expansion enabled, limit 10).
func (idx *Index) Search(query string, opts *SearchOptions) []Hit {
	params := index.SearchParams{
		Limit: defaultSearchLimit,
		Fuzzy: index.FuzzyAuto,
	}

	if opts != nil {
		if opts.Limit > 0 {
			params.Limit = opts.Limit
		}
		params.MatchAll = opts.MatchAll
		params.Fuzzy = toInternalFuzzyMode(opts.Fuzzy)
		params.DisablePrefix = opts.DisablePrefix
	}

	scored := idx.core.Search(query, params)
	if len(scored) == 0 {
		return nil
	}

	hits := make([]Hit, len(scored))
	for i, s := range scored {
		hits[i] = Hit{
			ID:    s.ID,
			Score: s.Score,
		}
	}
	return hits
}

func toInternalFuzzyMode(mode FuzzyMode) index.FuzzyMode {
	switch mode {
	case FuzzyOff:
		return index.FuzzyOff
	case FuzzyMax1:
		return index.FuzzyMax1
	case FuzzyMax2:
		return index.FuzzyMax2
	default:
		return index.FuzzyAuto
	}
}
