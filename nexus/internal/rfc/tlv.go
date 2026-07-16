package rfc

import (
	"encoding/binary"
	"fmt"
	"math"
	"unicode/utf8"
)

// ── Tag Type ──

// TagType identifies the type of a TLV entry.
type TagType uint8

const (
	TagPayload     TagType = 0x01 // Raw data payload
	TagAuth        TagType = 0x02 // Authentication token (UTF-8 string)
	TagStreamInfo  TagType = 0x03 // Stream metadata (sub-TLVs)
	TagError       TagType = 0x04 // Error message (UTF-8 string)
	TagMetrics     TagType = 0x05 // Metrics blob (sub-TLVs)
	TagCapability  TagType = 0x06 // Capability declaration (UTF-8 string)
	TagConfig      TagType = 0x07 // Configuration data (UTF-8 string)
	TagFingerprint TagType = 0x08 // Peer fingerprint (16 raw bytes)
	TagSessionID   TagType = 0x09 // Session identifier (UTF-8 string)
	TagBandwidth   TagType = 0x0A // Bandwidth estimate (big-endian uint64, bps)
)

// String returns the tag name.
func (t TagType) String() string {
	switch t {
	case TagPayload:
		return "payload"
	case TagAuth:
		return "auth"
	case TagStreamInfo:
		return "stream_info"
	case TagError:
		return "error"
	case TagMetrics:
		return "metrics"
	case TagCapability:
		return "capability"
	case TagConfig:
		return "config"
	case TagFingerprint:
		return "fingerprint"
	case TagSessionID:
		return "session_id"
	case TagBandwidth:
		return "bandwidth"
	default:
		return fmt.Sprintf("tag(0x%02x)", uint8(t))
	}
}

// ── TLV Errors ──

var (
	ErrTLVTruncated  = fmt.Errorf("rfc: truncated TLV entry")
	ErrTLVOverflow   = fmt.Errorf("rfc: TLV entry exceeds buffer bounds")
	ErrTLVBadVarint  = fmt.Errorf("rfc: malformed TLV varint length")
	ErrTLVTagUnknown = fmt.Errorf("rfc: unknown TLV tag")
	ErrTLVTooLarge   = fmt.Errorf("rfc: TLV value exceeds MaxTLVValueSize")
)

const (
	// MaxTLVValueSize is the maximum allowed TLV value size (4 MiB).
	MaxTLVValueSize = 4 * 1024 * 1024

	// maxVarintLen64 is the maximum bytes in a varint64 encoding.
	maxVarintLen64 = 10
)

// ── Varint encoding ──

// putVarint encodes v into buf using base128 varint.
// Returns the number of bytes written (1-10).
func putVarint(buf []byte, v uint64) int {
	var i int
	for i = 0; i < len(buf) && i < maxVarintLen64; i++ {
		if v < 0x80 {
			buf[i] = byte(v)
			return i + 1
		}
		buf[i] = byte(v|0x80) & 0xFF
		v >>= 7
	}
	return i
}

// varintLen returns the number of bytes needed to encode v as varint.
func varintLen(v uint64) int {
	if v < 0x80 {
		return 1
	}
	if v < 0x4000 {
		return 2
	}
	if v < 0x200000 {
		return 3
	}
	if v < 0x10000000 {
		return 4
	}
	if v < 0x800000000 {
		return 5
	}
	if v < 0x40000000000 {
		return 6
	}
	if v < 0x2000000000000 {
		return 7
	}
	if v < 0x100000000000000 {
		return 8
	}
	if v < 0x8000000000000000 {
		return 9
	}
	return 10
}

// consumeVarint decodes a varint from buf and returns the value and bytes consumed.
func consumeVarint(buf []byte) (uint64, int, error) {
	var v uint64
	var shift uint
	for i := 0; i < len(buf) && i < maxVarintLen64; i++ {
		b := buf[i]
		if b < 0x80 {
			v |= uint64(b) << shift
			return v, i + 1, nil
		}
		v |= uint64(b&0x7F) << shift
		shift += 7
	}
	if len(buf) >= maxVarintLen64 || (len(buf) > 0 && buf[len(buf)-1] >= 0x80) {
		return 0, 0, ErrTLVBadVarint
	}
	return 0, 0, ErrTLVTruncated
}

// ── TLV Entry ──

// TLVEntry represents a single Type-Length-Value entry.
type TLVEntry struct {
	Tag   TagType
	Value []byte
}

// TLVBuilder builds TLV entries into a byte slice.
type TLVBuilder struct {
	buf []byte
}

// NewTLVBuilder creates a new TLV builder.
func NewTLVBuilder() *TLVBuilder {
	return &TLVBuilder{buf: make([]byte, 0, 256)}
}

// Append appends a TLV entry with the given tag and value bytes.
// Returns an error if the value exceeds MaxTLVValueSize.
func (b *TLVBuilder) Append(tag TagType, value []byte) error {
	if len(value) > MaxTLVValueSize {
		return fmt.Errorf("%w: tag=%s size=%d", ErrTLVTooLarge, tag, len(value))
	}
	vlen := uint64(len(value))
	tagLen := 1
	lenLen := varintLen(vlen)
	total := tagLen + lenLen + int(vlen)
	if total > MaxTLVValueSize+11 {
		return ErrTLVOverflow
	}

	// Grow buffer
	if cap(b.buf) < len(b.buf)+total {
		newCap := cap(b.buf) * 2
		if newCap < len(b.buf)+total {
			newCap = len(b.buf) + total + 64
		}
		newBuf := make([]byte, len(b.buf), newCap)
		copy(newBuf, b.buf)
		b.buf = newBuf
	}
	b.buf = b.buf[:len(b.buf)+total]

	off := len(b.buf) - total
	b.buf[off] = byte(tag)
	off++
	off += putVarint(b.buf[off:off+varintLen(vlen)], vlen)
	copy(b.buf[off:off+int(vlen)], value)
	return nil
}

