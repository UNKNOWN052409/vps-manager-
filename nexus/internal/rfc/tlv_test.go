package rfc

import (
	"math"
	"testing"
	"unicode/utf8"
)

// ── Varint Tests ──

func TestPutVarint(t *testing.T) {
	tests := []struct {
		v    uint64
		want int // expected bytes
	}{
		{0, 1},
		{1, 1},
		{127, 1},
		{128, 2},
		{16383, 2},
		{16384, 3},
		{2097151, 3},
		{2097152, 4},
		{268435455, 4},
		{268435456, 5},
		{math.MaxUint64, 10},
	}
	for _, tc := range tests {
		buf := make([]byte, maxVarintLen64)
		n := putVarint(buf, tc.v)
		if n != tc.want {
			t.Errorf("putVarint(%d) = %d bytes, want %d", tc.v, n, tc.want)
		}
		// Verify consumeVarint round-trip
		val, consumed, err := consumeVarint(buf[:n])
		if err != nil {
			t.Errorf("consumeVarint after putVarint(%d): %v", tc.v, err)
		}
		if consumed != n {
			t.Errorf("consumeVarint consumed %d, wrote %d", consumed, n)
		}
		if val != tc.v {
			t.Errorf("consumeVarint after putVarint(%d) = %d", tc.v, val)
		}
	}
}

func TestVarintLen(t *testing.T) {
	tests := []struct {
		v    uint64
		want int
	}{
		{0, 1},
		{1, 1},
		{127, 1},
		{128, 2},
		{16383, 2},
		{16384, 3},
		{2097151, 3},
		{2097152, 4},
		{268435455, 4},
		{268435456, 5},
		{34359738367, 5},
		{4398046511103, 6},
		{562949953421311, 7},
		{72057594037927935, 8},
		{math.MaxUint64, 10},
	}
	for _, tc := range tests {
		got := varintLen(tc.v)
		if got != tc.want {
			t.Errorf("varintLen(%d) = %d, want %d", tc.v, got, tc.want)
		}
	}
}

func TestConsumeVarint_Errors(t *testing.T) {
	// Truncated: only high-bit bytes without final byte
	buf := []byte{0x80, 0x80, 0x80}
	_, _, err := consumeVarint(buf)
	if err == nil {
		t.Error("expected error for truncated varint")
	}

	// Empty buffer
	_, _, err = consumeVarint(nil)
	if err == nil {
		t.Error("expected error for empty varint buffer")
	}
	_, _, err = consumeVarint([]byte{})
	if err == nil {
		t.Error("expected error for empty varint buffer")
	}

	// All high-bit bytes up to max length
	overflow := make([]byte, maxVarintLen64)
	for i := range overflow {
		overflow[i] = 0x80
	}
	_, _, err = consumeVarint(overflow)
	if err == nil {
		t.Error("expected error for overflow varint")
	}
}

// ── TLVBuilder Tests ──

func TestTLVBuilderAppendRoundTrip(t *testing.T) {
	b := NewTLVBuilder()
	err := b.Append(TagPayload, []byte("hello"))
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	err = b.Append(TagAuth, []byte("token123"))
	if err != nil {
		t.Fatalf("Append: %v", err)
	}

	data := b.Bytes()
	p := NewTLVParser(data)

	entry, err := p.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if entry.Tag != TagPayload || string(entry.Value) != "hello" {
		t.Errorf("first entry = %s:%q, want payload:hello", entry.Tag, string(entry.Value))
	}

	entry, err = p.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if entry.Tag != TagAuth || string(entry.Value) != "token123" {
		t.Errorf("second entry = %s:%q, want auth:token123", entry.Tag, string(entry.Value))
	}

	entry, err = p.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if entry != nil {
		t.Errorf("expected nil after all entries, got %+v", entry)
	}
}

