package storage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"
)

func sampleSnapshot() *Snapshot {
	return &Snapshot{
		BM25K1:           1.2,
		BM25B:            0.75,
		DisableStopwords: true,
		TotalTokens:      13,
		Fields: []FieldSchema{
			{Name: "title", Weight: 3.0, TotalTokens: 7},
			{Name: "category", Weight: 2.5, TotalTokens: 4},
			{Name: "description", Weight: 1.0, TotalTokens: 2},
		},
		Docs: []DocRecord{
			{
				ExternalID: "prod-101",
				FieldLengths: []FieldLen{
					{FieldID: 0, Length: 4},
					{FieldID: 1, Length: 2},
					{FieldID: 2, Length: 2},
				},
			},
			{
				ExternalID: "prod-102",
				FieldLengths: []FieldLen{
					{FieldID: 0, Length: 3},
					{FieldID: 1, Length: 2},
				},
			},
		},
		Terms: []TermRecord{
			{
				Term: "s24",
				Postings: []FieldPosting{
					{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 1}, {FieldID: 2, TF: 1}}},
				},
			},
			{
				Term: "سامسونگ",
				Postings: []FieldPosting{
					{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 1}, {FieldID: 2, TF: 1}}},
					{DocID: 1, Fields: []FieldTF{{FieldID: 0, TF: 1}}},
				},
			},
			{
				Term: "گوشی",
				Postings: []FieldPosting{
					{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 1}, {FieldID: 1, TF: 1}}},
					{DocID: 1, Fields: []FieldTF{{FieldID: 0, TF: 1}, {FieldID: 1, TF: 1}}},
				},
			},
		},
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		snap *Snapshot
	}{
		{
			name: "multi_field_bilingual_snapshot",
			snap: sampleSnapshot(),
		},
		{
			name: "empty_snapshot",
			snap: &Snapshot{
				BM25K1:           1.5,
				BM25B:            0.5,
				DisableStopwords: false,
				TotalTokens:      0,
			},
		},
		{
			name: "empty_docs_with_configured_field_schema",
			snap: &Snapshot{
				BM25K1:      1.2,
				BM25B:       0.75,
				TotalTokens: 0,
				Fields: []FieldSchema{
					{Name: "title", Weight: 3.0, TotalTokens: 0},
					{Name: "category", Weight: 2.0, TotalTokens: 0},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			written, err := Write(&buf, tc.snap)
			if err != nil {
				t.Fatalf("Write failed: %v", err)
			}
			if written != int64(buf.Len()) {
				t.Errorf("Write returned %d bytes, buffer has %d bytes", written, buf.Len())
			}

			got, err := Read(bytes.NewReader(buf.Bytes()))
			if err != nil {
				t.Fatalf("Read failed: %v", err)
			}
			if !reflect.DeepEqual(got, tc.snap) {
				t.Errorf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, tc.snap)
			}
		})
	}
}

func TestSnapshotHeaderErrors(t *testing.T) {
	var valid bytes.Buffer
	if _, err := Write(&valid, sampleSnapshot()); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	base := valid.Bytes()

	t.Run("empty_stream", func(t *testing.T) {
		if _, err := Read(bytes.NewReader(nil)); !errors.Is(err, ErrInvalidFormat) {
			t.Errorf("got %v, want ErrInvalidFormat", err)
		}
	})

	t.Run("bad_magic", func(t *testing.T) {
		bad := append([]byte(nil), base...)
		bad[0] = 'X'
		if _, err := Read(bytes.NewReader(bad)); !errors.Is(err, ErrInvalidFormat) {
			t.Errorf("got %v, want ErrInvalidFormat", err)
		}
	})

	t.Run("v1_rejected_as_unsupported_version", func(t *testing.T) {
		bad := append([]byte(nil), base...)
		binary.LittleEndian.PutUint16(bad[4:6], 1)
		if _, err := Read(bytes.NewReader(bad)); !errors.Is(err, ErrUnsupportedVersion) {
			t.Errorf("got %v, want ErrUnsupportedVersion", err)
		}
	})

	t.Run("future_version_rejected", func(t *testing.T) {
		bad := append([]byte(nil), base...)
		binary.LittleEndian.PutUint16(bad[4:6], FormatVersion+1)
		if _, err := Read(bytes.NewReader(bad)); !errors.Is(err, ErrUnsupportedVersion) {
			t.Errorf("got %v, want ErrUnsupportedVersion", err)
		}
	})

	t.Run("unknown_flags", func(t *testing.T) {
		bad := append([]byte(nil), base...)
		binary.LittleEndian.PutUint16(bad[6:8], 1<<5)
		if _, err := Read(bytes.NewReader(bad)); !errors.Is(err, ErrCorruptData) {
			t.Errorf("got %v, want ErrCorruptData", err)
		}
	})
}

