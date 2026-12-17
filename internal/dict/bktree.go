package dict

import "sort"

// FuzzyMatch represents a dictionary term matched within a target edit distance.
type FuzzyMatch struct {
	Term     string
	Distance int
}

type bkNode struct {
	term     string
	runes    []rune
	active   bool
	children map[int]*bkNode
}

// BKTree is a Burkhard-Keller metric tree for fast Levenshtein fuzzy lookups.
// It is not concurrency-safe on its own; callers must synchronize access.
type BKTree struct {
	root *bkNode
}

// NewBKTree creates an empty BKTree.
func NewBKTree() *BKTree {
	return &BKTree{}
}

// Add inserts term into the tree, or reactivates it if it was previously removed.
func (t *BKTree) Add(term string) {
	if term == "" {
		return
	}

	runes := []rune(term)
	if t.root == nil {
		t.root = &bkNode{
			term:   term,
			runes:  runes,
			active: true,
		}
		return
	}

	curr := t.root
	for {
		d := levenshteinRunes(runes, curr.runes)
		if d == 0 {
			curr.active = true
			return
		}

		if curr.children == nil {
			curr.children = make(map[int]*bkNode)
		}
		next, ok := curr.children[d]
		if !ok {
			curr.children[d] = &bkNode{
				term:   term,
				runes:  runes,
				active: true,
			}
			return
		}
		curr = next
	}
}

// Remove lazily marks term as inactive without rebuilding the tree structure.
func (t *BKTree) Remove(term string) {
	if t.root == nil || term == "" {
		return
	}

	runes := []rune(term)
	curr := t.root
	for curr != nil {
		d := levenshteinRunes(runes, curr.runes)
		if d == 0 {
			curr.active = false
			return
		}
		curr = curr.children[d]
	}
}

// Search returns all active terms within maxDist Levenshtein edits of query.
// Results are sorted by ascending edit distance, breaking ties lexicographically.
// If maxResults > 0, the returned slice is capped at maxResults entries.
func (t *BKTree) Search(query string, maxDist, maxResults int) []FuzzyMatch {
	if t.root == nil || query == "" || maxDist < 0 {
		return nil
	}

	qRunes := []rune(query)
	var matches []FuzzyMatch

	// Iterative DFS avoids recursion overhead on deep trees.
	stack := []*bkNode{t.root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		d := levenshteinRunes(qRunes, node.runes)
		if d <= maxDist && node.active {
			matches = append(matches, FuzzyMatch{
				Term:     node.term,
				Distance: d,
			})
		}

		low := d - maxDist
		if low < 1 {
			low = 1
		}
		high := d + maxDist

		for edgeDist, child := range node.children {
			if edgeDist >= low && edgeDist <= high {
				stack = append(stack, child)
			}
		}
	}

	if len(matches) == 0 {
		return nil
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Distance == matches[j].Distance {
			return matches[i].Term < matches[j].Term
		}
		return matches[i].Distance < matches[j].Distance
	})

	if maxResults > 0 && len(matches) > maxResults {
		matches = matches[:maxResults]
	}
	return matches
}
