package matn_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/rexagamer/matn"
)

func TestOpenSaveRoundTripWithCompaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop.idx")

	// Opening a non-existent path creates a fresh empty index bound to path.
	idx, err := matn.Open(path)
	if err != nil {
		t.Fatalf("Open(new) failed: %v", err)
	}
	if idx.Count() != 0 {
		t.Fatalf("Count() = %d, want 0", idx.Count())
	}

	// Exercise inserts, upserts, and deletes to leave internal docID gaps before compaction.
	_ = idx.Add("100", "محصول موقت برای حذف")
	_ = idx.Add("101", "گوشی موبایل قدیمی")
	_ = idx.Add("101", "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت")
	_ = idx.Add("102", "گوشی موبایل اپل آیفون ۱۵ پرومکس حافظه ۵۱۲ گیگ")
	_ = idx.Add("103", "قاب سیلیکونی گوشی‌های سامسونگ")
	_ = idx.Add("104", "لپ‌تاپ مک‌بوک ایر M3 مناسب برنامه‌نویسی")
	idx.Delete("100")

	// Capture expected search and autocomplete results before saving.
	wantExact := idx.Search("گوشي سامسونگ s24", nil)
	wantFuzzy := idx.Search("موبایل سامسنگ", nil)
	wantPrefixAND := idx.Search("گوشی سامس", &matn.SearchOptions{MatchAll: true})
	wantSuggest := idx.Suggest("سا", 5)

	if err := idx.Save(); err != nil {
		t.Fatalf("Save() failed: %v", err)
	}

	// Re-open from disk and verify bit-for-bit identical search and suggest behavior.
	reloaded, err := matn.Open(path)
	if err != nil {
		t.Fatalf("Open(existing) failed: %v", err)
	}
	if reloaded.Count() != 4 {
		t.Fatalf("reloaded Count() = %d, want 4", reloaded.Count())
	}

	if got := reloaded.Search("گوشي سامسونگ s24", nil); !reflect.DeepEqual(got, wantExact) {
		t.Errorf("exact hits mismatch after reload:\ngot:  %+v\nwant: %+v", got, wantExact)
	}
	if got := reloaded.Search("موبایل سامسنگ", nil); !reflect.DeepEqual(got, wantFuzzy) {
		t.Errorf("fuzzy hits mismatch after reload:\ngot:  %+v\nwant: %+v", got, wantFuzzy)
	}
	if got := reloaded.Search("گوشی سامس", &matn.SearchOptions{MatchAll: true}); !reflect.DeepEqual(got, wantPrefixAND) {
		t.Errorf("prefix AND hits mismatch after reload:\ngot:  %+v\nwant: %+v", got, wantPrefixAND)
	}
	if got := reloaded.Suggest("سا", 5); !reflect.DeepEqual(got, wantSuggest) {
		t.Errorf("Suggest mismatch after reload: got %#v, want %#v", got, wantSuggest)
	}

	// Verify post-reload mutations (Add, Delete, Save) continue to work cleanly.
	if err := reloaded.Add("105", "شارژر فست سامسونگ"); err != nil {
		t.Fatalf("Add after reload failed: %v", err)
	}
	if !reloaded.Delete("104") {
		t.Fatalf("Delete(\"104\") after reload returned false, want true")
	}
	if err := reloaded.Save(); err != nil {
		t.Fatalf("second Save() failed: %v", err)
	}

	finalIdx, err := matn.Open(path)
	if err != nil {
		t.Fatalf("final Open failed: %v", err)
	}
	if finalIdx.Count() != 4 {
		t.Fatalf("final Count() = %d, want 4", finalIdx.Count())
	}
	if hits := finalIdx.Search("مک بوک", nil); len(hits) != 0 {
		t.Errorf("expected deleted document 104 to stay absent, got %+v", hits)
	}
	if hits := finalIdx.Search("شارژر", nil); len(hits) != 1 || hits[0].ID != "105" {
		t.Errorf("expected newly added document 105, got %+v", hits)
	}
}

func TestOpenSaveMultiFieldRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "multifield.idx")
	weights := map[string]float64{
		"title":       3.0,
		"category":    2.5,
		"description": 1.0,
	}

	idx, err := matn.Open(path, matn.WithFieldWeights(weights))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	_ = idx.AddFieldsBatch([]matn.FieldDocument{
		{
			ID: "101",
			Fields: map[string]string{
				"title":       "گوشی موبایل سامسونگ گلکسی S24 اولترا",
				"category":    "گوشی موبایل",
				"description": "حافظه 256 گیگابایت",
			},
		},
		{
			ID: "103",
			Fields: map[string]string{
				"title":       "قاب سیلیکونی اصلی گوشی‌های سامسونگ گلکسی S24",
				"category":    "لوازم جانبی موبایل",
				"description": "محافظ ضد ضربه",
			},
		},
	})

	wantHits := idx.Search("گوشي سامسنگ", nil)
	wantScoped := idx.Search("گوشی", &matn.SearchOptions{Fields: []string{"category"}})

	if err := idx.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Open without passing WithFieldWeights; stored v2 schema weights must be restored.
	reloaded, err := matn.Open(path)
	if err != nil {
		t.Fatalf("Open(reload) failed: %v", err)
	}

	if gotWeights := reloaded.FieldWeights(); !reflect.DeepEqual(gotWeights, weights) {
		t.Errorf("FieldWeights mismatch: got %+v, want %+v", gotWeights, weights)
	}
	if gotHits := reloaded.Search("گوشي سامسنگ", nil); !reflect.DeepEqual(gotHits, wantHits) {
		t.Errorf("multi-field hits mismatch after reload:\ngot:  %+v\nwant: %+v", gotHits, wantHits)
	}
	if gotScoped := reloaded.Search("گوشی", &matn.SearchOptions{Fields: []string{"category"}}); !reflect.DeepEqual(gotScoped, wantScoped) {
		t.Errorf("field-scoped hits mismatch after reload:\ngot:  %+v\nwant: %+v", gotScoped, wantScoped)
	}
}

func TestOpenRestoresHeaderSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.idx")

	idx := matn.New(
		matn.WithBM25(1.6, 0.5),
		matn.WithoutStopwords(),
	)
	_ = idx.Add("1", "کتاب در میز است")

	wantHits := idx.Search("در است", &matn.SearchOptions{MatchAll: true})
	if len(wantHits) != 1 || wantHits[0].ID != "1" {
		t.Fatalf("expected stopword match before save, got %+v", wantHits)
	}

	if err := idx.SaveTo(path); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}

	// Open without passing any options; header settings must be restored automatically.
	reloaded, err := matn.Open(path)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	gotHits := reloaded.Search("در است", &matn.SearchOptions{MatchAll: true})
	if !reflect.DeepEqual(gotHits, wantHits) {
		t.Errorf("restored header settings mismatch:\ngot:  %+v\nwant: %+v", gotHits, wantHits)
	}
}

func TestWriteToAndReadFromStream(t *testing.T) {
	idx := newShopTestIndex(t)

	var buf bytes.Buffer
	written, err := idx.WriteTo(&buf)
	if err != nil {
		t.Fatalf("WriteTo failed: %v", err)
	}
	if written != int64(buf.Len()) {
		t.Fatalf("WriteTo reported %d bytes, buffer has %d", written, buf.Len())
	}

	restored, err := matn.ReadFrom(&buf)
	if err != nil {
		t.Fatalf("ReadFrom failed: %v", err)
	}
	if restored.Count() != idx.Count() {
		t.Fatalf("Count() = %d, want %d", restored.Count(), idx.Count())
	}

	got := restored.Search("موبایل سامسنگ", nil)
	want := idx.Search("موبایل سامسنگ", nil)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stream round-trip hits mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}

	// Indexes created via ReadFrom have no bound file path until SaveTo is used.
	if err := restored.Save(); !errors.Is(err, matn.ErrNoPath) {
		t.Errorf("Save() on stream-loaded index = %v, want ErrNoPath", err)
	}
}

