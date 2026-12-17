package index

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/rexagamer/matn/internal/analysis"
	"github.com/rexagamer/matn/internal/rank"
)

func newTestIndex() *InvertedIndex {
	return NewInvertedIndex(
		analysis.NewDefaultAnalyzer(true),
		rank.NewBM25(rank.DefaultK1, rank.DefaultB),
	)
}

func TestUpsertAndDelete(t *testing.T) {
	idx := newTestIndex()

	if err := idx.Upsert("", "متن تست"); !errors.Is(err, ErrEmptyID) {
		t.Fatalf("expected ErrEmptyID, got %v", err)
	}

	_ = idx.Upsert("1", "گوشی موبایل سامسونگ")
	_ = idx.Upsert("2", "لپ‌تاپ لنوو")

	if idx.Count() != 2 {
		t.Fatalf("Count() = %d, want 2", idx.Count())
	}

	// Upserting document "1" must evict its old terms and index the new ones.
	_ = idx.Upsert("1", "گوشی موبایل شیائومی")
	if idx.Count() != 2 {
		t.Fatalf("Count() after upsert = %d, want 2", idx.Count())
	}
	if hits := idx.Search("سامسونگ", SearchParams{Limit: 10}); len(hits) != 0 {
		t.Errorf("expected no hits for old term after upsert, got %+v", hits)
	}
	if hits := idx.Search("شیائومی", SearchParams{Limit: 10}); len(hits) != 1 || hits[0].ID != "1" {
		t.Errorf("expected hit ID 1 for updated term, got %+v", hits)
	}

	// Deleting document "1" must succeed once and be idempotent on subsequent calls.
	if !idx.Delete("1") {
		t.Errorf("Delete(\"1\") returned false, want true")
	}
	if idx.Delete("1") {
		t.Errorf("second Delete(\"1\") returned true, want false")
	}
	if idx.Count() != 1 {
		t.Fatalf("Count() after delete = %d, want 1", idx.Count())
	}
}

func TestSearchORAndAND(t *testing.T) {
	idx := newTestIndex()
	_ = idx.Upsert("1", "گوشی سامسونگ گلکسی مشکی")
	_ = idx.Upsert("2", "قاب گوشی مشکی")
	_ = idx.Upsert("3", "شارژر سامسونگ")

	// OR mode: document "1" matches both query terms and must rank first.
	orHits := idx.Search("گوشی سامسونگ", SearchParams{Limit: 10, MatchAll: false})
	if len(orHits) != 3 {
		t.Fatalf("OR hits len = %d, want 3", len(orHits))
	}
	if orHits[0].ID != "1" {
		t.Errorf("top OR hit = %s, want 1", orHits[0].ID)
	}

	// AND mode: only document "1" contains every query term.
	andHits := idx.Search("گوشی سامسونگ", SearchParams{Limit: 10, MatchAll: true})
	if len(andHits) != 1 || andHits[0].ID != "1" {
		t.Errorf("AND hits = %+v, want only ID 1", andHits)
	}
}

