# matn

[![CI](https://github.com/rexagamer/matn/actions/workflows/ci.yml/badge.svg)](https://github.com/rexagamer/matn/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/rexagamer/matn.svg)](https://pkg.go.dev/github.com/rexagamer/matn)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**`matn`** is a zero-dependency, concurrency-safe, embedded full-text search engine for Go with native **Persian** and **English** support.

Think of it as *SQLite for full-text search* when you want fast, typo-tolerant Persian/English search inside your application without deploying and operating an external search cluster.

---

## Features

- **Zero External Dependencies:** Built strictly on the Go standard library (`go.mod` has no third-party requirements).
- **Zero-Config Defaults:** Bilingual normalization, stop-word filtering, adaptive typo tolerance, prefix search, and BM25 ranking work out of the box.
- **Native Persian + English Analysis:** Handles Arabic letter variants (`ي`, `ك`, `ة`, `أ`, `إ`, `آ`), Persian/Arabic numerals (`۰-۹`, `٠-٩`), diacritics, kashida, ZWNJ (`\u200c`), and Persian/Latin-digit script boundaries.
- **Typo Tolerance (Fuzzy Search):** Rune-aware Levenshtein distance backed by a metric **BK-Tree** with adaptive edit-distance thresholds (`FuzzyAuto`).
- **Search-as-You-Type & Autocomplete:** Rune **Trie** with document-frequency ranking for last-term prefix matching and `Suggest(prefix, limit)`.
- **Accurate Relevance Scoring:** Okapi **BM25** with non-negative IDF smoothing, **Disjunction Max** scoring, and union-DF IDF to prevent rare typos from outranking exact matches.
- **Concurrency-Safe:** Safe for concurrent reads and serialized writes via `sync.RWMutex`, with text analysis performed outside the lock.

---

## Installation

```bash
go get [github.com/rexagamer/matn](https://github.com/rexagamer/matn)
```

---

## Quick Start

```go
package main

import (
	"fmt"
	"log"

	"[github.com/rexagamer/matn](https://github.com/rexagamer/matn)"
)

func main() {
	idx := matn.New()

	products := map[string]string{
		"101": "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت",
		"102": "گوشی موبایل اپل آیفون ۱۵ پرومکس حافظه ۵۱۲ گیگ",
		"103": "قاب سیلیکونی گوشی‌های سامسونگ",
		"104": "لپ‌تاپ اپل مک‌بوک ایر M3 مناسب برنامه‌نویسی",
	}

	for id, title := range products {
		if err := idx.Add(id, title); err != nil {
			log.Fatal(err)
		}
	}

	// Handles Arabic letters ("ي"), typos ("سامسنگ"), and ranks by BM25.
	hits := idx.Search("گوشي سامسنگ", nil)
	for _, h := range hits {
		fmt.Printf("[%s] score=%.3f -> %s\n", h.ID, h.Score, products[h.ID])
	}

	// Search-as-you-type prefix matching with strict AND semantics.
	prefixHits := idx.Search("گوشی سامس", &matn.SearchOptions{
		Limit:    5,
		MatchAll: true,
	})
	fmt.Println("Prefix AND hits:", prefixHits)

	// Frequency-ordered autocomplete suggestions.
	fmt.Println("Suggestions:", idx.Suggest("سا", 5)) // ["سامسونگ"]
}
```

Run the included e-commerce catalog demo directly:

```bash
go run ./examples/shop
```

---

## How Persian Normalization Works

Both indexed documents and search queries pass through the exact same bilingual pipeline:

| Challenge | Raw Input | Analyzed Tokens |
|---|---|---|
| Arabic letter variants | `گوشي سامسونگ كره‌اي` | `["گوشی", "سامسونگ", "کره"]` |
| Alef / Hamza / Teh Marbuta | `آیفون مدرسه مؤمن` | `["ایفون", "مدرسه", "مومن"]` |
| Persian & Arabic digits | `مدل ۱۵ و ١٦` | `["مدل", "15", "16"]` |
| Diacritics & Kashida | `ســــلامِ عَلَیکُم` | `["سلام", "علیکم"]` |
| ZWNJ vs Space | `گوشی‌های موبایل` / `گوشی های موبایل` | `["گوشی", "موبایل"]` |
| Attached Persian + Digits | `ایفون15` | `["ایفون", "15"]` |

---

## Configuration & API Overview

### Index Options (`matn.New`)

```go
idx := matn.New(
	matn.WithBM25(1.5, 0.75), // Override k1 (default 1.2) and b (default 0.75)
	matn.WithoutStopwords(),  // Disable built-in Persian/English stop-word filtering
)
```

### Core Methods

- `idx.Add(id, text string) error` — Indexes or atomically updates a document (upsert).
- `idx.AddBatch(docs []matn.Document) error` — Indexes a batch of documents sequentially.
- `idx.Delete(id string) bool` — Removes a document and prunes orphaned dictionary entries.
- `idx.Count() int` — Returns the current number of indexed documents.
- `idx.Search(query string, opts *matn.SearchOptions) []matn.Hit` — Executes a query and returns ranked hits.
- `idx.Suggest(prefix string, limit int) []string` — Returns top frequency-ranked autocomplete terms.

### `SearchOptions` & `FuzzyMode`

| Field | Default | Description |
|---|---|---|
| `Limit` | `10` | Maximum number of returned hits |
| `MatchAll` | `false` | `false` = OR semantics, `true` = strict AND semantics |
| `Fuzzy` | `FuzzyAuto` | `FuzzyAuto` (0 edits for 1–3 runes, 1 for 4–6, 2 for 7+), `FuzzyOff`, `FuzzyMax1`, `FuzzyMax2` |
| `DisablePrefix` | `false` | Disables automatic prefix expansion on the final query term |

---

## Architecture

Public API lives in the root `matn` package while internal structures remain encapsulated under `internal/`:

```text
matn/
├── matn.go, options.go, types.go   # Minimal public API
├── internal/
│   ├── analysis/                   # Bilingual normalizer, script-aware tokenizer, stop words
│   ├── dict/                       # Rune-based Levenshtein, metric BK-Tree, pruned Rune Trie
│   ├── rank/                       # Stateless Okapi BM25 scorer (IDF + TFNorm)
│   └── index/                      # Concurrency-safe InvertedIndex with Disjunction Max scoring
└── examples/shop/                  # Runnable e-commerce demo
```

---

## Testing & Benchmarks

Run the full test suite with the race detector enabled:

```bash
go vet ./...
go test -count=1 -v -race ./...
```

Run the included 10,000-document and Levenshtein benchmarks on your machine:

```bash
go test -bench=. -benchmem ./...
```

---

## Roadmap

- [x] **Phase 1:** In-memory inverted index, bilingual Persian/English analyzer, BM25 ranking, upsert/delete, concurrency safety
- [x] **Phase 2:** Rune-aware fuzzy search (`BK-Tree`), search-as-you-type prefix matching, and `Suggest` autocomplete (`Trie`)
- [ ] **Performance Pass:** Top-K min-heap selection and allocation reduction (`allocs/op`)
- [ ] **Phase 3:** Zero-CGO binary `.idx` persistence with Delta + Varint posting compression (`matn.Open` / `Save`)
- [ ] **Phase 4:** Multi-field weighted search, phrase queries & snippet highlighting, single-binary HTTP server (`matn serve`), and SQLite importer (`matn import`)

---

## License

MIT License — see [LICENSE](LICENSE) for details.