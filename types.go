package matn

// Document represents a single record passed to Index.AddBatch.
type Document struct {
	ID   string
	Text string
}

// Hit represents a search result paired with its BM25 relevance score.
type Hit struct {
	ID    string
	Score float64
}

// SearchOptions configures query execution on an Index.
type SearchOptions struct {
	// Limit caps the maximum number of returned hits.
	// A zero or negative value defaults to 10.
	Limit int

	// MatchAll requires every analyzed query term to appear in a matching
	// document (AND semantics) when true. By default (false), documents
	// matching any term are returned and ranked by BM25 (OR semantics).
	MatchAll bool
}
