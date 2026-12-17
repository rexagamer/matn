package dict

import (
	"reflect"
	"testing"
)

func TestTriePrefixSearchAndRanking(t *testing.T) {
	tr := NewTrie()
	tr.SetDocFreq("سامسونگ", 42)
	tr.SetDocFreq("سامسونايت", 5)
	tr.SetDocFreq("ساعت", 18)
	tr.SetDocFreq("ساختمان", 18)

	got := tr.PrefixSearch("سام", 5)
	want := []PrefixMatch{
		{Term: "سامسونگ", DocFreq: 42},
		{Term: "سامسونايت", DocFreq: 5},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PrefixSearch(\"سام\") = %+v, want %+v", got, want)
	}

	// Equal DocFreq values must break ties lexicographically.
	tied := tr.PrefixSearch("سا", 2)
	if len(tied) != 2 || tied[0].Term != "سامسونگ" || tied[1].Term != "ساختمان" {
		t.Errorf("PrefixSearch(\"سا\", 2) = %+v, want سامسونگ then ساختمان", tied)
	}

	// Non-existent prefix returns nil.
	if miss := tr.PrefixSearch("لنوو", 5); miss != nil {
		t.Errorf("expected nil for missing prefix, got %+v", miss)
	}
}

func TestTrieDeleteAndPrune(t *testing.T) {
	tr := NewTrie()
	tr.SetDocFreq("گوشی", 10)
	tr.SetDocFreq("گوشواره", 3)

	// Removing a prefix term must preserve longer descendants.
	tr.SetDocFreq("گوشی", 0)
	got := tr.PrefixSearch("گوش", 5)
	want := []PrefixMatch{{Term: "گوشواره", DocFreq: 3}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after deleting prefix term, got %+v, want %+v", got, want)
	}

	// Removing all terms must prune branches all the way back to the root.
	tr.SetDocFreq("گوشواره", 0)
	if len(tr.root.children) != 0 {
		t.Errorf("expected empty root children after pruning, got %d", len(tr.root.children))
	}
}
