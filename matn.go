// Package matn provides a zero-dependency, concurrency-safe embedded full-text
// search engine with native Persian and English normalization, multi-field
// BM25F ranking, fuzzy typo tolerance, prefix autocomplete, and binary .idx v2
// persistence.
package matn

import (
	"errors"
	"io"
	"os"

	"github.com/rexagamer/matn/internal/analysis"
	"github.com/rexagamer/matn/internal/index"
	"github.com/rexagamer/matn/internal/rank"
	"github.com/rexagamer/matn/internal/storage"
)

const (
	defaultSearchLimit  = 10
	defaultSuggestLimit = 5
)

var (
	// ErrEmptyID is returned when attempting to index a document with an empty ID.
	ErrEmptyID = index.ErrEmptyID

	// ErrEmptyFieldName is returned when a multi-field document contains an empty field name.
	ErrEmptyFieldName = index.ErrEmptyFieldName

	// ErrTooManyFields is returned when registering a field exceeds the 256-field limit.
	ErrTooManyFields = index.ErrTooManyFields

	// ErrInvalidFormat indicates the input does not begin with the MATN magic header.
	ErrInvalidFormat = storage.ErrInvalidFormat

	// ErrUnsupportedVersion indicates the .idx file was written by an unsupported format version.
	ErrUnsupportedVersion = storage.ErrUnsupportedVersion

	// ErrCorruptIndex indicates checksum verification failed or payload bounds were violated.
	ErrCorruptIndex = storage.ErrCorruptData

	// ErrNoPath is returned by Index.Save when no file path is bound to the index.
	ErrNoPath = errors.New("matn: no file path bound to index; use SaveTo or Open")
)

// Compile-time verification that *Index implements io.WriterTo.
var _ io.WriterTo = (*Index)(nil)

// Index is an embedded full-text search engine with native Persian and English
// support. All exported methods are safe for concurrent use by multiple goroutines.
type Index struct {
	core             *index.InvertedIndex
	path             string
	disableStopwords bool
}

// New creates a new zero-config in-memory Index configured with optional Options.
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
		core:             index.NewInvertedIndex(analyzer, scorer, cfg.fieldWeights),
		disableStopwords: cfg.disableStopwords,
	}
}

// Open loads an existing binary v2 .idx file from path. If the file does not
// exist, Open returns a new empty Index bound to path (SQLite-style semantics)
// configured with opts so callers can index documents and call Save immediately.
//
// When opening an existing file, the BM25 parameters, stop-word flag, and field
// weights stored in the file are restored automatically for full consistency.
func Open(path string, opts ...Option) (*Index, error) {
	if path == "" {
		return nil, ErrNoPath
	}

	snap, err := storage.LoadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		idx := New(opts...)
		idx.path = path
		return idx, nil
	}
	if err != nil {
		return nil, err
	}

	idx, err := indexFromSnapshot(snap)
	if err != nil {
		return nil, err
	}
	idx.path = path
	return idx, nil
}

// ReadFrom decodes and verifies a binary v2 .idx stream produced by WriteTo or
// SaveTo, restoring all settings, field weights, postings, and dictionaries.
func ReadFrom(r io.Reader) (*Index, error) {
	snap, err := storage.Read(r)
	if err != nil {
		return nil, err
	}
	return indexFromSnapshot(snap)
}

func indexFromSnapshot(snap *storage.Snapshot) (*Index, error) {
	analyzer := analysis.NewDefaultAnalyzer(!snap.DisableStopwords)
	core, err := index.LoadSnapshot(snap, analyzer)
	if err != nil {
		return nil, err
	}
	return &Index{
		core:             core,
		disableStopwords: snap.DisableStopwords,
	}, nil
}

// Save atomically persists the index to the file path bound via Open.
// It returns ErrNoPath if the index was constructed with New or ReadFrom.
func (idx *Index) Save() error {
	if idx.path == "" {
		return ErrNoPath
	}
	return idx.SaveTo(idx.path)
}

// SaveTo atomically persists the index to path using a temporary file,
// fsync, and atomic rename. Safe to call concurrently with Search and Suggest.
func (idx *Index) SaveTo(path string) error {
	if path == "" {
		return ErrNoPath
	}
	snap := idx.core.ExportSnapshot(idx.disableStopwords)
	return storage.SaveFile(path, snap)
}

// WriteTo encodes the compressed binary v2 .idx representation to w,
// implementing io.WriterTo. Safe to call concurrently with Search and Suggest.
func (idx *Index) WriteTo(w io.Writer) (int64, error) {
	snap := idx.core.ExportSnapshot(idx.disableStopwords)
	return storage.Write(w, snap)
}

// Add indexes a single-field document by ID. If a document with the same ID
// already exists, it is replaced atomically (upsert semantics).
func (idx *Index) Add(id, text string) error {
	return idx.core.Upsert(id, text)
}

// AddBatch indexes a slice of single-field documents sequentially, stopping at
// the first error.
func (idx *Index) AddBatch(docs []Document) error {
	for _, doc := range docs {
		if err := idx.core.Upsert(doc.ID, doc.Text); err != nil {
			return err
		}
	}
	return nil
}

// AddFields indexes a multi-field document by ID. If a document with the same
// ID already exists, it is replaced atomically (upsert semantics).
func (idx *Index) AddFields(id string, fields map[string]string) error {
	return idx.core.UpsertFields(id, fields)
}

// AddFieldsBatch indexes a slice of multi-field documents sequentially,
// stopping at the first error.
func (idx *Index) AddFieldsBatch(docs []FieldDocument) error {
	for _, doc := range docs {
		if err := idx.core.UpsertFields(doc.ID, doc.Fields); err != nil {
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

// FieldWeights returns a copy of all registered field names and their default
// BM25F weights.
func (idx *Index) FieldWeights() map[string]float64 {
	return idx.core.FieldWeights()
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
// BM25/BM25F relevance score. Passing nil for opts uses default zero-config
// settings (OR mode, FuzzyAuto, last-term prefix expansion enabled, limit 10).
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
		params.Fields = opts.Fields
		params.FieldWeights = opts.FieldWeights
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
