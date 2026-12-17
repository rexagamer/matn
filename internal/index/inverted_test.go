package index

import (
	"errors"
	"fmt"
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

	// Launch 4 concurrent reader goroutines executing searches and counts.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_ = idx.Search("گوشی سامسونگ", SearchParams{Limit: 5})
				_ = idx.Count()
			}
		}()
	}

	wg.Wait()
}
