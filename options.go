package matn

import (
	"math"

	"github.com/rexagamer/matn/internal/rank"
)

type config struct {
	k1               float64
	b                float64
	disableStopwords bool
	fieldWeights     map[string]float64
}

func defaultConfig() config {
	return config{
		k1:               rank.DefaultK1,
		b:                rank.DefaultB,
		disableStopwords: false,
	}
}

// Option configures an Index during construction via New or Open.
type Option func(*config)

// WithBM25 overrides the BM25/BM25F scoring parameters k1 (term-frequency
// saturation) and b (document/field-length normalization).
func WithBM25(k1, b float64) Option {
	return func(c *config) {
		c.k1 = k1
		c.b = b
	}
}

// WithoutStopwords disables built-in Persian and English stop-word filtering.
func WithoutStopwords() Option {
	return func(c *config) {
		c.disableStopwords = true
	}
}

// WithFieldWeights sets default BM25F scoring weights per field name
// (for example, title=3.0, category=2.5, description=1.0).
// Fields not specified default to weight 1.0; empty names or non-positive
// weights are ignored.
func WithFieldWeights(weights map[string]float64) Option {
	// Copy valid weights eagerly so caller mutations after New cannot race.
	copied := make(map[string]float64, len(weights))
	for name, w := range weights {
		if name == "" || math.IsNaN(w) || math.IsInf(w, 0) || w <= 0 {
			continue
		}
		copied[name] = w
	}

	return func(c *config) {
		if len(copied) == 0 {
			return
		}
		if c.fieldWeights == nil {
			c.fieldWeights = make(map[string]float64, len(copied))
		}
		for name, w := range copied {
			c.fieldWeights[name] = w
		}
	}
}