// AppendString is a convenience for Appending a UTF-8 string value.
func (b *TLVBuilder) AppendString(tag TagType, s string) error {
	if utf8.ValidString(s) {
		return b.Append(tag, []byte(s))
	}
	return fmt.Errorf("rfc: TLV value is not valid UTF-8 for tag %s", tag)
}

// AppendUint64 appends a big-endian uint64 value.
func (b *TLVBuilder) AppendUint64(tag TagType, v uint64) error {
	var tmp [8]byte
	binary.BigEndian.PutUint64(tmp[:], v)
	return b.Append(tag, tmp[:])
}

// AppendFloat64 appends a big-endian float64 value.
func (b *TLVBuilder) AppendFloat64(tag TagType, v float64) error {
	var tmp [8]byte
	binary.BigEndian.PutUint64(tmp[:], math.Float64bits(v))
	return b.Append(tag, tmp[:])
}

// Bytes returns the built TLV byte slice.
func (b *TLVBuilder) Bytes() []byte {
	return b.buf
}

// Reset clears the builder for reuse.
func (b *TLVBuilder) Reset() {
	b.buf = b.buf[:0]
}

// Len returns the number of bytes written so far.
func (b *TLVBuilder) Len() int {
	return len(b.buf)
}

// ── TLV Parser ──

// TLVParser reads TLV entries from a byte slice.
type TLVParser struct {
	buf []byte
	off int
}

// NewTLVParser creates a parser over the given TLV-encoded data.
func NewTLVParser(data []byte) *TLVParser {
	return &TLVParser{buf: data, off: 0}
}

// Next reads the next TLV entry from the buffer.
// Returns the entry, or nil if no more entries remain.
// Returns an error if the data is malformed.
func (p *TLVParser) Next() (*TLVEntry, error) {
	if p.off >= len(p.buf) {
		return nil, nil
	}

	// Read tag
	tag := TagType(p.buf[p.off])
	p.off++

	// Read varint length
	remaining := p.buf[p.off:]
	vlen, n, err := consumeVarint(remaining)
	if err != nil {
		return nil, fmt.Errorf("%w at offset %d after tag %s", err, p.off, tag)
	}
	p.off += n

	if vlen > MaxTLVValueSize {
		return nil, fmt.Errorf("%w: tag=%s size=%d at offset %d", ErrTLVTooLarge, tag, vlen, p.off)
	}

	// Check value bounds
	if p.off+int(vlen) > len(p.buf) {
		return nil, fmt.Errorf("%w: tag=%s at offset %d (need %d bytes, have %d)",
			ErrTLVTruncated, tag, p.off, vlen, len(p.buf)-p.off)
	}

	entry := &TLVEntry{
		Tag:   tag,
		Value: p.buf[p.off : p.off+int(vlen)],
	}
	p.off += int(vlen)
	return entry, nil
}

// Remaining returns bytes not yet parsed.
func (p *TLVParser) Remaining() int {
	if p.off >= len(p.buf) {
		return 0
	}
	return len(p.buf) - p.off
}

// BytesRead returns how many bytes have been consumed.
func (p *TLVParser) BytesRead() int {
	return p.off
}

// ── TLV Convenience Extractors ──

// GetString extracts a UTF-8 string value for the given tag from TLV data.
// Returns ("", nil) if the tag is not found.
func GetString(data []byte, tag TagType) (string, error) {
	p := NewTLVParser(data)
	for {
		entry, err := p.Next()
		if err != nil {
			return "", err
		}
		if entry == nil {
			return "", nil
		}
		if entry.Tag == tag {
			if !utf8.Valid(entry.Value) {
				return "", fmt.Errorf("rfc: TLV tag %s value is not valid UTF-8", tag)
			}
			return string(entry.Value), nil
		}
	}
}

// GetBytes extracts a raw bytes value for the given tag from TLV data.
// Returns (nil, nil) if the tag is not found.
func GetBytes(data []byte, tag TagType) ([]byte, error) {
	p := NewTLVParser(data)
	for {
		entry, err := p.Next()
		if err != nil {
			return nil, err
		}
		if entry == nil {
			return nil, nil
		}
		if entry.Tag == tag {
			return entry.Value, nil
		}
	}
}

// GetUint64 extracts a big-endian uint64 value for the given tag.
// Returns (0, nil) if the tag is not found. Returns error if value is not 8 bytes.
func GetUint64(data []byte, tag TagType) (uint64, error) {
	v, err := GetBytes(data, tag)
	if err != nil {
		return 0, err
	}
	if v == nil {
		return 0, nil
	}
	if len(v) != 8 {
		return 0, fmt.Errorf("rfc: TLV tag %s uint64 value is %d bytes (need 8)", tag, len(v))
	}
	return binary.BigEndian.Uint64(v), nil
}

// GetFloat64 extracts a big-endian float64 value for the given tag.
// Returns (0, nil) if the tag is not found.
func GetFloat64(data []byte, tag TagType) (float64, error) {
	v, err := GetBytes(data, tag)
	if err != nil {
		return 0, err
	}
	if v == nil {
		return 0, nil
	}
	if len(v) != 8 {
		return 0, fmt.Errorf("rfc: TLV tag %s float64 value is %d bytes (need 8)", tag, len(v))
	}
	return math.Float64frombits(binary.BigEndian.Uint64(v)), nil
}
