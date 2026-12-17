// Command shop demonstrates multi-field BM25F ranking, typo-tolerant search,
// search-as-you-type, autocomplete suggestions, and binary .idx v2 persistence
// on a Persian/English product catalog with matn.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/rexagamer/matn"
)

type product struct {
	title       string
	category    string
	description string
}

func main() {
	idx := matn.New(matn.WithFieldWeights(map[string]float64{
		"title":       3.0,
		"category":    2.5,
		"description": 1.0,
	}))

	products := map[string]product{
		"101": {
			title:       "گوشی موبایل سامسونگ گلکسی S24 اولترا 256 گیگابایت",
			category:    "گوشی موبایل",
			description: "پرچمدار سامسونگ با نمایشگر امولد و قلم استایلوس",
		},
		"102": {
			title:       "گوشی موبایل اپل آیفون ۱۵ پرومکس حافظه ۵۱۲ گیگ",
			category:    "گوشی موبایل",
			description: "بدنه تیتانیوم با تراشه A17 پرو",
		},
		"103": {
			title:       "قاب سیلیکونی اصلی گوشی‌های سامسونگ گلکسی S24",
			category:    "لوازم جانبی موبایل",
			description: "محافظ ضد ضربه سیلیکونی مناسب گوشی سامسونگ",
		},
		"104": {
			title:       "هندزفری بلوتوثی اپل ایرپادز پرو نسل ۲",
			category:    "لوازم جانبی موبایل",
			description: "حذف نویز فعال و شارژ بی‌سیم",
		},
		"105": {
			title:       "شارژر دیواری فست شارژ ۲۵ وات سامسونگ",
			category:    "لوازم جانبی موبایل",
			description: "شارژ سریع مناسب انواع گوشی سامسونگ",
		},
		"106": {
			title:       "لپ‌تاپ اپل مک‌بوک ایر M3",
			category:    "لپ‌تاپ",
			description: "سبک و سریع مناسب برنامه‌نویسی و طراحی",
		},
	}

	for id, p := range products {
		err := idx.AddFields(id, map[string]string{
			"title":       p.title,
			"category":    p.category,
			"description": p.description,
		})
		if err != nil {
			log.Fatalf("failed to index product %s: %v", id, err)
		}
	}

	fmt.Printf("Indexed products: %d (weights: %v)\n\n", idx.Count(), idx.FieldWeights())

	// Demonstrate autocomplete suggestions.
	for _, prefix := range []string{"سا", "گ", "م"} {
		fmt.Printf("Suggest(%q) -> %v\n", prefix, idx.Suggest(prefix, 5))
	}
	fmt.Println()

	queries := []string{
		"گوشي سامسنگ",         // Arabic Yeh + 1-edit typo (101 now outranks 103)
		"گوشی سامس",           // Search-as-you-type prefix on the last term
		"ایفون15",             // Alef without madda + attached digits
		"برنامه نویسی مک بوک", // Spaces instead of ZWNJ across title + description
	}

	for _, q := range queries {
		fmt.Printf("Query: %q\n", q)
		hits := idx.Search(q, &matn.SearchOptions{Limit: 3})
		for _, h := range hits {
			p := products[h.ID]
			fmt.Printf("  [%s] (score: %.3f) [%s] -> %s\n", h.ID, h.Score, p.category, p.title)
		}
		fmt.Println()
	}

	// Demonstrate field-scoped search.
	fmt.Println(`Category-scoped query: "گوشی" (fields: ["category"])`)
	catHits := idx.Search("گوشی", &matn.SearchOptions{Fields: []string{"category"}})
	for _, h := range catHits {
		fmt.Printf("  [%s] (score: %.3f) -> %s\n", h.ID, h.Score, products[h.ID].title)
	}
	fmt.Println()

	// Demonstrate crash-safe binary v2 persistence (.idx) in a temporary directory.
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
	fmt.Printf("Saved & reloaded %d multi-field products from shop.idx (%d bytes)\n", reloaded.Count(), info.Size())
}
