// Package rank implements relevance scoring functions for full-text search.
package rank

import "math"

const (
	// DefaultK1 controls term-frequency saturation in Okapi BM25.
	DefaultK1 = 1.2
	// DefaultB controls document-length normalization in Okapi BM25.
	DefaultB = 0.75
)

// BM25 is a stateless scorer implementing Okapi BM25 with Lucene-style
// non-negative IDF smoothing.
type BM25 struct {
	K1 float64
	B  float64
}

// NewBM25 creates a BM25 scorer, falling back to DefaultK1 and DefaultB when
// the supplied parameters are out of valid range.
func NewBM25(k1, b float64) BM25 {
	if k1 <= 0 {
		k1 = DefaultK1
	}
	if b < 0 || b > 1 {
		b = DefaultB
	}
	return BM25{K1: k1, B: b}
}

// IDF computes the inverse document frequency for a term appearing in docFreq
// documents out of totalDocs. Adding 1 inside the logarithm keeps scores
// strictly positive even on very small corpora.
func (m BM25) IDF(docFreq, totalDocs int) float64 {
	if docFreq <= 0 || totalDocs <= 0 {
		return 0
	}
	n := float64(totalDocs)
	df := float64(docFreq)
	return math.Log(1.0 + (n-df+0.5)/(df+0.5))
}

// TFNorm returns the term-frequency saturation and document-length
// normalization factor of BM25, without the IDF multiplier.
func (m BM25) TFNorm(tf, docLen int, avgDocLen float64) float64 {
	if tf <= 0 || avgDocLen <= 0 {
		return 0
	}
	tfF := float64(tf)
	normLen := float64(docLen) / avgDocLen
	return (tfF * (m.K1 + 1.0)) / (tfF + m.K1*(1.0-m.B+m.B*normLen))
}

// TermScore returns the BM25 contribution of a single query term for a document.
func (m BM25) TermScore(tf, df, docLen, totalDocs int, avgDocLen float64) float64 {
	if tf <= 0 || df <= 0 || totalDocs <= 0 || avgDocLen <= 0 {
		return 0
	}
	return m.IDF(df, totalDocs) * m.TFNorm(tf, docLen, avgDocLen)
}
