# matn

<p align="center">
  <h1 align="center">matn</h1>
  <p align="center">
    <strong>A fast, zero-dependency Persian & English full-text search engine for Go.</strong>
    <br>
    Embedded. Concurrency-safe. Developer-friendly.
  </p>
</p>

<p align="center">
  <a href="https://github.com/rexagamer/matn/releases">
    <img src="https://img.shields.io/github/v/release/rexagamer/matn?style=flat-square&color=blue" alt="Latest Release">
  </a>
  <a href="https://pkg.go.dev/github.com/rexagamer/matn">
    <img src="https://pkg.go.dev/badge/github.com/rexagamer/matn.svg" alt="Go Reference">
  </a>
  <a href="LICENSE">
    <img src="https://img.shields.io/github/license/rexagamer/matn?style=flat-square" alt="License">
  </a>
  <a href="https://github.com/rexagamer/matn/actions">
    <img src="https://img.shields.io/github/actions/workflow/status/rexagamer/matn/ci.yml?style=flat-square&label=CI" alt="CI">
  </a>
  <a href="https://github.com/rexagamer/matn/stargazers">
    <img src="https://img.shields.io/github/stars/rexagamer/matn?style=flat-square" alt="GitHub Stars">
  </a>
  <a href="https://go.dev">
    <img src="https://img.shields.io/badge/Go-1.22%2B-00ADD8?style=flat-square&logo=go" alt="Go Version">
  </a>
</p>

<p align="center">
  <a href="#overview">Overview</a> ·
  <a href="#features">Features</a> ·
  <a href="#installation">Installation</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#cli">CLI</a> ·
  <a href="#http-api">HTTP API</a> ·
  <a href="#benchmarks">Benchmarks</a> ·
  <a href="#architecture">Architecture</a>
</p>

---

## Overview

**matn** is an embedded full-text search engine written in Go, designed for applications that need fast and reliable search without depending on external search services.

Built with native Persian and English text analysis, it provides a complete search pipeline — from text normalization and tokenization to indexing, fuzzy matching, ranking, and persistent storage.

Unlike distributed search platforms, matn runs directly inside your Go application or as a standalone binary. It requires no external database, search server, or third-party Go dependencies.

### Why matn?

- **No external dependencies:** Built entirely with the Go standard library.
- **Persian-first search:** Handles common Persian and Arabic character differences and Unicode normalization.
- **Embedded architecture:** Search directly from your Go application.
- **Relevance-based ranking:** BM25 and multi-field BM25F scoring.
- **Typo tolerance:** Fuzzy matching for imperfect queries.
- **Persistent indexes:** Save and restore indexes using a compact binary format.
- **Production-oriented design:** Concurrency-safe operations and crash-safe persistence.
- **Multiple interfaces:** Go library, command-line interface, and HTTP JSON API.

## Features

### 1. Persian & English Text Analysis

A dedicated text-processing pipeline prepares documents and queries for consistent indexing and searching.

- Arabic-to-Persian character normalization:
  - `ي` and `ى` → `ی`
  - `ك` → `ک`
  - `ة` → `ه`
  - `ؤ` → `و`
  - `إ`, `أ`, and `آ` → `ا`
- Persian and Arabic digit normalization to Latin digits.
- Zero-width non-joiner (ZWNJ) handling.
- Diacritic and kashida removal.
- Tokenization with rune-aware processing.
- Optional Persian and English stop-word filtering.

### 2. Advanced Search

- **Exact matching:** Efficient inverted-index lookup.
- **Fuzzy matching:** Typo-tolerant search using Levenshtein distance.
- **Prefix matching:** Expand incomplete query terms.
- **Phrase search:** Support for positional term matching.
- **Boolean search:** AND and OR matching modes.
- **Field-scoped search:** Restrict queries to selected fields.
- **Autocomplete:** Prefix-based suggestions ranked by document frequency.

### 3. BM25 & BM25F Ranking

matn uses relevance scoring to return more useful results instead of relying on simple keyword frequency.

