// Package storage implements a zero-dependency binary persistence format (.idx)
// with Delta + Varint posting list compression, CRC32 integrity verification,
// and crash-safe atomic file I/O.
package storage

import "errors"

// FormatVersion is the current binary .idx format version.
const FormatVersion uint16 = 1

const (
	// HeaderSize is the fixed byte length of the binary .idx header.
	HeaderSize = 40
	// ChecksumSize is the byte length of the trailing CRC32 IEEE checksum.
	ChecksumSize = 4

	// FlagDisableStopwords records that stop-word filtering was disabled.
	FlagDisableStopwords uint16 = 1 << 0
	knownFlagsMask       uint16 = FlagDisableStopwords

	// maxStringLen caps individual term and document ID byte lengths on read
	// to protect against OOM allocations from malformed files.
	maxStringLen = 1 << 20 // 1 MiB

	// maxPrealloc caps initial slice pre-allocation capacities before payload
	// bytes are actually read from an untrusted stream.
	maxPrealloc = 4096
)

// Magic identifies a matn binary index file ("MATN").
var Magic = [4]byte{'M', 'A', 'T', 'N'}

var (
	// ErrInvalidFormat indicates the stream does not begin with the MATN magic header.
	ErrInvalidFormat = errors.New("matn: invalid index file format")

	// ErrUnsupportedVersion indicates the file was written by an unsupported format version.
	ErrUnsupportedVersion = errors.New("matn: unsupported index format version")

	// ErrCorruptData indicates checksum verification failed or payload bounds were violated.
	ErrCorruptData = errors.New("matn: corrupt index data")
)
