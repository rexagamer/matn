package storage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"testing"
)

func TestFieldPostingsRoundTripAndCompression(t *testing.T) {
	tests := []struct {
		name       string
		docCount   uint32
		fieldCount int
		postings   []FieldPosting
	}{
		{
			name:       "empty_field_postings",
			docCount:   10,
			fieldCount: 3,
			postings:   nil,
		},
		{
			name:       "single_doc_single_field",
			docCount:   1,
			fieldCount: 1,
			postings: []FieldPosting{
				{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 2}}},
			},
		},
		{
			name:       "sparse_large_deltas_and_max_field_id",
			docCount:   2_000_000,
			fieldCount: MaxFields,
			postings: []FieldPosting{
				{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 1}, {FieldID: 255, TF: 4}}},
				{DocID: 5000, Fields: []FieldTF{{FieldID: 12, TF: 2}}},
				{DocID: 1_500_000, Fields: []FieldTF{{FieldID: 3, TF: 1}, {FieldID: 255, TF: 9}}},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteFieldPostings(&buf, tc.postings, tc.fieldCount); err != nil {
				t.Fatalf("WriteFieldPostings failed: %v", err)
			}
			got, err := ReadFieldPostings(bytes.NewReader(buf.Bytes()), tc.docCount, tc.fieldCount)
			if err != nil {
				t.Fatalf("ReadFieldPostings failed: %v", err)
			}
			if !reflect.DeepEqual(got, tc.postings) {
				t.Errorf("ReadFieldPostings = %+v, want %+v", got, tc.postings)
			}
		})
	}

	// Verify multi-field Delta + Varint shrinks dense postings well below fixed-width storage.
	dense := make([]FieldPosting, 1000)
	for i := range dense {
		dense[i] = FieldPosting{
			DocID: uint32(i * 3),
			Fields: []FieldTF{
				{FieldID: 0, TF: uint32(1 + i%5)},
				{FieldID: 2, TF: uint32(1 + i%3)},
			},
		}
	}
	var buf bytes.Buffer
	if err := WriteFieldPostings(&buf, dense, 3); err != nil {
		t.Fatalf("WriteFieldPostings(dense) failed: %v", err)
	}
	rawBytes := len(dense) * (4 + 4 + 2*(1+4))
	if buf.Len() >= rawBytes/2 {
		t.Errorf("expected strong compression: encoded=%d bytes, raw=%d bytes", buf.Len(), rawBytes)
	}

	got, err := ReadFieldPostings(bytes.NewReader(buf.Bytes()), 4000, 3)
	if err != nil {
		t.Fatalf("ReadFieldPostings(dense) failed: %v", err)
	}
	if !reflect.DeepEqual(got, dense) {
		t.Errorf("dense field postings round-trip mismatch")
	}
}

