// Command shop demonstrates indexing and searching a Persian/English product catalog with matn.
package main

import (
	"fmt"
	"log"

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

	queries := []string{
		"گوشي سامسونگ",        // Arabic Yeh variant
		"ایفون15",             // Alef without madda + attached digits
		"قاب گوشی ها",         // Space instead of ZWNJ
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

	// Demonstrate strict AND search.
	fmt.Println(`Strict AND query: "گوشی سامسونگ"`)
	andHits := idx.Search("گوشی سامسونگ", &matn.SearchOptions{MatchAll: true})
	for _, h := range andHits {
		fmt.Printf("  [%s] (score: %.3f) -> %s\n", h.ID, h.Score, products[h.ID])
	}
}