func TestPersistenceErrors(t *testing.T) {
	dir := t.TempDir()

	if err := matn.New().Save(); !errors.Is(err, matn.ErrNoPath) {
		t.Errorf("New().Save() = %v, want ErrNoPath", err)
	}
	if err := matn.New().SaveTo(""); !errors.Is(err, matn.ErrNoPath) {
		t.Errorf("SaveTo(\"\") = %v, want ErrNoPath", err)
	}
	if _, err := matn.Open(""); !errors.Is(err, matn.ErrNoPath) {
		t.Errorf("Open(\"\") = %v, want ErrNoPath", err)
	}

	// Non-MATN file returns ErrInvalidFormat.
	invalidPath := filepath.Join(dir, "not_matn.idx")
	if err := os.WriteFile(invalidPath, []byte("plain text file"), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if _, err := matn.Open(invalidPath); !errors.Is(err, matn.ErrInvalidFormat) {
		t.Errorf("Open(invalid) = %v, want ErrInvalidFormat", err)
	}

	// Corrupted MATN file returns ErrCorruptIndex.
	corruptPath := filepath.Join(dir, "corrupt.idx")
	idx := newShopTestIndex(t)
	if err := idx.SaveTo(corruptPath); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}
	raw, err := os.ReadFile(corruptPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	raw[len(raw)-2] ^= 0x55
	if err := os.WriteFile(corruptPath, raw, 0o600); err != nil {
		t.Fatalf("WriteFile(corrupt) failed: %v", err)
	}
	if _, err := matn.Open(corruptPath); !errors.Is(err, matn.ErrCorruptIndex) {
		t.Errorf("Open(corrupt) = %v, want ErrCorruptIndex", err)
	}
}

func TestConcurrentSearchDuringSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.idx")
	idx, err := matn.Open(path, matn.WithFieldWeights(map[string]float64{"title": 3.0, "category": 2.0}))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	for i := 0; i < 50; i++ {
		_ = idx.AddFields(fmt.Sprintf("p-%d", i), map[string]string{
			"title":    fmt.Sprintf("گوشی موبایل سامسونگ مدل %d", i),
			"category": "گوشی موبایل",
		})
	}

	var wg sync.WaitGroup
	// Concurrent savers.
	for s := 0; s < 2; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				if err := idx.Save(); err != nil {
					t.Errorf("concurrent Save failed: %v", err)
				}
			}
		}()
	}

	// Concurrent readers.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = idx.Search("گوشي سامسنگ", nil)
				_ = idx.Suggest("سا", 5)
			}
		}()
	}

	// Concurrent writer.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = idx.AddFields(fmt.Sprintf("p-%d", i), map[string]string{
				"title":    fmt.Sprintf("گوشی موبایل شیائومی مدل %d", i),
				"category": "گوشی موبایل",
			})
		}
	}()

	wg.Wait()
}

func BenchmarkSave10k(b *testing.B) {
	idx := newBenchMultiFieldIndex10k()
	path := filepath.Join(b.TempDir(), "bench10k.idx")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := idx.SaveTo(path); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()

	if info, err := os.Stat(path); err == nil {
		b.ReportMetric(float64(info.Size())/1024.0, "KB/file")
	}
}

func BenchmarkOpen10k(b *testing.B) {
	idx := newBenchMultiFieldIndex10k()
	path := filepath.Join(b.TempDir(), "bench10k.idx")
	if err := idx.SaveTo(path); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		loaded, err := matn.Open(path)
		if err != nil {
			b.Fatal(err)
		}
		if loaded.Count() != 10_000 {
			b.Fatalf("unexpected count %d", loaded.Count())
		}
	}
}