func TestWriteFieldPostingsValidation(t *testing.T) {
	var buf bytes.Buffer

	cases := []struct {
		name       string
		fieldCount int
		postings   []FieldPosting
	}{
		{
			name:       "zero_field_count_with_postings",
			fieldCount: 0,
			postings:   []FieldPosting{{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 1}}}},
		},
		{
			name:       "field_count_above_max",
			fieldCount: MaxFields + 1,
			postings:   nil,
		},
		{
			name:       "duplicate_doc_id",
			fieldCount: 2,
			postings: []FieldPosting{
				{DocID: 5, Fields: []FieldTF{{FieldID: 0, TF: 1}}},
				{DocID: 5, Fields: []FieldTF{{FieldID: 0, TF: 1}}},
			},
		},
		{
			name:       "unsorted_doc_ids",
			fieldCount: 2,
			postings: []FieldPosting{
				{DocID: 5, Fields: []FieldTF{{FieldID: 0, TF: 1}}},
				{DocID: 2, Fields: []FieldTF{{FieldID: 0, TF: 1}}},
			},
		},
		{
			name:       "empty_fields_slice",
			fieldCount: 2,
			postings:   []FieldPosting{{DocID: 0, Fields: nil}},
		},
		{
			name:       "field_id_out_of_range",
			fieldCount: 2,
			postings:   []FieldPosting{{DocID: 0, Fields: []FieldTF{{FieldID: 2, TF: 1}}}},
		},
		{
			name:       "duplicate_field_id",
			fieldCount: 3,
			postings: []FieldPosting{
				{DocID: 0, Fields: []FieldTF{{FieldID: 1, TF: 1}, {FieldID: 1, TF: 2}}},
			},
		},
		{
			name:       "unsorted_field_ids",
			fieldCount: 3,
			postings: []FieldPosting{
				{DocID: 0, Fields: []FieldTF{{FieldID: 2, TF: 1}, {FieldID: 0, TF: 1}}},
			},
		},
		{
			name:       "zero_tf",
			fieldCount: 2,
			postings:   []FieldPosting{{DocID: 0, Fields: []FieldTF{{FieldID: 0, TF: 0}}}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			if err := WriteFieldPostings(&buf, tc.postings, tc.fieldCount); err == nil {
				t.Errorf("WriteFieldPostings(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func TestReadFieldPostingsCorruptInputs(t *testing.T) {
	varintBytes := func(vals ...uint64) []byte {
		var buf bytes.Buffer
		var tmp [binary.MaxVarintLen64]byte
		for _, v := range vals {
			n := binary.PutUvarint(tmp[:], v)
			buf.Write(tmp[:n])
		}
		return buf.Bytes()
	}

	tests := []struct {
		name       string
		raw        []byte
		docCount   uint32
		fieldCount int
	}{
		{
			name:       "df_exceeds_doc_count",
			raw:        varintBytes(11),
			docCount:   10,
			fieldCount: 2,
		},
		{
			name:       "non_empty_postings_with_zero_fields",
			raw:        varintBytes(1, 0, 1),
			docCount:   10,
			fieldCount: 0,
		},
		{
			name:       "doc_id_out_of_range",
			raw:        append(varintBytes(1, 10, 1), 0, 1),
			docCount:   10,
			fieldCount: 2,
		},
		{
			name:       "zero_delta_after_first",
			raw:        append(append(varintBytes(2, 1, 1), 0, 1), append(varintBytes(0, 1), 0, 1)...),
			docCount:   10,
			fieldCount: 2,
		},
		{
			name:       "zero_field_entry_count",
			raw:        varintBytes(1, 0, 0),
			docCount:   10,
			fieldCount: 2,
		},
		{
			name:       "field_id_out_of_range",
			raw:        append(varintBytes(1, 0, 1), 2, 1),
			docCount:   10,
			fieldCount: 2,
		},
		{
			name:       "non_ascending_field_ids",
			raw:        append(varintBytes(1, 0, 2), 1, 1, 1, 2),
			docCount:   10,
			fieldCount: 3,
		},
		{
			name:       "zero_tf",
			raw:        append(varintBytes(1, 0, 1), 0, 0),
			docCount:   10,
			fieldCount: 2,
		},
		{
			name:       "truncated_stream",
			raw:        append(varintBytes(1, 0, 2), 0, 1),
			docCount:   10,
			fieldCount: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadFieldPostings(bytes.NewReader(tc.raw), tc.docCount, tc.fieldCount)
			if !errors.Is(err, ErrCorruptData) {
				t.Errorf("ReadFieldPostings(%s) error = %v, want ErrCorruptData", tc.name, err)
			}
		})
	}
}

func BenchmarkWriteReadFieldPostings10k(b *testing.B) {
	postings := make([]FieldPosting, 10_000)
	for i := range postings {
		postings[i] = FieldPosting{
			DocID: uint32(i * 2),
			Fields: []FieldTF{
				{FieldID: 0, TF: uint32(1 + i%3)},
				{FieldID: 1, TF: uint32(1 + i%2)},
			},
		}
	}

	var buf bytes.Buffer
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := WriteFieldPostings(&buf, postings, 3); err != nil {
			b.Fatal(err)
		}
		if _, err := ReadFieldPostings(bytes.NewReader(buf.Bytes()), 25_000, 3); err != nil {
			b.Fatal(err)
		}
	}
}
