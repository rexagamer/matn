// Package dict implements rune-aware term dictionaries for fuzzy matching
// and prefix/autocomplete lookups.
package dict

// Levenshtein returns the rune-based Levenshtein edit distance between a and b.
// Operating on runes rather than raw bytes ensures multi-byte UTF-8 characters
// (such as Persian letters) are counted as single characters.
func Levenshtein(a, b string) int {
	if a == b {
		return 0
	}
	return levenshteinRunes([]rune(a), []rune(b))
}

// levenshteinRunes computes the Levenshtein distance between two rune slices
// using two-row dynamic programming with O(min(len(a), len(b))) space.
func levenshteinRunes(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}

	// Ensure b is the shorter slice to minimize memory allocation.
	if len(a) < len(b) {
		a, b = b, a
	}

	n := len(b)
	prev := make([]int, n+1)
	curr := make([]int, n+1)

	for j := 0; j <= n; j++ {
		prev[j] = j
	}

	for i := 1; i <= len(a); i++ {
		curr[0] = i
		ai := a[i-1]

		for j := 1; j <= n; j++ {
			cost := 1
			if ai == b[j-1] {
				cost = 0
			}

			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost

			minVal := del
			if ins < minVal {
				minVal = ins
			}
			if sub < minVal {
				minVal = sub
			}
			curr[j] = minVal
		}

		prev, curr = curr, prev
	}

	return prev[n]
}
