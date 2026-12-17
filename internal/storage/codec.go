package storage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// FieldTF stores a term's frequency inside a specific indexed field.
type FieldTF struct {
	FieldID uint8
	TF      uint32
}

// FieldPosting represents a single compacted document's multi-field term
// occurrences. Fields must be non-empty and sorted by strictly ascending FieldID.
type FieldPosting struct {
	DocID  uint32
	Fields []FieldTF
}

// WriteFieldPostings encodes multi-field postings in v2 format:
// uvarint(df), followed by df entries of
// (uvarint(docIDDelta), uvarint(fieldEntryCount), [fieldID byte, uvarint(tf)]...).
// Postings must have strictly ascending DocIDs, and each posting's Fields slice
// must be non-empty with strictly ascending FieldID values < fieldCount.
func WriteFieldPostings(w io.Writer, postings []FieldPosting, fieldCount int) error {
	if fieldCount < 0 || fieldCount > MaxFields {
		return fmt.Errorf("storage: field count %d out of range [0, %d]", fieldCount, MaxFields)
	}
	if len(postings) > 0 && fieldCount == 0 {
		return errors.New("storage: non-empty postings require at least one field")
	}

	var varBuf [binary.MaxVarintLen64]byte
	var byteBuf [1]byte

	if err := writeUvarint(w, uint64(len(postings)), &varBuf); err != nil {
		return err
	}

	var prevDocID uint32
	for i, p := range postings {
		if i > 0 && p.DocID <= prevDocID {
			return errors.New("storage: field postings must be sorted by strictly ascending DocID")
		}
		if len(p.Fields) == 0 || len(p.Fields) > fieldCount {
			return fmt.Errorf("storage: invalid field entry count %d for docID %d", len(p.Fields), p.DocID)
		}

		delta := p.DocID - prevDocID
		prevDocID = p.DocID

		if err := writeUvarint(w, uint64(delta), &varBuf); err != nil {
			return err
		}
		if err := writeUvarint(w, uint64(len(p.Fields)), &varBuf); err != nil {
			return err
		}

		var prevFieldID uint8
		for j, f := range p.Fields {
			if int(f.FieldID) >= fieldCount {
				return fmt.Errorf("storage: fieldID %d exceeds field count %d", f.FieldID, fieldCount)
			}
			if j > 0 && f.FieldID <= prevFieldID {
				return errors.New("storage: posting fields must be sorted by strictly ascending FieldID")
			}
			if f.TF == 0 {
				return errors.New("storage: posting field term frequency must be positive")
			}
			prevFieldID = f.FieldID

			if err := writeByte(w, f.FieldID, &byteBuf); err != nil {
				return err
			}
			if err := writeUvarint(w, uint64(f.TF), &varBuf); err != nil {
				return err
			}
		}
	}

	return nil
}

// ReadFieldPostings decodes a v2 Delta + Varint compressed multi-field posting
// list from r, validating docCount and fieldCount bounds against malformed data.
func ReadFieldPostings(r io.ByteReader, docCount uint32, fieldCount int) ([]FieldPosting, error) {
	if fieldCount < 0 || fieldCount > MaxFields {
		return nil, fmt.Errorf("%w: invalid field count %d", ErrCorruptData, fieldCount)
	}

	df, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read field posting count: %v", ErrCorruptData, err)
	}
	if df > uint64(docCount) {
		return nil, fmt.Errorf("%w: document frequency %d exceeds doc count %d", ErrCorruptData, df, docCount)
	}
	if df == 0 {
		return nil, nil
	}
	if fieldCount == 0 {
		return nil, fmt.Errorf("%w: non-empty postings with zero fields", ErrCorruptData)
	}

	initCap := int(df)
	if initCap > maxPrealloc {
		initCap = maxPrealloc
	}
	postings := make([]FieldPosting, 0, initCap)

	var prevDocID uint32
	for i := uint64(0); i < df; i++ {
		delta, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to read docID delta: %v", ErrCorruptData, err)
		}
		if i > 0 && delta == 0 {
			return nil, fmt.Errorf("%w: zero docID delta after first posting", ErrCorruptData)
		}
		if delta > uint64(docCount) || uint64(prevDocID)+delta >= uint64(docCount) {
			return nil, fmt.Errorf("%w: decoded docID out of range", ErrCorruptData)
		}

		docID := prevDocID + uint32(delta)
		prevDocID = docID

		entryCount, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to read posting field entry count: %v", ErrCorruptData, err)
		}
		if entryCount == 0 || entryCount > uint64(fieldCount) {
			return nil, fmt.Errorf("%w: invalid posting field entry count %d", ErrCorruptData, entryCount)
		}

		entries := make([]FieldTF, entryCount)
		var prevFieldID uint8
		for j := uint64(0); j < entryCount; j++ {
			fid, err := r.ReadByte()
			if err != nil {
				return nil, fmt.Errorf("%w: failed to read fieldID: %v", ErrCorruptData, err)
			}
			if int(fid) >= fieldCount {
				return nil, fmt.Errorf("%w: fieldID %d exceeds field count %d", ErrCorruptData, fid, fieldCount)
			}
			if j > 0 && fid <= prevFieldID {
				return nil, fmt.Errorf("%w: non-ascending fieldID %d after %d", ErrCorruptData, fid, prevFieldID)
			}
			prevFieldID = fid

			tf, err := binary.ReadUvarint(r)
			if err != nil {
				return nil, fmt.Errorf("%w: failed to read field term frequency: %v", ErrCorruptData, err)
			}
			if tf == 0 || tf > math.MaxUint32 {
				return nil, fmt.Errorf("%w: invalid field term frequency %d", ErrCorruptData, tf)
			}

			entries[j] = FieldTF{
				FieldID: fid,
				TF:      uint32(tf),
			}
		}

		postings = append(postings, FieldPosting{
			DocID:  docID,
			Fields: entries,
		})
	}

	return postings, nil
}

func writeUvarint(w io.Writer, v uint64, buf *[binary.MaxVarintLen64]byte) error {
	n := binary.PutUvarint(buf[:], v)
	_, err := w.Write(buf[:n])
	return err
}

func writeByte(w io.Writer, b byte, buf *[1]byte) error {
	buf[0] = b
	_, err := w.Write(buf[:])
	return err
}
