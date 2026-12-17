package storage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// Posting represents a single (compacted internal docID, term frequency) pair.
type Posting struct {
	DocID uint32
	TF    uint32
}

// WritePostings encodes a slice of postings sorted by strictly ascending DocID
// using Delta Encoding followed by LEB128 unsigned varints.
func WritePostings(w io.Writer, postings []Posting) error {
	var buf [binary.MaxVarintLen64]byte

	if err := writeUvarint(w, uint64(len(postings)), &buf); err != nil {
		return err
	}

	var prevDocID uint32
	for i, p := range postings {
		if p.TF == 0 {
			return errors.New("storage: posting term frequency must be positive")
		}
		if i > 0 && p.DocID <= prevDocID {
			return errors.New("storage: postings must be sorted by strictly ascending DocID")
		}

		delta := p.DocID - prevDocID
		prevDocID = p.DocID

		if err := writeUvarint(w, uint64(delta), &buf); err != nil {
			return err
		}
		if err := writeUvarint(w, uint64(p.TF), &buf); err != nil {
			return err
		}
	}

	return nil
}

// ReadPostings decodes a Delta + Varint compressed posting list from r.
// docCount serves as an upper-bound sanity guard against malformed streams.
func ReadPostings(r io.ByteReader, docCount uint32) ([]Posting, error) {
	df, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read posting count: %v", ErrCorruptData, err)
	}
	if df > uint64(docCount) {
		return nil, fmt.Errorf("%w: document frequency %d exceeds doc count %d", ErrCorruptData, df, docCount)
	}
	if df == 0 {
		return nil, nil
	}

	initCap := int(df)
	if initCap > maxPrealloc {
		initCap = maxPrealloc
	}
	postings := make([]Posting, 0, initCap)

	var prevDocID uint32
	for i := uint64(0); i < df; i++ {
		delta, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to read docID delta: %v", ErrCorruptData, err)
		}
		tf, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to read term frequency: %v", ErrCorruptData, err)
		}

		if (i > 0 && delta == 0) || tf == 0 || tf > math.MaxUint32 {
			return nil, fmt.Errorf("%w: invalid posting delta=%d tf=%d", ErrCorruptData, delta, tf)
		}
		if delta > uint64(docCount) || uint64(prevDocID)+delta >= uint64(docCount) {
			return nil, fmt.Errorf("%w: decoded docID out of range", ErrCorruptData)
		}

		docID := prevDocID + uint32(delta)
		prevDocID = docID

		postings = append(postings, Posting{
			DocID: docID,
			TF:    uint32(tf),
		})
	}

	return postings, nil
}

func writeUvarint(w io.Writer, v uint64, buf *[binary.MaxVarintLen64]byte) error {
	n := binary.PutUvarint(buf[:], v)
	_, err := w.Write(buf[:n])
	return err
}
