package dict

import "testing"

func TestLevenshtein(t *testing.T) {
	tests := []struct {
		name string
		a    string
		b    string
		want int
	}{
		{name: "identical_persian", a: "سامسونگ", b: "سامسونگ", want: 0},
		{name: "both_empty", a: "", b: "", want: 0},
		{name: "one_empty_persian", a: "گوشی", b: "", want: 4},
		{name: "single_deletion_persian", a: "سامسنگ", b: "سامسونگ", want: 1},
		{name: "single_substitution_persian", a: "برنامهنویصی", b: "برنامهنویسی", want: 1},
		{name: "single_insertion_persian", a: "ایفون", b: "ایفوون", want: 1},
		{name: "two_edits_persian", a: "پلیستشن", b: "پلیستیشن", want: 1},
		{name: "transposition_counts_as_two", a: "موبایل", b: "مبوایل", want: 2},
		{name: "ascii_classic", a: "kitten", b: "sitting", want: 3},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Levenshtein(tc.a, tc.b); got != tc.want {
				t.Errorf("Levenshtein(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
			}
			// Verify symmetry property required by metric trees.
			if rev := Levenshtein(tc.b, tc.a); rev != tc.want {
				t.Errorf("Levenshtein(%q, %q) = %d, want %d (symmetry)", tc.b, tc.a, rev, tc.want)
			}
		})
	}
}

func BenchmarkLevenshteinPersian(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = Levenshtein("سامسنگ", "سامسونگ")
	}
}
