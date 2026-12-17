// Package analysis implements bilingual Persian and English text normalization,
// tokenization, and stop-word filtering for indexing and query processing.
package analysis

// Analyzer defines the text-processing pipeline applied identically to both
// indexed documents and incoming search queries.
type Analyzer interface {
	Analyze(text string) []string
}

// DefaultAnalyzer is the built-in bilingual (Persian + English) analyzer.
type DefaultAnalyzer struct {
	stopwords map[string]struct{}
}

// NewDefaultAnalyzer returns a DefaultAnalyzer with optional stop-word filtering.
func NewDefaultAnalyzer(useStopwords bool) *DefaultAnalyzer {
	var sw map[string]struct{}
	if useStopwords {
		sw = DefaultStopwords()
	}
	return &DefaultAnalyzer{stopwords: sw}
}

// Analyze normalizes, tokenizes, and optionally removes stop words from text.
func (a *DefaultAnalyzer) Analyze(text string) []string {
	normalized := Normalize(text)
	rawTokens := Tokenize(normalized)
	if len(rawTokens) == 0 {
		return nil
	}

	if len(a.stopwords) == 0 {
		return rawTokens
	}

	filtered := make([]string, 0, len(rawTokens))
	for _, tok := range rawTokens {
		if _, isStop := a.stopwords[tok]; isStop {
			continue
		}
		filtered = append(filtered, tok)
	}
	return filtered
}
