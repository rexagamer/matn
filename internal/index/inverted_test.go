package index

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/rexagamer/matn/internal/analysis"
	"github.com/rexagamer/matn/internal/rank"
	"github.com/rexagamer/matn/internal/storage"
)

func newTestIndex(fieldWeights map[string]float64) *InvertedIndex {
	return NewInvertedIndex(
		analysis.NewDefaultAnalyzer(true),
		rank.NewBM25(rank.DefaultK1, rank.DefaultB),
		fieldWeights,
	)
}

func TestUpsertAndDelete(t *testing.T) {
	idx := newTestIndex(nil)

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
	idx := newTestIndex(nil)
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
	idx := newTestIndex(nil)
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
	idx := newTestIndex(nil)
	_ = idx.Upsert("exact", "گوشی موبایل سامسونگ")
	_ = idx.Upsert("fuzzy", "گوشی موبایل سامسونک")

	hits := idx.Search("سامسونگ", SearchParams{Limit: 10})
	if len(hits) != 2 || hits[0].ID != "exact" || hits[0].Score <= hits[1].Score {
		t.Fatalf("expected exact match to outscore fuzzy match, got %+v", hits)
	}

	// Verify Disjunction Max takes the best expansion per query token rather than summing.
	dmaxIdx := newTestIndex(nil)
	_ = dmaxIdx.Upsert("single", "سامسونگ")
	_ = dmaxIdx.Upsert("both", "سامسونگ سامسونک")

	dmHits := dmaxIdx.Search("سامسونگ", SearchParams{Limit: 10})
	if len(dmHits) != 2 || dmHits[0].ID != "single" {
		t.Fatalf("Disjunction Max check failed: shorter exact doc should outrank doc with exact+fuzzy, got %+v", dmHits)
	}
}

func TestMultiFieldBM25FRankingAndScoping(t *testing.T) {
	idx := newTestIndex(map[string]float64{
		"title":       3.0,
		"category":    2.5,
		"description": 1.0,
	})

	_ = idx.UpsertFields("101", map[string]string{
		"title":       "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت",
		"category":    "گوشی موبایل",
		"description": "پرچمدار سامسونگ با نمایشگر امولد باتری قوی",
	})
	_ = idx.UpsertFields("103", map[string]string{
		"title":       "قاب سیلیکونی اصلی گوشی‌های سامسونگ گلکسی S24",
		"category":    "لوازم جانبی موبایل",
		"description": "محافظ ضد ضربه مناسب گوشی سامسونگ",
	})

	// Primary product must outrank accessory even though the accessory has a shorter title.
	hits := idx.Search("گوشي سامسونگ s24", SearchParams{Limit: 5})
	if len(hits) != 2 || hits[0].ID != "101" || hits[0].Score <= hits[1].Score {
		t.Fatalf("expected phone (101) to outrank case (103), got %+v", hits)
	}

	// Field scoping restricts matching to the specified field only.
	catHits := idx.Search("گوشی", SearchParams{Limit: 5, Fields: []string{"category"}})
	if len(catHits) != 1 || catHits[0].ID != "101" {
		t.Errorf("category-scoped search = %+v, want only ID 101", catHits)
	}

	// Querying a nonexistent field returns nil.
	if miss := idx.Search("گوشی", SearchParams{Limit: 5, Fields: []string{"unknown"}}); miss != nil {
		t.Errorf("expected nil for unknown field filter, got %+v", miss)
	}

	// Per-query weight override can boost description above title/category without re-indexing.
	overrideHits := idx.Search("گوشی", SearchParams{
		Limit: 5,
		FieldWeights: map[string]float64{
			"title":       0.1,
			"category":    0.1,
			"description": 10.0,
		},
	})
	if len(overrideHits) != 2 || overrideHits[0].ID != "103" {
		t.Errorf("expected weight override to boost 103 (matches description), got %+v", overrideHits)
	}
}

func TestMultiFieldValidationAndLimit(t *testing.T) {
	idx := newTestIndex(nil)

	if err := idx.UpsertFields("1", map[string]string{"": "text"}); !errors.Is(err, ErrEmptyFieldName) {
		t.Errorf("expected ErrEmptyFieldName, got %v", err)
	}

	// Fill up to MaxFields distinct fields and verify the 257th field fails cleanly.
	maxFields := make(map[string]string, storage.MaxFields)
	for i := 0; i < storage.MaxFields; i++ {
		maxFields[fmt.Sprintf("f%03d", i)] = "گوشی"
	}
	if err := idx.UpsertFields("doc-full", maxFields); err != nil {
		t.Fatalf("UpsertFields with MaxFields failed: %v", err)
	}

	if err := idx.UpsertFields("doc-overflow", map[string]string{"extra_field": "گوشی"}); !errors.Is(err, ErrTooManyFields) {
		t.Errorf("expected ErrTooManyFields, got %v", err)
	}
}