- BM25-based relevance scoring.
- Multi-field BM25F ranking.
- Configurable field weights.
- Configurable ranking parameters.
- Query expansion support.
- Top-K result selection using a min-heap.

### 4. Fuzzy Matching & Data Structures

- Rune-safe Levenshtein distance.
- BK-Tree for efficient fuzzy candidate discovery.
- Trie-based prefix lookup.
- Configurable fuzzy search modes.
- Lazy deletion support in the BK-Tree.

### 5. Binary Persistence

Indexes can be saved to disk and restored without rebuilding the entire search index.

- Versioned binary `.idx` format.
- Delta and Varint posting-list compression.
- Field schema metadata.
- CRC32 IEEE checksum verification.
- Atomic file replacement.
- Temporary-file writes, `fsync`, and `rename` for safer persistence.

### 6. HTTP JSON API

Run matn as a standalone search service using the built-in HTTP server.

- Standard-library `net/http` implementation.
- JSON request and response handling.
- Search and autocomplete endpoints.
- Document insertion, batch updates, and deletion.
- Optional API-key protection for write operations.
- CORS support.
- Dirty-tracked automatic saving.

### 7. Standalone CLI

The `matn` command provides tools for managing indexes without writing additional Go code.

- Import from SQLite databases (read-only).
- Import from CSV files.
- Import from JSONL files.
- Search and autocomplete.
- Inspect index metadata.
- Start the HTTP server.
- Build a standalone executable with `CGO_ENABLED=0`.

## Installation

### Requirements

- Go 1.22 or newer.
- No third-party Go dependencies.

### Install the Go Library

```bash
go get github.com/rexagamer/matn@v1.0.1
```

### Install the CLI

```bash
go install github.com/rexagamer/matn/cmd/matn@v1.0.1
```

### Download Prebuilt Binaries