func TestSnapshotIntegrityCorruptionAndTruncation(t *testing.T) {
	var valid bytes.Buffer
	if _, err := Write(&valid, sampleSnapshot()); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	base := valid.Bytes()

	// Single bit flips in header (BM25K1), field/doc payload, and trailing checksum.
	flipOffsets := []int{8, HeaderSize + 3, len(base) / 2, len(base) - 1}
	for _, off := range flipOffsets {
		corrupt := append([]byte(nil), base...)
		corrupt[off] ^= 0x01
		if _, err := Read(bytes.NewReader(corrupt)); !errors.Is(err, ErrCorruptData) {
			t.Errorf("bit flip at offset %d: got %v, want ErrCorruptData", off, err)
		}
	}

	// Truncations after the 4-byte magic prefix must report ErrCorruptData.
	truncateAt := []int{10, HeaderSize, len(base) - 5, len(base) - 1}
	for _, n := range truncateAt {
		if _, err := Read(bytes.NewReader(base[:n])); !errors.Is(err, ErrCorruptData) {
			t.Errorf("truncated at %d bytes: got %v, want ErrCorruptData", n, err)
		}
	}

	// Trailing garbage bytes after checksum must be rejected.
	withGarbage := append(append([]byte(nil), base...), 0xFF)
	if _, err := Read(bytes.NewReader(withGarbage)); !errors.Is(err, ErrCorruptData) {
		t.Errorf("trailing garbage: got %v, want ErrCorruptData", err)
	}
}

func TestSnapshotTokenAccountingMismatches(t *testing.T) {
	t.Run("header_total_tokens_mismatch", func(t *testing.T) {
		snap := sampleSnapshot()
		snap.TotalTokens = 999 // Does not match sum of field totals (13).

		var buf bytes.Buffer
		if _, err := Write(&buf, snap); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
		if _, err := Read(bytes.NewReader(buf.Bytes())); !errors.Is(err, ErrCorruptData) {
			t.Errorf("got %v, want ErrCorruptData", err)
		}
	})

	t.Run("field_total_tokens_mismatch_against_docs", func(t *testing.T) {
		snap := sampleSnapshot()
		snap.Fields[0].TotalTokens++ // Sum of field totals matches header, but disagrees with docs.
		snap.TotalTokens++

		var buf bytes.Buffer
		if _, err := Write(&buf, snap); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
		if _, err := Read(bytes.NewReader(buf.Bytes())); !errors.Is(err, ErrCorruptData) {
			t.Errorf("got %v, want ErrCorruptData", err)
		}
	})
}

func TestSnapshotWriteValidation(t *testing.T) {
	var buf bytes.Buffer

	t.Run("duplicate_field_names", func(t *testing.T) {
		snap := sampleSnapshot()
		snap.Fields[1].Name = snap.Fields[0].Name
		if _, err := Write(&buf, snap); !errors.Is(err, ErrCorruptData) {
			t.Errorf("got %v, want ErrCorruptData", err)
		}
	})

	t.Run("non_positive_field_weight", func(t *testing.T) {
		snap := sampleSnapshot()
		snap.Fields[0].Weight = 0
		if _, err := Write(&buf, snap); !errors.Is(err, ErrCorruptData) {
			t.Errorf("got %v, want ErrCorruptData", err)
		}
	})
}
