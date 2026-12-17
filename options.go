package matn

import "github.com/rexagamer/matn/internal/rank"

type config struct {
	k1               float64
	b                float64
	disableStopwords bool
}

func defaultConfig() config {
	return config{
		k1:               rank.DefaultK1,
		b:                rank.DefaultB,
		disableStopwords: false,
	}
}

// Option configures an Index during construction via New.
type Option func(*config)

// WithBM25 overrides the BM25 scoring parameters k1 (term-frequency saturation)
// and b (document-length normalization).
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