func TestTopKHeapMatchesBruteForce(t *testing.T) {
	// Direct oracle test on selectTopKLocked with deliberate score ties.
	rng := rand.New(rand.NewSource(42))
	const total = 250

	idx := newTestIndex(nil)
	idx.intToExt = make([]string, total)
	scores := make([]float64, total)
	touched := make([]uint32, total)
	reference := make([]ScoredDoc, total)

	for i := 0; i < total; i++ {
		extID := fmt.Sprintf("doc-%03d", rng.Intn(total*4))
		// Ensure unique external IDs.
		extID = fmt.Sprintf("%s-%03d", extID, i)
		score := float64(rng.Intn(25)) * 0.25 // Frequent ties to exercise ID tie-breaking.

		idx.intToExt[i] = extID
		scores[i] = score
		touched[i] = uint32(i)
		reference[i] = ScoredDoc{ID: extID, Score: score}
	}

	sort.Slice(reference, func(i, j int) bool {
		if reference[i].Score == reference[j].Score {
			return reference[i].ID < reference[j].ID
		}
		return reference[i].Score > reference[j].Score
	})

	for _, limit := range []int{1, 2, 5, 10, 50, total - 1, total, total + 10, 0} {
		got := idx.selectTopKLocked(touched, scores, limit)
		wantLen := total
		if limit > 0 && limit < total {
			wantLen = limit
		}
		want := reference[:wantLen]
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("selectTopKLocked(limit=%d) mismatch:\ngot:  %+v\nwant: %+v", limit, got[:min(5, len(got))], want[:min(5, len(want))])
		}
	}

	// End-to-end oracle check comparing limited Search against unlimited Search.
	searchIdx := newTestIndex(map[string]float64{"title": 3.0, "category": 2.0})
	for i := 0; i < 120; i++ {
		_ = searchIdx.UpsertFields(fmt.Sprintf("p-%03d", i), map[string]string{
			"title":    fmt.Sprintf("گوشی موبایل سامسونگ مدل %d", i%7),
			"category": "گوشی موبایل",
		})
	}
	full := searchIdx.Search("گوشي سامسنگ", SearchParams{Limit: 0})
	for _, limit := range []int{1, 3, 10, 25} {
		got := searchIdx.Search("گوشي سامسنگ", SearchParams{Limit: limit})
		if !reflect.DeepEqual(got, full[:limit]) {
			t.Errorf("Search(limit=%d) != full[:%d]", limit, limit)
		}
	}
}

func TestFreeIDReuseAndANDAdaptiveIntersection(t *testing.T) {
	idx := newTestIndex(map[string]float64{"title": 3.0, "tag": 1.0})

	// Index 100 docs sharing a common term ("گوشی"), and only 3 docs with a rare term ("تیتانیوم").
	for i := 0; i < 100; i++ {
		tag := "معمولی"
		if i == 10 || i == 50 || i == 90 {
			tag = "تیتانیوم"
		}
		_ = idx.UpsertFields(fmt.Sprintf("item-%03d", i), map[string]string{
			"title": fmt.Sprintf("گوشی موبایل سامسونگ سری %d", i),
			"tag":   tag,
		})
	}

	// Delete and re-insert to verify free-slot reuse keeps internal slice bounded.
	for i := 0; i < 40; i++ {
		idx.Delete(fmt.Sprintf("item-%03d", i))
	}
	for i := 0; i < 40; i++ {
		tag := "معمولی"
		if i == 10 {
			tag = "تیتانیوم"
		}
		_ = idx.UpsertFields(fmt.Sprintf("item-%03d", i), map[string]string{
			"title": fmt.Sprintf("گوشی موبایل سامسونگ سری %d", i),
			"tag":   tag,
		})
	}
	if len(idx.intToExt) != 100 {
		t.Errorf("expected free-slot reuse to keep intToExt len=100, got %d", len(idx.intToExt))
	}

	// Adaptive AND intersection (3 rare docs vs 100 common docs) with exact mode.
	exactAND := idx.Search("گوشی تیتانیوم", SearchParams{
		Limit:         10,
		MatchAll:      true,
		Fuzzy:         FuzzyOff,
		DisablePrefix: true,
	})
	if len(exactAND) != 3 {
		t.Fatalf("adaptive AND exact hits = %+v, want 3 hits", exactAND)
	}

	// General AND intersection with field scoping.
	scopedAND := idx.Search("تیتانیوم", SearchParams{
		Limit:    10,
		MatchAll: true,
		Fields:   []string{"tag"},
	})
	if len(scopedAND) != 3 {
		t.Fatalf("field-scoped AND hits = %+v, want 3 hits", scopedAND)
	}

	// Non-matching AND query returns nil cleanly.
	if miss := idx.Search("گوشی ناموجود", SearchParams{Limit: 10, MatchAll: true, Fuzzy: FuzzyOff}); miss != nil {
		t.Errorf("expected nil for unsatisfied AND query, got %+v", miss)
	}
}

func TestConcurrencySafety(t *testing.T) {
	idx := newTestIndex(map[string]float64{"title": 3.0, "category": 2.0})

	var wg sync.WaitGroup
	// Launch 4 concurrent writer goroutines performing single- and multi-field upserts and deletes.
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				id := fmt.Sprintf("doc-%d-%d", worker, i%25)
				if i%2 == 0 {
					_ = idx.UpsertFields(id, map[string]string{
						"title":    fmt.Sprintf("گوشی موبایل سامسونگ مدل %d", i),
						"category": "گوشی موبایل",
					})
				} else {
					_ = idx.Upsert(id, fmt.Sprintf("گوشی موبایل شیائومی مدل %d", i))
				}
				if i%10 == 0 {
					idx.Delete(id)
				}
			}
		}(w)
	}

	// Launch 4 concurrent reader goroutines executing OR/AND searches, Suggest, Count, and ExportSnapshot.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				_ = idx.Search("گوشی سامسنگ", SearchParams{Limit: 5})
				_ = idx.Search("گوشی موبایل", SearchParams{Limit: 5, MatchAll: true})
				_ = idx.Suggest("سا", 5)
				_ = idx.Count()
				if i%25 == 0 {
					_ = idx.ExportSnapshot(false)
				}
			}
		}()
	}

	wg.Wait()
}
