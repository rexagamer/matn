package matn_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/rexagamer/matn"
)

func newShopTestIndex(t testing.TB) *matn.Index {
	t.Helper()
	idx := matn.New()

	err := idx.AddBatch([]matn.Document{
		{ID: "101", Text: "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت"},
		{ID: "102", Text: "گوشی موبایل اپل آیفون ۱۵ پرومکس حافظه ۵۱۲ گیگ"},
		{ID: "103", Text: "قاب سیلیکونی گوشی‌های سامسونگ"},
		{ID: "104", Text: "لپ‌تاپ مک‌بوک ایر M3 مناسب برنامه‌نویسی"},
	})
	if err != nil {
		t.Fatalf("AddBatch failed: %v", err)
	}
	return idx
}

func TestShopEndToEnd(t *testing.T) {
	idx := newShopTestIndex(t)

	if idx.Count() != 4 {
		t.Fatalf("Count() = %d, want 4", idx.Count())
	}

	tests := []struct {
		name   string
		query  string
		opts   *matn.SearchOptions
		wantID string
	}{
		{
			name:   "arabic_letter_variant",
			query:  "گوشي سامسونگ s24",
			opts:   nil,
			wantID: "101",
		},
		{
			name:   "alef_without_madda_and_attached_digits",
			query:  "ایفون15",
			opts:   nil,
			wantID: "102",
		},
		{
			name:   "space_instead_of_zwnj",
			query:  "برنامه نویسی مک بوک",
			opts:   &matn.SearchOptions{MatchAll: true},
			wantID: "104",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hits := idx.Search(tc.query, tc.opts)
			if len(hits) == 0 {
				t.Fatalf("Search(%q) returned no hits, want top ID %s", tc.query, tc.wantID)
			}
			if hits[0].ID != tc.wantID {
				t.Errorf("Search(%q) top hit = %s, want %s (all: %+v)", tc.query, hits[0].ID, tc.wantID, hits)
			}
		})
	}
}

func TestFuzzyAndPrefixEndToEnd(t *testing.T) {
	idx := newShopTestIndex(t)

	// 1-edit typo paired with an exact term should still rank the full match first.
	if hits := idx.Search("موبایل سامسنگ", nil); len(hits) == 0 || hits[0].ID != "101" {
		t.Errorf("fuzzy typo search returned %+v, want top ID 101", hits)
	}

	// 2-edit typo on a 7-rune word matches under FuzzyAuto.
	if hits := idx.Search("گیکابای", nil); len(hits) == 0 || hits[0].ID != "101" {
		t.Errorf("two-edit fuzzy search returned %+v, want top ID 101", hits)
	}

	// Search-as-you-type prefix on the final query term matches in AND mode.
	prefixHits := idx.Search("گوشی سامس", &matn.SearchOptions{MatchAll: true})
	if len(prefixHits) != 2 {
		t.Errorf("prefix AND search returned %+v, want 2 hits (101 and 103)", prefixHits)
	}

	// Turning off fuzzy matching rejects typos.
	if hits := idx.Search("سامسنگ", &matn.SearchOptions{Fuzzy: matn.FuzzyOff}); len(hits) != 0 {
		t.Errorf("expected no hits with FuzzyOff, got %+v", hits)
	}

	// Turning off both fuzzy and prefix matching rejects incomplete prefixes.
	if hits := idx.Search("سامس", &matn.SearchOptions{Fuzzy: matn.FuzzyOff, DisablePrefix: true}); len(hits) != 0 {
		t.Errorf("expected no hits with FuzzyOff and DisablePrefix, got %+v", hits)
	}

	// Autocomplete suggestions are normalized and ordered by document frequency.
	if got := idx.Suggest("سا", 5); !reflect.DeepEqual(got, []string{"سامسونگ"}) {
		t.Errorf("Suggest(\"سا\") = %#v, want [\"سامسونگ\"]", got)
	}
	if got := idx.Suggest("گوشي", 5); !reflect.DeepEqual(got, []string{"گوشی"}) {
		t.Errorf("Suggest(\"گوشي\") = %#v, want [\"گوشی\"]", got)
	}
	if got := idx.Suggest("م", 5); len(got) == 0 || got[0] != "موبایل" {
		t.Errorf("Suggest(\"م\") = %#v, want \"موبایل\" ranked first", got)
	}
}

