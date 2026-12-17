package storage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"
)

func TestPostingsRoundTripAndCompression(t *testing.T) {
	tests := []struct {
		name     string
		docCount uint32
		postings []Posting
	}{
		{
			name:     "empty_postings",
			docCount: 10,
			postings: nil,
		},
		{
			name:     "single_doc_zero",
			docCount: 1,
			postings: []Posting{{DocID: 0, TF: 3}},
		},
		{
			name:     "sparse_large_deltas",
			docCount: 2_000_000,
			postings: []Posting{
				{DocID: 0, TF: 1},
				{DocID: 7, TF: 4},
				{DocID: 5000, TF: 2},
				{DocID: 1_500_000, TF: 12},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WritePostings(&buf, tc.postings); err != nil {
				t.Fatalf("WritePostings failed: %v", err)
			}

			got, err := ReadPostings(bytes.NewReader(buf.Bytes()), tc.docCount)
			if err != nil {
				t.Fatalf("ReadPostings failed: %v", err)
			}
			if !reflect.DeepEqual(got, tc.postings) {
				t.Errorf("ReadPostings = %+v, want %+v", got, tc.postings)
			}
		})
	}

	// Verify Delta + Varint shrinks a dense 1,000-doc posting list well below raw 8B/posting.
	dense := make([]Posting, 1000)
	for i := range dense {
		dense[i] = Posting{DocID: uint32(i * 3), TF: uint32(1 + i%5)}
	}
	var buf bytes.Buffer
	if err := WritePostings(&buf, dense); err != nil {
		t.Fatalf("WritePostings(dense) failed: %v", err)
	}
	rawBytes := len(dense) * 8
	if buf.Len() >= rawBytes/3 {
		t.Errorf("expected strong compression: encoded=%d bytes, raw=%d bytes", buf.Len(), rawBytes)
	}

	got, err := ReadPostings(bytes.NewReader(buf.Bytes()), 4000)
	if err != nil {
		t.Fatalf("ReadPostings(dense) failed: %v", err)
	}
	if !reflect.DeepEqual(got, dense) {
		t.Errorf("dense round-trip mismatch")
	}
}

func TestWritePostingsValidation(t *testing.T) {
	var buf bytes.Buffer

	if err := WritePostings(&buf, []Posting{{DocID: 5, TF: 1}, {DocID: 5, TF: 1}}); err == nil {
		t.Errorf("expected error for duplicate DocID")
	}
	if err := WritePostings(&buf, []Posting{{DocID: 5, TF: 1}, {DocID: 2, TF: 1}}); err == nil {
		t.Errorf("expected error for unsorted DocIDs")
	}
	if err := WritePostings(&buf, []Posting{{DocID: 1, TF: 0}}); err == nil {
		t.Errorf("expected error for zero TF")
	}
}

func TestReadPostingsCorruptInputs(t *testing.T) {
	encodeVarints := func(vals ...uint64) []byte {
		var buf bytes.Buffer
		var tmp [binary.MaxVarintLen64]byte
		for _, v := range vals {
			n := binary.PutUvarint(tmp[:], v)
			buf.Write(tmp[:n])
		}
		return buf.Bytes()
	}

	tests := []struct {
		name     string
		raw      []byte
		docCount uint32
	}{
		{
			name:     "df_exceeds_doc_count",
			raw:      encodeVarints(11),
			docCount: 10,
		},
		{
			name:     "doc_id_out_of_range",
			raw:      encodeVarints(1, 10, 1),
			docCount: 10,
		},
		{
			name:     "zero_delta_after_first",
			raw:      encodeVarints(2, 1, 1, 0, 1),
			docCount: 10,
		},
		{
			name:     "zero_tf",
			raw:      encodeVarints(1, 0, 0),
			docCount: 10,
		},
		{
			name:     "truncated_stream",
			raw:      encodeVarints(2, 1, 1),
			docCount: 10,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadPostings(bytes.NewReader(tc.raw), tc.docCount)
			if !errors.Is(err, ErrCorruptData) {
				t.Errorf("ReadPostings(%s) error = %v, want ErrCorruptData", tc.name, err)
			}
		})
	}
}

func BenchmarkWriteReadPostings10k(b *testing.B) {
	postings := make([]Posting, 10_000)
	for i := range postings {
		postings[i] = Posting{DocID: uint32(i * 2), TF: uint32(1 + i%4)}
	}

	var buf bytes.Buffer
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := WritePostings(&buf, postings); err != nil {
			b.Fatal(err)
		}
		if _, err := ReadPostings(bytes.NewReader(buf.Bytes()), 25_000); err != nil {
			b.Fatal(err)
		}
	}
}
