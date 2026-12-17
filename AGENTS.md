# AGENTS.md — Engineering Guide for `matn`

## 1. Project Overview

**`matn`** (`github.com/rexagamer/matn`) is a zero-dependency, concurrency-safe, embedded full-text search engine written in Go with native Persian and English support.

### Core Philosophy
- **"SQLite for full-text search, built for Persian."** Applications (e-commerce stores, admin panels, CMSes, local tools) keep their primary database (e.g., SQLite/PostgreSQL) as the source of truth and embed `matn` (or run its future single-binary HTTP server) for fast, typo-tolerant search.
- **Zero-Config Developer Experience (DX):** `matn.New()` must deliver smart defaults out of the box—bilingual Persian/English normalization, stop-word filtering, adaptive typo tolerance (`FuzzyAuto`), search-as-you-type prefix expansion, BM25 ranking, and upsert semantics—without requiring manual tuning.
- **Zero External Dependencies:** The core library (`go.mod`) MUST rely exclusively on the Go standard library. Do not add third-party modules unless explicitly approved for an isolated CLI/subcommand tool in later phases.

---

## 2. Architecture & Repository Layout

Public API lives exclusively in the root package `matn`. All implementation details stay hidden under `internal/` so internal data structures and storage layouts can evolve without breaking external callers.

```text
matn/
├── go.mod                      # Stdlib-only core library (Go 1.26+)
├── matn.go                     # Public API: Index, New, Add, AddBatch, Delete, Count, Search, Suggest
├── options.go                  # Functional Options (WithBM25, WithoutStopwords)
├── types.go                    # Exported types: Document, Hit, SearchOptions, FuzzyMode
├── matn_test.go                # End-to-end tests and 10k-document benchmarks
├── internal/
│   ├── analysis/               # Bilingual text processing pipeline
│   │   ├── normalizer.go       # Arabic->Persian variants, digit normalization, diacritic/kashida stripping
│   │   ├── tokenizer.go        # Punctuation/ZWNJ splitting and Persian/Latin-digit script boundary splitting
│   │   ├── stopwords.go        # Persian (including detached affixes) and English stop words
│   │   ├── analyzer.go         # Analyzer interface and DefaultAnalyzer
│   │   └── analyzer_test.go
│   ├── dict/                   # Rune-aware term dictionaries (not concurrency-safe on their own)
│   │   ├── distance.go         # Two-row DP Levenshtein edit distance on []rune
│   │   ├── bktree.go           # Metric BK-Tree with lazy deletion (active flag)
│   │   ├── trie.go             # Rune Trie with docFreq tracking and bottom-up pruning
│   │   └── *_test.go
│   ├── rank/                   # Stateless relevance scoring
│   │   ├── bm25.go             # Okapi BM25 with Lucene-style non-negative IDF and decoupled TFNorm
│   │   └── bm25_test.go
│   └── index/                  # Concurrency-safe inverted index coordinating analysis, dict, and rank
│       ├── inverted.go         # InvertedIndex, Upsert/Delete, query expansion, Disjunction Max scoring
│       └── inverted_test.go
└── examples/
    └── shop/
        └── main.go             # Runnable Persian/English e-commerce catalog demo
```

---

## 3. Core Algorithms & Invariants (Do Not Break)

Agents modifying core packages MUST preserve these invariants:

1. **Identical Analysis Pipeline:** Both document ingestion (`Upsert`) and query/suggestion evaluation (`Search`, `Suggest`) MUST run through the exact same `analysis.Analyzer`.
2. **Rune-First Unicode Safety:** Persian characters are multi-byte UTF-8. NEVER use `len(s)` or byte indexing for edit distances, fuzziness thresholds, or prefix lengths—always use `[]rune` or `utf8.RuneCountInString`.
3. **Metric Space Integrity in `BKTree`:** `BKTree` relies on the triangle inequality. Keep standard Levenshtein distance (do NOT swap in Optimal String Alignment / restricted Damerau-Levenshtein, which violates the triangle inequality and causes silent pruning misses).
4. **Synchronized Vocabulary Lifecycle:** Whenever a term's posting list is created or becomes empty in `InvertedIndex`, `bkTree` and `trie` MUST be updated atomically under `idx.mu.Lock()`.
   - `BKTree.Remove` uses lazy deletion (`active = false`) to preserve routing to descendants.
   - `Trie.SetDocFreq(term, 0)` removes the term and prunes empty branches bottom-up to avoid memory leaks.
5. **Ranking & Boost Invariants:**
   - Expansion boosts: Exact = `1.0`, Last-term Prefix = `0.85`, Fuzzy distance 1 = `0.70`, Fuzzy distance 2 = `0.45`.
   - Adaptive fuzziness (`FuzzyAuto`): `0` edits for 1–3 runes, `1` edit for 4–6 runes, `2` edits for 7+ runes.
   - **Disjunction Max + Union-DF IDF:** For all expansions of a single query token, keep only the highest weighted `TFNorm` per document (`max`, not sum), then multiply by a single shared `IDF(len(bestTF), totalDocs)`. This prevents rare typos (`df = 1`) from outscoring exact matches via inflated IDF.
   - Deterministic tie-breaking: When two hits have identical scores, sort by ascending external `ID`.
