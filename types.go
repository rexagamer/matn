package matn

// FuzzyMode controls typo tolerance during query evaluation.
type FuzzyMode uint8

const (
	// FuzzyAuto applies length-based edit distance limits:
	// 0 for 1-3 runes, 1 for 4-6 runes, and 2 for 7+ runes.
	FuzzyAuto FuzzyMode = iota

	// FuzzyOff disables fuzzy matching and evaluates exact terms only.
	FuzzyOff

	// FuzzyMax1 allows at most 1 edit distance for terms of length 3+ runes.
	FuzzyMax1

	// FuzzyMax2 allows at most 2 edit distances for terms of length 4+ runes.
	FuzzyMax2
)

// Document represents a single-field record passed to Index.AddBatch.
type Document struct {
	ID   string
	Text string
}

// FieldDocument represents a multi-field record passed to Index.AddFieldsBatch.
type FieldDocument struct {
	ID     string
	Fields map[string]string
}

// Hit represents a search result paired with its BM25/BM25F relevance score.
type Hit struct {
	ID    string
	Score float64
}

// SearchOptions configures query execution on an Index.
type SearchOptions struct {
	// Limit caps the maximum number of returned hits.
	// A zero or negative value defaults to 10.
	Limit int

	// MatchAll requires every analyzed query term (or one of its fuzzy/prefix
	// expansions) to appear in a matching document (AND semantics) when true.
	// By default (false), documents matching any term are ranked via OR semantics.
	MatchAll bool

	// Fuzzy configures typo tolerance. The zero value is FuzzyAuto.
	Fuzzy FuzzyMode

	// DisablePrefix turns off automatic prefix expansion on the final analyzed
	// query term (search-as-you-type behavior).
	DisablePrefix bool

	// Fields restricts matching and scoring to the listed field names when non-empty.
	Fields []string

	// FieldWeights overrides default field weights for this query only without
	// modifying the index schema or requiring re-indexing.
	FieldWeights map[string]float64
}
