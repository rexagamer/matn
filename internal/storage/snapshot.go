package storage

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"math"
)

const ioBufferSize = 32 * 1024

// DocRecord represents a single compacted document stored in a Snapshot.
// Its compacted internal DocID is implicitly its zero-based index in Docs.
type DocRecord struct {
	ExternalID string
	Length     uint32
}

// TermRecord represents a dictionary term and its DocID-sorted postings.
type TermRecord struct {
	Term     string
	Postings []Posting
}

// Snapshot is a portable, versioned representation of an inverted index
// ready for binary serialization or in-memory reconstruction.
type Snapshot struct {
	BM25K1           float64
	BM25B            float64
	DisableStopwords bool
	TotalTokens      uint64
	Docs             []DocRecord
	Terms            []TermRecord
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (cw *countingWriter) Write(p []byte) (int, error) {
	n, err := cw.w.Write(p)
	cw.n += int64(n)
	return n, err
}

type hashReader struct {
	br *bufio.Reader
	h  hash.Hash32
	b1 [1]byte
}

func (hr *hashReader) Read(p []byte) (int, error) {
	n, err := hr.br.Read(p)
	if n > 0 {
		_, _ = hr.h.Write(p[:n])
	}
	return n, err
}

func (hr *hashReader) ReadByte() (byte, error) {
	b, err := hr.br.ReadByte()
	if err != nil {
		return 0, err
	}
	hr.b1[0] = b
	_, _ = hr.h.Write(hr.b1[:])
	return b, nil
}

// Write serializes snap into w in the binary .idx format with a trailing
// CRC32 IEEE checksum, returning the exact number of bytes written.
func Write(w io.Writer, snap *Snapshot) (int64, error) {
	if snap == nil {
		return 0, fmt.Errorf("%w: nil snapshot", ErrCorruptData)
	}
	if len(snap.Docs) > math.MaxUint32 || len(snap.Terms) > math.MaxUint32 {
		return 0, fmt.Errorf("%w: snapshot exceeds uint32 count limits", ErrCorruptData)
	}

	cw := &countingWriter{w: w}
	bw := bufio.NewWriterSize(cw, ioBufferSize)
	hasher := crc32.NewIEEE()
	mw := io.MultiWriter(bw, hasher)

	var flags uint16
	if snap.DisableStopwords {
		flags |= FlagDisableStopwords
	}

	// Section 1: Fixed 40-byte header.
	var header [HeaderSize]byte
	copy(header[0:4], Magic[:])
	binary.LittleEndian.PutUint16(header[4:6], FormatVersion)
	binary.LittleEndian.PutUint16(header[6:8], flags)
	binary.LittleEndian.PutUint64(header[8:16], math.Float64bits(snap.BM25K1))
	binary.LittleEndian.PutUint64(header[16:24], math.Float64bits(snap.BM25B))
	binary.LittleEndian.PutUint32(header[24:28], uint32(len(snap.Docs)))
	binary.LittleEndian.PutUint32(header[28:32], uint32(len(snap.Terms)))
	binary.LittleEndian.PutUint64(header[32:40], snap.TotalTokens)

	if _, err := mw.Write(header[:]); err != nil {
		return cw.n, err
	}

	var varBuf [binary.MaxVarintLen64]byte

	// Section 2: Compacted document table.
	for _, doc := range snap.Docs {
		if doc.ExternalID == "" {
			return cw.n, fmt.Errorf("%w: empty external document ID", ErrCorruptData)
		}
		if err := writeString(mw, doc.ExternalID, &varBuf); err != nil {
			return cw.n, err
		}
		if err := writeUvarint(mw, uint64(doc.Length), &varBuf); err != nil {
			return cw.n, err
		}
	}

	// Section 3: Delta + Varint compressed posting lists.
	for _, tr := range snap.Terms {
		if tr.Term == "" {
			return cw.n, fmt.Errorf("%w: empty dictionary term", ErrCorruptData)
		}
		if err := writeString(mw, tr.Term, &varBuf); err != nil {
			return cw.n, err
		}
		if err := WritePostings(mw, tr.Postings); err != nil {
			return cw.n, err
		}
	}

	// Section 4: Trailing 4-byte CRC32 IEEE integrity checksum.
	var footer [ChecksumSize]byte
	binary.LittleEndian.PutUint32(footer[:], hasher.Sum32())
	if _, err := bw.Write(footer[:]); err != nil {
		return cw.n, err
	}

	if err := bw.Flush(); err != nil {
		return cw.n, err
	}
	return cw.n, nil
}

// Read decodes and verifies a binary .idx stream from r, validating the magic
// header, version, payload bounds, and trailing CRC32 checksum.
func Read(r io.Reader) (*Snapshot, error) {
	br := bufio.NewReaderSize(r, ioBufferSize)
	hr := &hashReader{
		br: br,
		h:  crc32.NewIEEE(),
	}

	// Read and verify the 4-byte magic prefix first for accurate error classification.
	var magic [4]byte
	if _, err := io.ReadFull(hr, magic[:]); err != nil {
		return nil, fmt.Errorf("%w: failed to read magic header: %v", ErrInvalidFormat, err)
	}
	if magic != Magic {
		return nil, ErrInvalidFormat
	}

	var restHeader [HeaderSize - 4]byte
	if _, err := io.ReadFull(hr, restHeader[:]); err != nil {
		return nil, fmt.Errorf("%w: truncated header: %v", ErrCorruptData, err)
	}

	version := binary.LittleEndian.Uint16(restHeader[0:2])
	if version != FormatVersion {
		return nil, fmt.Errorf("%w: got v%d, supported v%d", ErrUnsupportedVersion, version, FormatVersion)
	}

	flags := binary.LittleEndian.Uint16(restHeader[2:4])
	if flags&^knownFlagsMask != 0 {
		return nil, fmt.Errorf("%w: unknown header flags 0x%x", ErrCorruptData, flags)
	}

	k1 := math.Float64frombits(binary.LittleEndian.Uint64(restHeader[4:12]))
	b := math.Float64frombits(binary.LittleEndian.Uint64(restHeader[12:20]))
	if math.IsNaN(k1) || math.IsInf(k1, 0) || math.IsNaN(b) || math.IsInf(b, 0) {
		return nil, fmt.Errorf("%w: invalid BM25 parameters", ErrCorruptData)
	}

	docCount := binary.LittleEndian.Uint32(restHeader[20:24])
	termCount := binary.LittleEndian.Uint32(restHeader[24:28])
	totalTokens := binary.LittleEndian.Uint64(restHeader[28:36])

	// Section 2: Read document table.
	docInitCap := int(docCount)
	if docInitCap > maxPrealloc {
		docInitCap = maxPrealloc
	}
	var docs []DocRecord
	if docCount > 0 {
		docs = make([]DocRecord, 0, docInitCap)
	}

	var sumDocLengths uint64
	for i := uint32(0); i < docCount; i++ {
		extID, err := readString(hr)
		if err != nil {
			return nil, err
		}
		if extID == "" {
			return nil, fmt.Errorf("%w: empty document ID in table", ErrCorruptData)
		}

		docLen, err := binary.ReadUvarint(hr)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to read document length: %v", ErrCorruptData, err)
		}
		if docLen > math.MaxUint32 {
			return nil, fmt.Errorf("%w: document length exceeds uint32", ErrCorruptData)
		}

		sumDocLengths += docLen
		docs = append(docs, DocRecord{
			ExternalID: extID,
			Length:     uint32(docLen),
		})
	}

	if sumDocLengths != totalTokens {
		return nil, fmt.Errorf("%w: total tokens mismatch (header=%d, docs=%d)", ErrCorruptData, totalTokens, sumDocLengths)
	}

	// Section 3: Read compressed posting lists.
	termInitCap := int(termCount)
	if termInitCap > maxPrealloc {
		termInitCap = maxPrealloc
	}
	var terms []TermRecord
	if termCount > 0 {
		terms = make([]TermRecord, 0, termInitCap)
	}

	for i := uint32(0); i < termCount; i++ {
		term, err := readString(hr)
		if err != nil {
			return nil, err
		}
		if term == "" {
			return nil, fmt.Errorf("%w: empty term in posting section", ErrCorruptData)
		}

		postings, err := ReadPostings(hr, docCount)
		if err != nil {
			return nil, err
		}
		terms = append(terms, TermRecord{
			Term:     term,
			Postings: postings,
		})
	}

	// Section 4: Read and verify trailing CRC32 checksum directly from br.
	var footer [ChecksumSize]byte
	if _, err := io.ReadFull(br, footer[:]); err != nil {
		return nil, fmt.Errorf("%w: truncated checksum footer: %v", ErrCorruptData, err)
	}
	wantSum := binary.LittleEndian.Uint32(footer[:])
	gotSum := hr.h.Sum32()
	if gotSum != wantSum {
		return nil, fmt.Errorf("%w: checksum mismatch (got 0x%08x, want 0x%08x)", ErrCorruptData, gotSum, wantSum)
	}

	// Reject unexpected trailing garbage after the checksum.
	if _, err := br.ReadByte(); err == nil {
		return nil, fmt.Errorf("%w: unexpected trailing bytes after checksum", ErrCorruptData)
	} else if err != io.EOF {
		return nil, err
	}

	return &Snapshot{
		BM25K1:           k1,
		BM25B:            b,
		DisableStopwords: flags&FlagDisableStopwords != 0,
		TotalTokens:      totalTokens,
		Docs:             docs,
		Terms:            terms,
	}, nil
}

func writeString(w io.Writer, s string, varBuf *[binary.MaxVarintLen64]byte) error {
	if err := writeUvarint(w, uint64(len(s)), varBuf); err != nil {
		return err
	}
	if len(s) == 0 {
		return nil
	}
	_, err := io.WriteString(w, s)
	return err
}

func readString(r *hashReader) (string, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return "", fmt.Errorf("%w: failed to read string length: %v", ErrCorruptData, err)
	}
	if n > maxStringLen {
		return "", fmt.Errorf("%w: string length %d exceeds limit", ErrCorruptData, n)
	}
	if n == 0 {
		return "", nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", fmt.Errorf("%w: truncated string payload: %v", ErrCorruptData, err)
	}
	return string(buf), nil
}