func TestMultiFieldShopRankingAndScoping(t *testing.T) {
	idx := matn.New(matn.WithFieldWeights(map[string]float64{
		"title":       3.0,
		"category":    2.5,
		"description": 1.0,
	}))

	err := idx.AddFieldsBatch([]matn.FieldDocument{
		{
			ID: "101",
			Fields: map[string]string{
				"title":       "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت",
				"category":    "گوشی موبایل",
				"description": "پرچمدار سامسونگ با نمایشگر امولد و قلم استایلوس",
			},
		},
		{
			ID: "103",
			Fields: map[string]string{
				"title":       "قاب سیلیکونی اصلی گوشی‌های سامسونگ گلکسی S24",
				"category":    "لوازم جانبی موبایل",
				"description": "محافظ ضد ضربه سیلیکونی برای گوشی سامسونگ",
			},
		},
		{
			ID: "106",
			Fields: map[string]string{
				"title":       "لپ‌تاپ اپل مک‌بوک ایر M3",
				"category":    "لپ‌تاپ",
				"description": "مناسب برنامه‌نویسی و طراحی سبک",
			},
		},
	})
	if err != nil {
		t.Fatalf("AddFieldsBatch failed: %v", err)
	}

	// Primary smartphone must outrank the phone case even with a typo and shorter case title.
	hits := idx.Search("گوشي سامسنگ", nil)
	if len(hits) < 2 || hits[0].ID != "101" {
		t.Fatalf("expected phone 101 to rank first, got %+v", hits)
	}

	// Field scoping finds description-only terms when targeting description.
	descHits := idx.Search("برنامه نویسی", &matn.SearchOptions{Fields: []string{"description"}})
	if len(descHits) != 1 || descHits[0].ID != "106" {
		t.Errorf("description-scoped hits = %+v, want only ID 106", descHits)
	}
	if miss := idx.Search("برنامه نویسی", &matn.SearchOptions{Fields: []string{"title"}}); len(miss) != 0 {
		t.Errorf("expected no hits in title field for description-only term, got %+v", miss)
	}

	// Validation error for empty field name.
	if err := idx.AddFields("bad", map[string]string{"": "test"}); !errors.Is(err, matn.ErrEmptyFieldName) {
		t.Errorf("AddFields with empty field name = %v, want ErrEmptyFieldName", err)
	}
}

func TestFunctionalOptions(t *testing.T) {
	idx := matn.New(
		matn.WithBM25(1.5, 0.5),
		matn.WithoutStopwords(),
	)

	_ = idx.Add("1", "کتاب در میز است")
	hits := idx.Search("در است", &matn.SearchOptions{MatchAll: true})
	if len(hits) != 1 || hits[0].ID != "1" {
		t.Errorf("expected stopword match when WithoutStopwords is enabled, got %+v", hits)
	}
}

func newBenchIndex10k() *matn.Index {
	idx := matn.New()
	brands := []string{"سامسونگ", "اپل", "شیائومی", "لنوو", "ایسوس", "سونی"}
	types := []string{"گوشی موبایل", "لپ‌تاپ", "هدفون بلوتوثی", "ساعت هوشمند", "تبلت", "شارژر فست"}

	for i := 0; i < 10_000; i++ {
		id := fmt.Sprintf("prod-%d", i)
		text := fmt.Sprintf("%s %s مدل %d حافظه %d گیگابایت",
			types[i%len(types)],
			brands[i%len(brands)],
			100+i%50,
			64*(1+i%4),
		)
		_ = idx.Add(id, text)
	}
	return idx
}

func newBenchMultiFieldIndex10k() *matn.Index {
	idx := matn.New(matn.WithFieldWeights(map[string]float64{
		"title":       3.0,
		"category":    2.5,
		"description": 1.0,
	}))
	brands := []string{"سامسونگ", "اپل", "شیائومی", "لنوو", "ایسوس", "سونی"}
	categories := []string{"گوشی موبایل", "لپ‌تاپ", "هدفون بلوتوثی", "ساعت هوشمند", "تبلت", "لوازم جانبی"}

	for i := 0; i < 10_000; i++ {
		cat := categories[i%len(categories)]
		brand := brands[i%len(brands)]
		_ = idx.AddFields(fmt.Sprintf("prod-%d", i), map[string]string{
			"title":       fmt.Sprintf("%s %s مدل %d", cat, brand, 100+i%50),
			"category":    cat,
			"description": fmt.Sprintf("حافظه %d گیگابایت گارانتی اصلی %s", 64*(1+i%4), brand),
		})
	}
	return idx
}

func BenchmarkSearch10kExact(b *testing.B) {
	idx := newBenchIndex10k()
	opts := &matn.SearchOptions{Limit: 10, Fuzzy: matn.FuzzyOff, DisablePrefix: true}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = idx.Search("گوشي سامسونگ حافظه 256", opts)
	}
}

func BenchmarkSearch10kFuzzyTypo(b *testing.B) {
	idx := newBenchIndex10k()
	opts := &matn.SearchOptions{Limit: 10}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = idx.Search("گوشي سامسنگ حافظه 256", opts)
	}
}

func BenchmarkSearch10kMultiField(b *testing.B) {
	idx := newBenchMultiFieldIndex10k()
	opts := &matn.SearchOptions{Limit: 10}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = idx.Search("گوشي سامسنگ حافظه 256", opts)
	}
}

func BenchmarkSuggest10k(b *testing.B) {
	idx := newBenchIndex10k()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = idx.Suggest("سام", 5)
	}
}
