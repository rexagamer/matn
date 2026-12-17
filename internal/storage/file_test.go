package storage

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSaveAndLoadFileAtomicOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shop.idx")

	first := sampleSnapshot()
	if err := SaveFile(path, first); err != nil {
		t.Fatalf("SaveFile(first) failed: %v", err)
	}

	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile(first) failed: %v", err)
	}
	if !reflect.DeepEqual(got, first) {
		t.Fatalf("first round-trip mismatch:\ngot:  %+v\nwant: %+v", got, first)
	}

	// Atomically overwrite with an updated multi-field snapshot.
	second := &Snapshot{
		BM25K1:           1.4,
		BM25B:            0.6,
		DisableStopwords: false,
		TotalTokens:      3,
		Fields: []FieldSchema{
			{Name: DefaultFieldName, Weight: DefaultFieldWeight, TotalTokens: 3},
		},
		Docs: []DocRecord{
			{
				ExternalID:   "only-doc",
				FieldLengths: []FieldLen{{FieldID: 0, Length: 3}},
			},
		},
		Terms: []TermRecord{
			{
				Term: "ایفون",
				Postings: []FieldPosting{
					{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 1}}},
				},
			},
		},
	}
	if err := SaveFile(path, second); err != nil {
		t.Fatalf("SaveFile(second) failed: %v", err)
	}

	gotSecond, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile(second) failed: %v", err)
	}
	if !reflect.DeepEqual(gotSecond, second) {
		t.Fatalf("second round-trip mismatch:\ngot:  %+v\nwant: %+v", gotSecond, second)
	}

	// Ensure no stray temporary files remain after atomic saves.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".matn-") {
			t.Errorf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestLoadFileMissingAndCorrupt(t *testing.T) {
	dir := t.TempDir()

	// Missing file must preserve os.ErrNotExist for matn.Open semantics.
	if _, err := LoadFile(filepath.Join(dir, "missing.idx")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("LoadFile(missing) error = %v, want os.ErrNotExist", err)
	}

	// Corrupting a single byte on disk must trigger ErrCorruptData.
	path := filepath.Join(dir, "corrupt.idx")
	if err := SaveFile(path, sampleSnapshot()); err != nil {
		t.Fatalf("SaveFile failed: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	raw[len(raw)-1] ^= 0xFF
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if _, err := LoadFile(path); !errors.Is(err, ErrCorruptData) {
		t.Errorf("LoadFile(corrupt) error = %v, want ErrCorruptData", err)
	}
}

func TestSaveFileMissingDirectory(t *testing.T) {
	badPath := filepath.Join(t.TempDir(), "no-such-dir", "shop.idx")
	if err := SaveFile(badPath, sampleSnapshot()); err == nil {
		t.Errorf("expected error when saving into a non-existent directory")
	}
}
