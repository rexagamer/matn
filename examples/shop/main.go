// Command shop demonstrates indexing, typo-tolerant search, search-as-you-type,
// autocomplete suggestions, and binary .idx persistence on a Persian/English
// product catalog with matn.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/rexagamer/matn"
)

func main() {
	idx := matn.New()

	products := map[string]string{
		"101": "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت",
		"102": "گوشی موبایل اپل آیفون ۱۵ پرومکس حافظه ۵۱۲ گیگ",
		"103": "قاب سیلیکونی اصلی گوشی‌های سامسونگ گلکسی S24",
		"104": "هندزفری بلوتوثی اپل ایرپادز پرو نسل ۲",
		"105": "شارژر دیواری فست شارژ ۲۵ وات سامسونگ",
		"106": "لپ‌تاپ اپل مک‌بوک ایر M3 مناسب برنامه‌نویسی",
	}

	for id, title := range products {
		if err := idx.Add(id, title); err != nil {
			log.Fatalf("failed to index product %s: %v", id, err)
		}
	}

	fmt.Printf("Indexed products: %d\n\n", idx.Count())

	// Demonstrate autocomplete suggestions.
	for _, prefix := range []string{"سا", "گ", "م"} {
		fmt.Printf("Suggest(%q) -> %v\n", prefix, idx.Suggest(prefix, 5))
	}
	fmt.Println()

	queries := []string{
		"گوشي سامسنگ",         // Arabic Yeh + 1-edit typo
		"گیکابای",             // 2-edit typo on a 7-rune query term
		"گوشی سامس",           // Search-as-you-type prefix on the last term
		"ایفون15",             // Alef without madda + attached digits
		"برنامه نویسی مک بوک", // Spaces instead of ZWNJ
	}

	for _, q := range queries {
		fmt.Printf("Query: %q\n", q)
		hits := idx.Search(q, &matn.SearchOptions{Limit: 3})
		for _, h := range hits {
			fmt.Printf("  [%s] (score: %.3f) -> %s\n", h.ID, h.Score, products[h.ID])
		}
		fmt.Println()
	}

	// Demonstrate strict AND search combined with prefix expansion.
	fmt.Println(`AND + prefix query: "گوشی سامس"`)
	andHits := idx.Search("گوشی سامس", &matn.SearchOptions{MatchAll: true})
	for _, h := range andHits {
		fmt.Printf("  [%s] (score: %.3f) -> %s\n", h.ID, h.Score, products[h.ID])
	}
	fmt.Println()

	// Demonstrate crash-safe binary persistence (.idx) in a temporary directory.
	tmpDir, err := os.MkdirTemp("", "matn-shop-*")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	idxPath := filepath.Join(tmpDir, "shop.idx")
	if err := idx.SaveTo(idxPath); err != nil {
		log.Fatal(err)
	}

	info, err := os.Stat(idxPath)
	if err != nil {
		log.Fatal(err)
	}

	reloaded, err := matn.Open(idxPath)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Saved & reloaded %d products from shop.idx (%d bytes)\n", reloaded.Count(), info.Size())
}