func TestFuzzyPrefixAndSuggest(t *testing.T) {
	idx := newTestIndex()
	_ = idx.Upsert("1", "گوشی موبایل سامسونگ گلکسی")
	_ = idx.Upsert("2", "قاب گوشی مشکی")
	_ = idx.Upsert("3", "شارژر سامسونگ")
	_ = idx.Upsert("4", "گوشی اپل آیفون حافظه 256 گیگابایت")

	// Single-edit typo should match via FuzzyAuto.
	if hits := idx.Search("سامسنگ", SearchParams{Limit: 10}); len(hits) != 2 {
		t.Errorf("fuzzy search hits = %+v, want 2 hits", hits)
	}

	// Disabling fuzzy expansion prevents typo matches.
	if hits := idx.Search("سامسنگ", SearchParams{Limit: 10, Fuzzy: FuzzyOff}); len(hits) != 0 {
		t.Errorf("expected no hits with FuzzyOff, got %+v", hits)
	}

	// Search-as-you-type prefix expansion on the final term works with AND mode.
	prefixHits := idx.Search("گوشي سامس", SearchParams{Limit: 10, MatchAll: true})
	if len(prefixHits) != 1 || prefixHits[0].ID != "1" {
		t.Errorf("prefix AND hits = %+v, want only ID 1", prefixHits)
	}

	// Disabling both fuzzy and prefix expansion rejects partial prefixes.
	if hits := idx.Search("سامس", SearchParams{Limit: 10, Fuzzy: FuzzyOff, DisablePrefix: true}); len(hits) != 0 {
		t.Errorf("expected no hits with DisablePrefix and FuzzyOff, got %+v", hits)
	}

	// Two-edit typo on a 7-rune term matches under FuzzyAuto, but fails under FuzzyMax1.
	if hits := idx.Search("گیکابای", SearchParams{Limit: 10}); len(hits) != 1 || hits[0].ID != "4" {
		t.Errorf("two-edit FuzzyAuto hits = %+v, want only ID 4", hits)
	}
	if hits := idx.Search("گیکابای", SearchParams{Limit: 10, Fuzzy: FuzzyMax1}); len(hits) != 0 {
		t.Errorf("expected no hits with FuzzyMax1 on distance-2 typo, got %+v", hits)
	}

	// Suggest normalizes Arabic character variants before looking up prefixes.
	if got := idx.Suggest("سا", 5); !reflect.DeepEqual(got, []string{"سامسونگ"}) {
		t.Errorf("Suggest(\"سا\") = %#v, want [\"سامسونگ\"]", got)
	}
	if got := idx.Suggest("گوشي", 5); !reflect.DeepEqual(got, []string{"گوشی"}) {
		t.Errorf("Suggest(\"گوشي\") = %#v, want [\"گوشی\"]", got)
	}

	// Deleting all documents containing a term must prune both Trie and BK-Tree.
	idx.Delete("1")
	idx.Delete("3")
	if got := idx.Suggest("سا", 5); got != nil {
		t.Errorf("expected nil suggestions after delete, got %#v", got)
	}
	if hits := idx.Search("سامسنگ", SearchParams{Limit: 10}); len(hits) != 0 {
		t.Errorf("expected no fuzzy hits after delete, got %+v", hits)
	}
}

func TestExactRanksAboveFuzzyAndDisjunctionMax(t *testing.T) {
	idx := newTestIndex()
	_ = idx.Upsert("exact", "گوشی موبایل سامسونگ")
	_ = idx.Upsert("fuzzy", "گوشی موبایل سامسونک")

	hits := idx.Search("سامسونگ", SearchParams{Limit: 10})
	if len(hits) != 2 || hits[0].ID != "exact" || hits[0].Score <= hits[1].Score {
		t.Fatalf("expected exact match to outscore fuzzy match, got %+v", hits)
	}

	// Verify Disjunction Max takes the best expansion per query token rather than summing.
	dmaxIdx := newTestIndex()
	_ = dmaxIdx.Upsert("single", "سامسونگ")
	_ = dmaxIdx.Upsert("both", "سامسونگ سامسونک")

	dmHits := dmaxIdx.Search("سامسونگ", SearchParams{Limit: 10})
	if len(dmHits) != 2 || dmHits[0].ID != "single" {
		t.Fatalf("Disjunction Max check failed: shorter exact doc should outrank doc with exact+fuzzy, got %+v", dmHits)
	}
}

func TestConcurrencySafety(t *testing.T) {
	idx := newTestIndex()

	var wg sync.WaitGroup
	// Launch 4 concurrent writer goroutines performing upserts and deletes.
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				id := fmt.Sprintf("doc-%d-%d", worker, i%25)
				_ = idx.Upsert(id, fmt.Sprintf("گوشی موبایل سامسونگ مدل %d", i))
				if i%10 == 0 {
					idx.Delete(id)
				}
			}
		}(w)
	}

	// Launch 4 concurrent reader goroutines executing exact/fuzzy searches, Suggest, and Count.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_ = idx.Search("گوشی سامسنگ", SearchParams{Limit: 5})
				_ = idx.Suggest("سا", 5)
				_ = idx.Count()
			}
		}()
	}

	wg.Wait()
}
