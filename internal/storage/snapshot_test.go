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
		TotalTokens:      9,
		Docs: []DocRecord{
			{ExternalID: "prod-101", Length: 5},
			{ExternalID: "prod-102", Length: 4},
		},
		Terms: []TermRecord{
			{
				Term: "s24",
				Postings: []Posting{
					{DocID: 0, TF: 1},
				},
			},
			{
				Term: "سامسونگ",
				Postings: []Posting{
					{DocID: 0, TF: 2},
					{DocID: 1, TF: 1},
				},
			},
			{
				Term: "گوشی",
				Postings: []Posting{
					{DocID: 0, TF: 1},
					{DocID: 1, TF: 1},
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
			name: "bilingual_populated_snapshot",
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

	t.Run("unsupported_version", func(t *testing.T) {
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

	// Single bit flips in header (BM25K1), payload, and trailing checksum.
	flipOffsets := []int{8, HeaderSize + 3, len(base) - 1}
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

func TestSnapshotTotalTokensMismatch(t *testing.T) {
	snap := sampleSnapshot()
	snap.TotalTokens = 999 // Does not equal sum of doc lengths (9).

	var buf bytes.Buffer
	if _, err := Write(&buf, snap); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if _, err := Read(bytes.NewReader(buf.Bytes())); !errors.Is(err, ErrCorruptData) {
		t.Errorf("expected ErrCorruptData for TotalTokens mismatch, got %v", err)
	}
}