6. **Concurrency Model:**
   - Every exported method on `matn.Index` and `index.InvertedIndex` MUST be concurrency-safe (`sync.RWMutex`).
   - Perform CPU-bound text analysis (`idx.analyzer.Analyze`) **outside** the lock before acquiring `Lock` or `RLock`.
   - `internal/dict` structures are intentionally lock-free and owned exclusively by `InvertedIndex`.

---

## 4. Development Roadmap

### Completed
- **Phase 1 — In-Memory Core:** Bilingual Persian/English normalizer & tokenizer (ZWNJ, Arabic variants, digits, script boundaries), BM25 scorer, concurrency-safe `InvertedIndex` with `uint32` internal doc IDs, `Upsert`/`Delete`, OR/AND queries, functional options, unit/race tests, and shop example.
- **Phase 2 — Fuzzy & Autocomplete:** Rune-based `Levenshtein`, `BKTree` with lazy deletion, `Trie` with `docFreq` ranking and pruning, query expansion (`FuzzyAuto`/`FuzzyOff`/`FuzzyMax1`/`FuzzyMax2`), search-as-you-type last-term prefix matching, Disjunction Max with union-DF IDF, and `Index.Suggest`.

### Planned (Upcoming Phases)
- **Performance Pass:** Replace full-slice sorting with a Top-K Min-Heap when `Limit` is small relative to candidate count; reduce per-query allocations (`allocs/op`) and verify gains via `pprof` and `go test -bench`.
- **Phase 3 — Disk Persistence & Compression:** Custom zero-CGO binary `.idx` file format, Delta Encoding + Varint compression for posting lists, `matn.Open(path)` / `Save()`, atomic file writes, tombstones/compaction, and optional `mmap` reader.
- **Phase 4 — Multi-Field, Snippets & Ecosystem:**
  - Multi-field weighted search (e.g., `title`, `category`, `description`) so primary products rank above accessories.
  - Phrase search (term positions) and snippet highlighting.
  - Single-binary CLI & HTTP server (`matn serve`) so Django, Node.js, Laravel, and PHP backends can integrate over HTTP.
  - Built-in SQLite importer (`matn import --sqlite shop.db --table products`).
  - Release automation with GoReleaser and public benchmarks on a large Persian corpus.

---

## 5. Strict Coding Standards

### Language & Documentation
- **English-Only Codebase:** ALL code comments, GoDoc docstrings, package docs, error messages, test names (`Test...`, subtest names), benchmark names, and Git commit messages MUST be written in clear, idiomatic **English**.
- **Persian Content Exception:** Persian text is ONLY permitted inside test fixtures, benchmark sample data, stop-word lists, normalizer character mappings, and `examples/` payloads.
- **GoDoc Compliance:** Every exported type, constant, variable, function, and method must have a GoDoc comment starting with its identifier name.

### Go Idioms & Design Rules
- **API Stability:** Keep the root package API minimal and ergonomic. New configuration knobs on `New` must use the Functional Options pattern (`options.go`). New fields on `SearchOptions` must have safe zero values preserving Zero-Config defaults.
- **Keep `internal/` Clean:** Do not leak `internal/*` types in the exported signatures of package `matn`.
- **Error Handling:** Return explicit sentinel errors (`Err...`) for invalid caller inputs; never swallow errors or `panic` in library code.
- **No Unnecessary Abstractions:** Prefer concrete structs and straightforward control flow over over-engineered generic layers or premature interfaces.
- **Zero Warnings:** Code must pass `gofmt` and `go vet` with zero diffs or warnings.

---

## 6. Testing, Benchmarking & Verification

Development environment is **WSL Ubuntu (Linux amd64)** with Go 1.26+. Before finishing any task or opening a commit, ALWAYS run the full verification suite:

```bash
gofmt -w .
go vet ./...
go test -count=1 -v -race ./...
go test -bench=. -benchmem ./...
go run ./examples/shop
```

### Testing Expectations
- **Table-Driven Tests:** Prefer table-driven tests (`tests := []struct{...}`) with descriptive English subtest names (snake_case).
- **Persian Edge Cases:** Every change to `analysis`, `dict`, or `index` must cover Arabic letter variants (`ي`, `ك`, `ة`, `أ`, `إ`, `آ`), Persian/Arabic digits (`۰-۹`, `٠-٩`), diacritics/kashida, ZWNJ (`\u200c`) vs space, and mixed Persian+Latin/number tokens.
- **Oracle Testing for Data Structures:** Probabilistic, metric, or compressed structures (such as `BKTree`, future Delta/Varint codecs, or Top-K heaps) MUST be verified against a simple brute-force reference implementation in unit tests.
- **Concurrency Testing:** Any change touching shared state in `internal/index` must keep `TestConcurrencySafety` green under `-race`.
- **Performance Accountability:** When optimizing search or indexing paths, record before/after `ns/op`, `B/op`, and `allocs/op` from `go test -bench=. -benchmem ./...`.

---

## 7. Git & Commit Conventions

- Follow **Conventional Commits** in English:
  - `feat(dict): add rune-aware BK-Tree and Trie`
  - `fix(index): use union-DF IDF to prevent rare typos outscoring exact hits`
  - `perf(index): replace full sort with top-k min-heap`
  - `test(analysis): add ZWNJ and Arabic numeral edge cases`
  - `docs: add AGENTS.md and initial README`
- Keep commits focused and atomic; ensure `go test -race ./...` passes on every commit.
- Never commit compiled binaries, `.idx` test artifacts, or editor-specific files (respect `.gitignore`).