// Package rank implements relevance scoring functions for full-text search,
// including single-field Okapi BM25 and multi-field BM25F.
package rank

import "math"

const (
	// DefaultK1 controls term-frequency saturation in Okapi BM25 and BM25F.
	DefaultK1 = 1.2
	// DefaultB controls document-length and field-length normalization.
	DefaultB = 0.75
)

// BM25 is a stateless scorer implementing Okapi BM25 and BM25F with
// Lucene-style non-negative IDF smoothing.
type BM25 struct {
	K1 float64
	B  float64
}

// FieldTermInput holds per-field term statistics for a single document when
// computing BM25F weighted pseudo-term-frequency.
type FieldTermInput struct {
	TF        int
	Weight    float64
	DocLen    int
	AvgDocLen float64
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
// normalization factor of single-field BM25, without the IDF multiplier.
func (m BM25) TFNorm(tf, docLen int, avgDocLen float64) float64 {
	if tf <= 0 || avgDocLen <= 0 {
		return 0
	}
	tfF := float64(tf)
	normLen := float64(docLen) / avgDocLen
	return (tfF * (m.K1 + 1.0)) / (tfF + m.K1*(1.0-m.B+m.B*normLen))
}

// TermScore returns the single-field BM25 contribution of a query term for a document.
func (m BM25) TermScore(tf, df, docLen, totalDocs int, avgDocLen float64) float64 {
	if tf <= 0 || df <= 0 || totalDocs <= 0 || avgDocLen <= 0 {
		return 0
	}
	return m.IDF(df, totalDocs) * m.TFNorm(tf, docLen, avgDocLen)
}

// WeightedTF computes the length-normalized, weight-scaled contribution of a
// single field toward a document's BM25F pseudo-term-frequency.
// Non-positive TF, Weight, AvgDocLen, or negative DocLen yield zero.
func (m BM25) WeightedTF(in FieldTermInput) float64 {
	if in.TF <= 0 || in.Weight <= 0 || in.AvgDocLen <= 0 || in.DocLen < 0 {
		return 0
	}
	normLen := float64(in.DocLen) / in.AvgDocLen
	denom := 1.0 - m.B + m.B*normLen
	if denom <= 0 {
		return 0
	}
	return in.Weight * (float64(in.TF) / denom)
}

// Saturate applies BM25 k1 saturation to a pseudo-term-frequency value
// accumulated across one or more fields via WeightedTF.
func (m BM25) Saturate(pseudoTF float64) float64 {
	if pseudoTF <= 0 {
		return 0
	}
	return (pseudoTF * (m.K1 + 1.0)) / (pseudoTF + m.K1)
}

// BM25FNorm computes the saturated BM25F factor (without IDF) across a
// document's matching fields. For a single field with Weight 1.0, the result
// equals TFNorm up to floating-point rounding.
func (m BM25) BM25FNorm(fields []FieldTermInput) float64 {
	var pseudoTF float64
	for _, f := range fields {
		pseudoTF += m.WeightedTF(f)
	}
	return m.Saturate(pseudoTF)
}

// FieldTermScore returns the full BM25F contribution (IDF * BM25FNorm) for a
// single query term across the matching fields of a document.
func (m BM25) FieldTermScore(fields []FieldTermInput, df, totalDocs int) float64 {
	if df <= 0 || totalDocs <= 0 || len(fields) == 0 {
		return 0
	}
	norm := m.BM25FNorm(fields)
	if norm <= 0 {
		return 0
	}
	return m.IDF(df, totalDocs) * norm
}