Prebuilt binaries for supported operating systems and architectures are available on the [GitHub Releases](https://github.com/rexagamer/matn/releases) page.

## Quick Start

The following example demonstrates how to create an index, add documents, save it, and perform a search.

```go
package main

import (
	"fmt"
	"log"

	"github.com/rexagamer/matn"
)

func main() {
	// Open or create an index.
	idx, err := matn.Open("shop.idx", matn.WithFieldWeights(map[string]float64{
		"title":       3.0,
		"category":    2.5,
		"description": 1.0,
	}))
	if err != nil {
		log.Fatal(err)
	}

	// Add documents with multiple fields.
	_ = idx.AddFields("101", map[string]string{
		"title":       "گوشی موبایل سامسونگ گلکسی S24 اولترا",
		"category":    "گوشی موبایل",
		"description": "پرچمدار سامسونگ با نمایشگر امولد",
	})

	_ = idx.AddFields("102", map[string]string{
		"title":       "قاب سیلیکونی سامسونگ گلکسی S24",
		"category":    "لوازم جانبی موبایل",
		"description": "محافظ ضد ضربه مناسب گوشی سامسونگ",
	})

	// Persist the index.
	if err := idx.Save(); err != nil {
		log.Fatal(err)
	}

	// Search with typo tolerance.
	hits := idx.Search("گوشي سامسنگ", &matn.SearchOptions{
		Limit: 5,
	})

	for _, hit := range hits {
		fmt.Printf("ID: %s | Score: %.4f\n", hit.ID, hit.Score)
	}

	// Get autocomplete suggestions.
	fmt.Println("Suggestions:", idx.Suggest("سا", 5))
}
```

For a complete working example, see [`examples/shop`](examples/shop).

## CLI

The CLI provides commands for importing data, searching indexes, inspecting metadata, and running the HTTP server.

### Import Data

#### SQLite

SQLite import is read-only and does not modify the source database.

```bash
matn import \
  --index shop.idx \
  --sqlite shop.db \
  --table products \
  --id id \
  --fields title:3,category:2.5,description:1
```

#### CSV

```bash
matn import \
  --index shop.idx \
  --csv products.csv
```

#### JSONL

```bash
matn import \
  --index shop.idx \
  --jsonl products.jsonl
```

### Search

```bash
matn search --index shop.idx "گوشی سامسونگ"
```

Output as JSON:

```bash
matn search --index shop.idx --json "گوشی سامسونگ"
```

### Autocomplete

```bash
matn search --index shop.idx --suggest "سا"
```

### Inspect an Index

```bash
matn info shop.idx
```

### Build a Standalone Binary

```bash
CGO_ENABLED=0 go build -o matn ./cmd/matn
```

## HTTP API

Start the HTTP server:

```bash
matn serve \
  --index shop.idx \
  --addr :8080 \
  --save-interval 30s \
  --api-key secret-token
```

### Endpoints

| Method | Endpoint | Description |
|:---:|---|---|
| `GET` | `/healthz` | Health check |
| `GET` | `/v1/search` | Search documents |
| `POST` | `/v1/search` | Search documents |
| `GET` | `/v1/suggest` | Get autocomplete suggestions |
| `PUT` | `/v1/docs/{id}` | Add or update a document |
| `POST` | `/v1/docs/batch` | Batch document updates |
| `DELETE` | `/v1/docs/{id}` | Delete a document |
| `POST` | `/v1/save` | Persist the index |

Write operations can be protected using the configured API key.

## Benchmarks

The following results were measured using 10,000 indexed documents.

**Test environment**

- CPU: Intel Core i5-9400F @ 2.90 GHz
- OS: Linux
- Architecture: amd64
- Dataset: 10,000 documents

| Benchmark | Latency | Memory | Allocations |
|---|---:|---:|---:|
| `BenchmarkSearch10kExact` | 265.5 µs/op | 819 B/op | 11 allocs/op |
| `BenchmarkSearch10kFuzzyTypo` | 271.6 µs/op | 3,694 B/op | 74 allocs/op |
| `BenchmarkSearch10kMultiField` | 318.4 µs/op | 3,677 B/op | 73 allocs/op |
| `BenchmarkSuggest10k` | 734.7 ns/op | 112 B/op | 7 allocs/op |
| `BenchmarkSave10k` | 33.78 ms/op | 605.1 KB/file | — |
| `BenchmarkOpen10k` | 30.40 ms/op | 24.85 MB/op | — |

*Benchmark results may vary depending on hardware, operating system, Go version, and dataset characteristics.*

## Architecture

matn is organized into independent internal packages, each responsible for a specific part of the search pipeline.

| Package | Responsibility |
|---|---|
| `internal/analysis` | Text normalization, tokenization, and stop words |
| `internal/dict` | BK-Tree, Levenshtein distance, and Trie |
| `internal/index` | Inverted index and posting lists |
| `internal/rank` | BM25 and BM25F relevance scoring |
| `internal/storage` | Binary encoding, decoding, and persistence |
| `internal/server` | HTTP handlers and server implementation |
| `cmd/matn` | CLI commands and data import |
| `examples/shop` | Example application |

The public Go API is exposed through the root `matn` package, while implementation details remain encapsulated in internal packages.

## Testing

Run the library tests:

```bash
go test ./...
```

Run the CLI module tests:

```bash
cd cmd/matn
go test ./...
```

Run tests with the race detector:

```bash
go test -race ./...
```

Run benchmarks:

```bash
go test -bench=. -benchmem ./...
```

## Versioning

matn follows semantic versioning.

- `v1.0.0` is the current stable release.
- Breaking API changes are reserved for major version updates.
- Bug fixes and backward-compatible improvements may be released as minor or patch updates.

See [GitHub Releases](https://github.com/rexagamer/matn/releases) for release history.

## Contributing

Contributions, bug reports, and feature requests are welcome.

If you find a bug or have an idea for improvement:

1. Open an issue describing the problem or proposal.
2. Fork the repository.
3. Create a feature branch.
4. Add tests for your changes.
5. Submit a pull request.

Please keep changes focused and maintain compatibility with the project's design goals.

## License

matn is open-source software licensed under the [MIT License](LICENSE).

---

<p align="center">
  <strong>Built with Go.</strong>
  <br>
  <sub>Persian & English search, without the overhead.</sub>
</p>