func TestTLVBuilderAllTags(t *testing.T) {
	tags := []TagType{
		TagPayload, TagAuth, TagStreamInfo, TagError, TagMetrics,
		TagCapability, TagConfig, TagFingerprint, TagSessionID, TagBandwidth,
	}
	b := NewTLVBuilder()
	for _, tag := range tags {
		if err := b.Append(tag, []byte{byte(tag)}); err != nil {
			t.Fatalf("Append tag %s: %v", tag, err)
		}
	}

	data := b.Bytes()
	p := NewTLVParser(data)
	for _, expectedTag := range tags {
		entry, err := p.Next()
		if err != nil {
			t.Fatalf("Next for tag %s: %v", expectedTag, err)
		}
		if entry == nil {
			t.Fatalf("unexpected end for tag %s", expectedTag)
		}
		if entry.Tag != expectedTag {
			t.Errorf("tag = %s, want %s", entry.Tag, expectedTag)
		}
		if len(entry.Value) != 1 || entry.Value[0] != byte(expectedTag) {
			t.Errorf("value = %v, want [%d]", entry.Value, expectedTag)
		}
	}
}

func TestTLVBuilderAppendString(t *testing.T) {
	b := NewTLVBuilder()
	err := b.AppendString(TagConfig, "hello")
	if err != nil {
		t.Fatalf("AppendString: %v", err)
	}
	err = b.AppendString(TagError, string([]byte{0xFF, 0xFE})) // invalid UTF-8
	if err == nil {
		t.Error("expected error for invalid UTF-8")
	}
	data := b.Bytes()
	p := NewTLVParser(data)
	entry, _ := p.Next()
	if string(entry.Value) != "hello" {
		t.Errorf("value = %q, want %q", string(entry.Value), "hello")
	}
}

func TestTLVBuilderAppendUint64(t *testing.T) {
	b := NewTLVBuilder()
	err := b.AppendUint64(TagBandwidth, 123456789)
	if err != nil {
		t.Fatalf("AppendUint64: %v", err)
	}
	data := b.Bytes()
	v, err := GetUint64(data, TagBandwidth)
	if err != nil {
		t.Fatalf("GetUint64: %v", err)
	}
	if v != 123456789 {
		t.Errorf("GetUint64 = %d, want %d", v, 123456789)
	}
}

func TestTLVBuilderAppendFloat64(t *testing.T) {
	b := NewTLVBuilder()
	err := b.AppendFloat64(TagMetrics, 3.14159)
	if err != nil {
		t.Fatalf("AppendFloat64: %v", err)
	}
	data := b.Bytes()
	v, err := GetFloat64(data, TagMetrics)
	if err != nil {
		t.Fatalf("GetFloat64: %v", err)
	}
	if math.Abs(v-3.14159) > 1e-10 {
		t.Errorf("GetFloat64 = %f, want %f", v, 3.14159)
	}
}

func TestTLVBuilderValueTooLarge(t *testing.T) {
	b := NewTLVBuilder()
	big := make([]byte, MaxTLVValueSize+1)
	err := b.Append(TagPayload, big)
	if err == nil {
		t.Error("expected error for value exceeding MaxTLVValueSize")
	}
}

func TestTLVBuilderReset(t *testing.T) {
	b := NewTLVBuilder()
	_ = b.Append(TagPayload, []byte("data"))
	if b.Len() == 0 {
		t.Error("expected Len > 0 after append")
	}
	b.Reset()
	if b.Len() != 0 {
		t.Error("expected Len == 0 after Reset")
	}
	if len(b.Bytes()) != 0 {
		t.Error("expected empty Bytes() after Reset")
	}
}

func TestTLVParserEmpty(t *testing.T) {
	p := NewTLVParser(nil)
	entry, err := p.Next()
	if err != nil {
		t.Fatalf("Next on nil: %v", err)
	}
	if entry != nil {
		t.Errorf("expected nil, got %+v", entry)
	}

	p = NewTLVParser([]byte{})
	entry, err = p.Next()
	if err != nil {
		t.Fatalf("Next on empty: %v", err)
	}
	if entry != nil {
		t.Errorf("expected nil, got %+v", entry)
	}
}

