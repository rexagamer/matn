package dict

import (
	"reflect"
	"sort"
	"testing"
)

func TestBKTreeSearchAndLazyRemove(t *testing.T) {
	tree := NewBKTree()
	vocab := []string{"سامسونگ", "گوشی", "موبایل", "ایفون", "گلکسی", "شیائومی"}
	for _, w := range vocab {
		tree.Add(w)
	}

	// Single-edit typo should match the exact dictionary term.
	hits := tree.Search("سامسنگ", 1, 10)
	want := []FuzzyMatch{{Term: "سامسونگ", Distance: 1}}
	if !reflect.DeepEqual(hits, want) {
		t.Fatalf("Search(\"سامسنگ\", 1) = %+v, want %+v", hits, want)
	}

	// Lazy deletion must exclude the term without breaking lookups for its descendants.
	tree.Remove("سامسونگ")
	if hits := tree.Search("سامسنگ", 1, 10); len(hits) != 0 {
		t.Errorf("expected no hits after Remove, got %+v", hits)
	}
	if hits := tree.Search("شیاومی", 1, 10); len(hits) != 1 || hits[0].Term != "شیائومی" {
		t.Errorf("descendant lookup failed after parent removal: got %+v", hits)
	}

	// Re-adding a lazily removed term must reactivate it.
	tree.Add("سامسونگ")
	if hits := tree.Search("سامسنگ", 1, 10); len(hits) != 1 || hits[0].Term != "سامسونگ" {
		t.Errorf("expected reactivated term after re-Add, got %+v", hits)
	}
}

func TestBKTreeMatchesBruteForce(t *testing.T) {
	vocab := []string{
		"سامسونگ", "سامسونايت", "ساعت", "سونی", "سیلیکونی",
		"گوشی", "گوشواره", "گلکسی", "گیگابایت", "موبایل",
		"ایفون", "ایرپادز", "اپل", "شارژر", "شیائومی",
		"samsung", "sony", "apple", "iphone", "galaxy",
	}

	tree := NewBKTree()
	for _, w := range vocab {
		tree.Add(w)
	}

	queries := []string{"سامسنگ", "ایفو", "گوش", "samsng", "galxy", "شیاومی"}
	for _, q := range queries {
		for maxDist := 0; maxDist <= 2; maxDist++ {
			got := tree.Search(q, maxDist, 0)

			// Compute ground truth via linear Levenshtein scan.
			var want []FuzzyMatch
			for _, w := range vocab {
				if d := Levenshtein(q, w); d <= maxDist {
					want = append(want, FuzzyMatch{Term: w, Distance: d})
				}
			}
			sort.Slice(want, func(i, j int) bool {
				if want[i].Distance == want[j].Distance {
					return want[i].Term < want[j].Term
				}
				return want[i].Distance < want[j].Distance
			})

			if !reflect.DeepEqual(got, want) {
				t.Errorf("Search(%q, %d) = %+v, want %+v", q, maxDist, got, want)
			}
		}
	}
}

func TestBKTreeMaxResults(t *testing.T) {
	tree := NewBKTree()
	for _, w := range []string{"cat", "cut", "cot", "bat", "car", "cap"} {
		tree.Add(w)
	}

	// Exact match must appear first, followed by distance-1 matches up to the cap.
	got := tree.Search("cat", 1, 3)
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if got[0].Term != "cat" || got[0].Distance != 0 {
		t.Errorf("first result = %+v, want exact match \"cat\"", got[0])
	}
}
