package dict

import "sort"

// PrefixMatch represents a term sharing a queried prefix along with its
// document frequency for popularity-based ranking.
type PrefixMatch struct {
	Term    string
	DocFreq int
}

type trieNode struct {
	children map[rune]*trieNode
	docFreq  int
	term     string
}

// Trie stores indexed terms along rune paths to support O(len(prefix)) lookups
// and popularity-ordered autocomplete suggestions.
// It is not concurrency-safe on its own; callers must synchronize access.
type Trie struct {
	root *trieNode
}

// NewTrie creates an empty Trie.
func NewTrie() *Trie {
	return &Trie{
		root: &trieNode{},
	}
}

// SetDocFreq inserts or updates the document frequency for term.
// Passing docFreq <= 0 removes term from the trie and prunes unused branches.
func (t *Trie) SetDocFreq(term string, docFreq int) {
	if term == "" {
		return
	}
	if docFreq <= 0 {
		t.delete(term)
		return
	}

	curr := t.root
	for _, r := range term {
		if curr.children == nil {
			curr.children = make(map[rune]*trieNode)
		}
		next, ok := curr.children[r]
		if !ok {
			next = &trieNode{}
			curr.children[r] = next
		}
		curr = next
	}
	curr.docFreq = docFreq
	curr.term = term
}

func (t *Trie) delete(term string) {
	type step struct {
		node *trieNode
		r    rune
	}

	runes := []rune(term)
	path := make([]step, 0, len(runes))
	curr := t.root

	for _, r := range runes {
		if curr.children == nil {
			return
		}
		next, ok := curr.children[r]
		if !ok {
			return
		}
		path = append(path, step{node: curr, r: r})
		curr = next
	}

	curr.docFreq = 0
	curr.term = ""

	// Prune dead branches bottom-up to reclaim memory.
	for i := len(path) - 1; i >= 0; i-- {
		if curr.docFreq > 0 || len(curr.children) > 0 {
			break
		}
		parent := path[i].node
		delete(parent.children, path[i].r)
		curr = parent
	}
}

// PrefixSearch returns up to limit terms starting with prefix, sorted by
// descending DocFreq and breaking ties lexicographically.
// A limit <= 0 returns all matching terms.
func (t *Trie) PrefixSearch(prefix string, limit int) []PrefixMatch {
	if t.root == nil || prefix == "" {
		return nil
	}

	curr := t.root
	for _, r := range prefix {
		if curr.children == nil {
			return nil
		}
		next, ok := curr.children[r]
		if !ok {
			return nil
		}
		curr = next
	}

	var matches []PrefixMatch
	stack := []*trieNode{curr}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if node.docFreq > 0 {
			matches = append(matches, PrefixMatch{
				Term:    node.term,
				DocFreq: node.docFreq,
			})
		}

		for _, child := range node.children {
			stack = append(stack, child)
		}
	}

	if len(matches) == 0 {
		return nil
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].DocFreq == matches[j].DocFreq {
			return matches[i].Term < matches[j].Term
		}
		return matches[i].DocFreq > matches[j].DocFreq
	})

	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	return matches
}