func TestTLVParserMalformed(t *testing.T) {
	// Truncated: tag but no length or value
	_, err := NewTLVParser([]byte{0x01}).Next()
	if err == nil {
		t.Error("expected error for truncated TLV (tag only)")
	}

	// Tag + partial varint
	_, err = NewTLVParser([]byte{0x01, 0x80, 0x80}).Next()
	if err == nil {
		t.Error("expected error for truncated varint in TLV")
	}

	// Known tag value too large (writes huge varint)
	huge := make([]byte, 12)
	huge[0] = 0x01 // TagPayload
	// Encode MaxTLVValueSize + 1 as varint
	v := uint64(MaxTLVValueSize + 1)
	n := putVarint(huge[1:], v)
	huge = huge[:1+n]
	if utf8.ValidString("") {
		// noop
	}
	_, err = NewTLVParser(huge).Next()
	if err == nil {
		t.Error("expected error for value exceeding MaxTLVValueSize")
	}
}

func TestTLVParserRemaining(t *testing.T) {
	b := NewTLVBuilder()
	_ = b.Append(TagPayload, []byte("abc"))
	p := NewTLVParser(b.Bytes())
	if p.Remaining() == 0 {
		t.Error("expected remaining > 0 before reading")
	}
	if p.BytesRead() != 0 {
		t.Error("expected BytesRead == 0 before reading")
	}
	_, _ = p.Next()
	if p.Remaining() != 0 {
		t.Error("expected remaining == 0 after reading all")
	}
	if p.BytesRead() == 0 {
		t.Error("expected BytesRead > 0 after reading")
	}
}

// ── Convenience Extractor Tests ──

func TestGetString(t *testing.T) {
	b := NewTLVBuilder()
	_ = b.AppendString(TagConfig, "hello-world")
	_ = b.AppendString(TagSessionID, "session-42")

	// Found
	s, err := GetString(b.Bytes(), TagConfig)
	if err != nil {
		t.Fatalf("GetString: %v", err)
	}
	if s != "hello-world" {
		t.Errorf("GetString = %q, want %q", s, "hello-world")
	}

	// Not found
	s, err = GetString(b.Bytes(), TagFingerprint)
	if err != nil {
		t.Fatalf("GetString: %v", err)
	}
	if s != "" {
		t.Errorf("GetString for missing tag = %q, want empty", s)
	}

	// Invalid UTF-8
	b2 := NewTLVBuilder()
	_ = b2.Append(TagConfig, []byte{0xFF, 0xFE})
	_, err = GetString(b2.Bytes(), TagConfig)
	if err == nil {
		t.Error("expected error for invalid UTF-8 value")
	}
}

func TestGetBytes(t *testing.T) {
	b := NewTLVBuilder()
	_ = b.Append(TagFingerprint, []byte{0x01, 0x02, 0x03})
	v, err := GetBytes(b.Bytes(), TagFingerprint)
	if err != nil {
		t.Fatalf("GetBytes: %v", err)
	}
	if len(v) != 3 || v[0] != 1 || v[1] != 2 || v[2] != 3 {
		t.Errorf("GetBytes = %v, want [1 2 3]", v)
	}

	// Not found
	v, err = GetBytes(b.Bytes(), TagSessionID)
	if err != nil {
		t.Fatalf("GetBytes: %v", err)
	}
	if v != nil {
		t.Errorf("GetBytes for missing = %v, want nil", v)
	}
}

func TestGetUint64Errors(t *testing.T) {
	// Wrong size
	b := NewTLVBuilder()
	_ = b.Append(TagBandwidth, []byte{0x01, 0x02}) // 2 bytes, not 8
	_, err := GetUint64(b.Bytes(), TagBandwidth)
	if err == nil {
		t.Error("expected error for wrong-size uint64")
	}

	// Not found
	_, err = GetUint64(b.Bytes(), TagSessionID)
	if err != nil {
		t.Fatalf("GetUint64 on missing: %v", err)
	}
}

