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

// FieldSchema describes a registered indexed field stored in the v2 field table.
// Its compact uint8 FieldID is implicitly its zero-based index in Snapshot.Fields.
type FieldSchema struct {
	Name        string
	Weight      float64
	TotalTokens uint64
}

// FieldLen stores the token count of a single populated field within a document.
type FieldLen struct {
	FieldID uint8
	Length  uint32
}

// DocRecord represents a single compacted document stored in a Snapshot.
// Its compacted internal DocID is implicitly its zero-based index in Docs.
// FieldLengths must be sorted by strictly ascending FieldID with positive lengths.
type DocRecord struct {
	ExternalID   string
	FieldLengths []FieldLen
}

// TermRecord represents a dictionary term and its DocID-sorted multi-field postings.
type TermRecord struct {
	Term     string
	Postings []FieldPosting
}

// Snapshot is a portable, versioned v2 representation of a multi-field inverted
// index ready for binary serialization or in-memory reconstruction.
type Snapshot struct {
	BM25K1           float64
	BM25B            float64
	DisableStopwords bool
	TotalTokens      uint64
	Fields           []FieldSchema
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

// Write serializes snap into w in the binary v2 .idx format with a trailing
// CRC32 IEEE checksum, returning the exact number of bytes written.
func Write(w io.Writer, snap *Snapshot) (int64, error) {
	if snap == nil {
		return 0, fmt.Errorf("%w: nil snapshot", ErrCorruptData)
	}
	if len(snap.Docs) > math.MaxUint32 || len(snap.Terms) > math.MaxUint32 {
		return 0, fmt.Errorf("%w: snapshot exceeds uint32 count limits", ErrCorruptData)
	}
	if len(snap.Fields) > MaxFields {
		return 0, fmt.Errorf("%w: field count %d exceeds limit %d", ErrCorruptData, len(snap.Fields), MaxFields)
	}
	if err := validateFieldSchemas(snap.Fields); err != nil {
		return 0, err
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
	var floatBuf [8]byte
	var byteBuf [1]byte
	fieldCount := len(snap.Fields)

	// Section 2: Field schema table.
	if err := writeUvarint(mw, uint64(fieldCount), &varBuf); err != nil {
		return cw.n, err
	}
	for _, f := range snap.Fields {
		if err := writeString(mw, f.Name, &varBuf); err != nil {
			return cw.n, err
		}
		binary.LittleEndian.PutUint64(floatBuf[:], math.Float64bits(f.Weight))
		if _, err := mw.Write(floatBuf[:]); err != nil {
			return cw.n, err
		}
		if err := writeUvarint(mw, f.TotalTokens, &varBuf); err != nil {
			return cw.n, err
		}
	}

	// Section 3: Compacted document table with sparse per-field token lengths.
	for _, doc := range snap.Docs {
		if doc.ExternalID == "" {
			return cw.n, fmt.Errorf("%w: empty external document ID", ErrCorruptData)
		}
		if len(doc.FieldLengths) > fieldCount {
			return cw.n, fmt.Errorf("%w: document %q has more field lengths than fields", ErrCorruptData, doc.ExternalID)
		}
		if err := writeString(mw, doc.ExternalID, &varBuf); err != nil {
			return cw.n, err
		}
		if err := writeUvarint(mw, uint64(len(doc.FieldLengths)), &varBuf); err != nil {
			return cw.n, err
		}

		var prevFieldID uint8
		for j, fl := range doc.FieldLengths {
			if int(fl.FieldID) >= fieldCount {
				return cw.n, fmt.Errorf("%w: doc fieldID %d exceeds field count %d", ErrCorruptData, fl.FieldID, fieldCount)
			}
			if j > 0 && fl.FieldID <= prevFieldID {
				return cw.n, fmt.Errorf("%w: doc field lengths must have strictly ascending FieldID", ErrCorruptData)
			}
			if fl.Length == 0 {
				return cw.n, fmt.Errorf("%w: doc field length must be positive", ErrCorruptData)
			}
			prevFieldID = fl.FieldID

			if err := writeByte(mw, fl.FieldID, &byteBuf); err != nil {
				return cw.n, err
			}
			if err := writeUvarint(mw, uint64(fl.Length), &varBuf); err != nil {
				return cw.n, err
			}
		}
	}

	// Section 4: Delta + Varint compressed multi-field posting lists.
	for _, tr := range snap.Terms {
		if tr.Term == "" {
			return cw.n, fmt.Errorf("%w: empty dictionary term", ErrCorruptData)
		}
		if err := writeString(mw, tr.Term, &varBuf); err != nil {
			return cw.n, err
		}
		if err := WriteFieldPostings(mw, tr.Postings, fieldCount); err != nil {
			return cw.n, err
		}
	}

	// Section 5: Trailing 4-byte CRC32 IEEE integrity checksum.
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

// Read decodes and verifies a binary v2 .idx stream from r, validating the
// magic header, version, field/document/posting invariants, and trailing CRC32.
func Read(r io.Reader) (*Snapshot, error) {
	br := bufio.NewReaderSize(r, ioBufferSize)
	hr := &hashReader{
		br: br,
		h:  crc32.NewIEEE(),
	}

	// Section 1: Read and verify the 4-byte magic prefix first.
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

	// Section 2: Read field schema table.
	fieldCountU64, err := binary.ReadUvarint(hr)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read field count: %v", ErrCorruptData, err)
	}
	if fieldCountU64 > MaxFields {
		return nil, fmt.Errorf("%w: field count %d exceeds limit %d", ErrCorruptData, fieldCountU64, MaxFields)
	}
	fieldCount := int(fieldCountU64)

	var fields []FieldSchema
	if fieldCount > 0 {
		fields = make([]FieldSchema, fieldCount)
	}
	seenFields := make(map[string]struct{}, fieldCount)
	var floatBuf [8]byte
	var sumFieldTokens uint64

	for i := 0; i < fieldCount; i++ {
		name, err := readString(hr)
		if err != nil {
			return nil, err
		}
		if name == "" {
			return nil, fmt.Errorf("%w: empty field name in schema table", ErrCorruptData)
		}
		if _, dup := seenFields[name]; dup {
			return nil, fmt.Errorf("%w: duplicate field name %q", ErrCorruptData, name)
		}
		seenFields[name] = struct{}{}

		if _, err := io.ReadFull(hr, floatBuf[:]); err != nil {
			return nil, fmt.Errorf("%w: truncated field weight: %v", ErrCorruptData, err)
		}
		weight := math.Float64frombits(binary.LittleEndian.Uint64(floatBuf[:]))
		if math.IsNaN(weight) || math.IsInf(weight, 0) || weight <= 0 {
			return nil, fmt.Errorf("%w: invalid weight %v for field %q", ErrCorruptData, weight, name)
		}

		fieldTokens, err := binary.ReadUvarint(hr)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to read field token total: %v", ErrCorruptData, err)
		}

		sumFieldTokens += fieldTokens
		fields[i] = FieldSchema{
			Name:        name,
			Weight:      weight,
			TotalTokens: fieldTokens,
		}
	}

	if sumFieldTokens != totalTokens {
		return nil, fmt.Errorf("%w: total tokens mismatch (header=%d, fields=%d)", ErrCorruptData, totalTokens, sumFieldTokens)
	}

	// Section 3: Read compacted document table and verify per-field token sums.
	docInitCap := int(docCount)
	if docInitCap > maxPrealloc {
		docInitCap = maxPrealloc
	}
	var docs []DocRecord
	if docCount > 0 {
		docs = make([]DocRecord, 0, docInitCap)
	}
	docFieldSums := make([]uint64, fieldCount)

	for i := uint32(0); i < docCount; i++ {
		extID, err := readString(hr)
		if err != nil {
			return nil, err
		}
		if extID == "" {
			return nil, fmt.Errorf("%w: empty document ID in table", ErrCorruptData)
		}

		entryCount, err := binary.ReadUvarint(hr)
		if err != nil {
			return nil, fmt.Errorf("%w: failed to read doc field entry count: %v", ErrCorruptData, err)
		}
		if entryCount > uint64(fieldCount) {
			return nil, fmt.Errorf("%w: doc field entry count %d exceeds field count %d", ErrCorruptData, entryCount, fieldCount)
		}

		var fieldLens []FieldLen
		if entryCount > 0 {
			fieldLens = make([]FieldLen, entryCount)
		}
		var prevFieldID uint8
		for j := uint64(0); j < entryCount; j++ {
			fid, err := hr.ReadByte()
			if err != nil {
				return nil, fmt.Errorf("%w: failed to read doc fieldID: %v", ErrCorruptData, err)
			}
			if int(fid) >= fieldCount {
				return nil, fmt.Errorf("%w: doc fieldID %d exceeds field count %d", ErrCorruptData, fid, fieldCount)
			}
			if j > 0 && fid <= prevFieldID {
				return nil, fmt.Errorf("%w: non-ascending doc fieldID %d after %d", ErrCorruptData, fid, prevFieldID)
			}
			prevFieldID = fid

			flen, err := binary.ReadUvarint(hr)
			if err != nil {
				return nil, fmt.Errorf("%w: failed to read doc field length: %v", ErrCorruptData, err)
			}
			if flen == 0 || flen > math.MaxUint32 {
				return nil, fmt.Errorf("%w: invalid doc field length %d", ErrCorruptData, flen)
			}

			docFieldSums[fid] += flen
			fieldLens[j] = FieldLen{
				FieldID: fid,
				Length:  uint32(flen),
			}
		}

		docs = append(docs, DocRecord{
			ExternalID:   extID,
			FieldLengths: fieldLens,
		})
	}

	for fid, f := range fields {
		if docFieldSums[fid] != f.TotalTokens {
			return nil, fmt.Errorf("%w: token mismatch for field %q (schema=%d, docs=%d)", ErrCorruptData, f.Name, f.TotalTokens, docFieldSums[fid])
		}
	}

	// Section 4: Read compressed multi-field posting lists.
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

		postings, err := ReadFieldPostings(hr, docCount, fieldCount)
		if err != nil {
			return nil, err
		}
		terms = append(terms, TermRecord{
			Term:     term,
			Postings: postings,
		})
	}

	// Section 5: Read and verify trailing CRC32 checksum directly from br.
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
		Fields:           fields,
		Docs:             docs,
		Terms:            terms,
	}, nil
}

func validateFieldSchemas(fields []FieldSchema) error {
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if f.Name == "" {
			return fmt.Errorf("%w: empty field name", ErrCorruptData)
		}
		if _, dup := seen[f.Name]; dup {
			return fmt.Errorf("%w: duplicate field name %q", ErrCorruptData, f.Name)
		}
		seen[f.Name] = struct{}{}
		if math.IsNaN(f.Weight) || math.IsInf(f.Weight, 0) || f.Weight <= 0 {
			return fmt.Errorf("%w: invalid field weight %v", ErrCorruptData, f.Weight)
		}
	}
	return nil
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
