package matn_test

import (
	"fmt"
	"testing"

	"github.com/rexagamer/matn"
)

func TestShopEndToEnd(t *testing.T) {
	idx := matn.New()

	err := idx.AddBatch([]matn.Document{
		{ID: "101", Text: "گوشی موبایل سامسونگ گلکسی S24 اولترا"},
		{ID: "102", Text: "گوشی موبایل اپل آیفون ۱۵ پرومکس"},
		{ID: "103", Text: "قاب سیلیکونی گوشی‌های سامسونگ"},
		{ID: "104", Text: "لپ‌تاپ مک‌بوک ایر مناسب برنامه‌نویسی"},
	})
	if err != nil {
		t.Fatalf("AddBatch failed: %v", err)
	}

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

func BenchmarkSearch10k(b *testing.B) {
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

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = idx.Search("گوشي سامسونگ حافظه 256", &matn.SearchOptions{Limit: 10})
	}
}