func TestGetFloat64Errors(t *testing.T) {
	b := NewTLVBuilder()
	_ = b.Append(TagMetrics, []byte{0x01}) // 1 byte, not 8
	_, err := GetFloat64(b.Bytes(), TagMetrics)
	if err == nil {
		t.Error("expected error for wrong-size float64")
	}

	// Not found
	_, err = GetFloat64(b.Bytes(), TagSessionID)
	if err != nil {
		t.Fatalf("GetFloat64 on missing: %v", err)
	}
}

// ── TagType String ──

func TestTagTypeString(t *testing.T) {
	tests := []struct {
		tag  TagType
		want string
	}{
		{TagPayload, "payload"},
		{TagAuth, "auth"},
		{TagStreamInfo, "stream_info"},
		{TagError, "error"},
		{TagMetrics, "metrics"},
		{TagCapability, "capability"},
		{TagConfig, "config"},
		{TagFingerprint, "fingerprint"},
		{TagSessionID, "session_id"},
		{TagBandwidth, "bandwidth"},
		{TagType(0xFF), "tag(0xff)"},
	}
	for _, tc := range tests {
		got := tc.tag.String()
		if got != tc.want {
			t.Errorf("TagType(%d).String() = %q, want %q", tc.tag, got, tc.want)
		}
	}
}

// ── Error Sentinels ──

func TestTLVErrorSentinels(t *testing.T) {
	if ErrTLVTruncated == nil {
		t.Error("ErrTLVTruncated should not be nil")
	}
	if ErrTLVOverflow == nil {
		t.Error("ErrTLVOverflow should not be nil")
	}
	if ErrTLVBadVarint == nil {
		t.Error("ErrTLVBadVarint should not be nil")
	}
	if ErrTLVTagUnknown == nil {
		t.Error("ErrTLVTagUnknown should not be nil")
	}
	if ErrTLVTooLarge == nil {
		t.Error("ErrTLVTooLarge should not be nil")
	}
}

func TestTLVBuilderLen(t *testing.T) {
	b := NewTLVBuilder()
	if b.Len() != 0 {
		t.Errorf("new builder Len = %d, want 0", b.Len())
	}
	_ = b.Append(TagPayload, []byte("x"))
	if b.Len() <= 0 {
		t.Errorf("after append, Len = %d, want > 0", b.Len())
	}
}

func TestTLVBuilderGrow(t *testing.T) {
	// Append many entries to trigger buffer growth
	b := NewTLVBuilder()
	for i := 0; i < 1000; i++ {
		_ = b.Append(TagPayload, []byte("data"))
	}
	if b.Len() < 1000 {
		t.Errorf("expected large buffer, got Len=%d", b.Len())
	}
}

func TestTLVParserMultipleEntries(t *testing.T) {
	b := NewTLVBuilder()
	for i := 0; i < 10; i++ {
		_ = b.AppendUint64(TagBandwidth, uint64(i*100))
	}
	p := NewTLVParser(b.Bytes())
	for i := 0; i < 10; i++ {
		entry, err := p.Next()
		if err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
		if entry == nil {
			t.Fatalf("unexpected nil at entry %d", i)
		}
		if entry.Tag != TagBandwidth {
			t.Errorf("entry %d tag = %s, want bandwidth", i, entry.Tag)
		}
		if len(entry.Value) != 8 {
			t.Errorf("entry %d value length = %d, want 8", i, len(entry.Value))
		}
	}
	entry, err := p.Next()
	if err != nil {
		t.Fatalf("final Next: %v", err)
	}
	if entry != nil {
		t.Errorf("expected nil at end, got %+v", entry)
	}
}
