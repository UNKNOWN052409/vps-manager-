package rfc

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func TestFrameTypeString(t *testing.T) {
	tests := []struct {
		ft   FrameType
		want string
	}{
		{FrameData, "data"},
		{FrameProbe, "probe"},
		{FrameProbeOK, "probe_ok"},
		{FrameAuth, "auth"},
		{FrameAuthOK, "auth_ok"},
		{FrameClose, "close"},
		{FrameKeepAlive, "keepalive"},
		{FrameStreamOpen, "stream_open"},
		{FrameStreamClose, "stream_close"},
		{FrameError, "error"},
		{FrameDrain, "drain"},
		{FrameProbeStart, "probe_start"},
		{FrameType(255), "unknown(0xff)"},
	}
	for _, tc := range tests {
		got := tc.ft.String()
		if got != tc.want {
			t.Errorf("FrameType(%d).String() = %q, want %q", tc.ft, got, tc.want)
		}
	}
}

func TestFrameTypeHasPayload(t *testing.T) {
	tests := []struct {
		ft   FrameType
		want bool
	}{
		{FrameData, true},
		{FrameAuth, true},
		{FrameClose, true},
		{FrameError, true},
		{FrameStreamOpen, true},
		{FrameProbeStart, true},
		{FrameProbe, false},
		{FrameProbeOK, false},
		{FrameAuthOK, false},
		{FrameKeepAlive, false},
		{FrameStreamClose, false},
		{FrameDrain, false},
	}
	for _, tc := range tests {
		got := tc.ft.HasPayload()
		if got != tc.want {
			t.Errorf("FrameType(%d).HasPayload() = %v, want %v", tc.ft, got, tc.want)
		}
	}
}

func TestMaxFrameSize(t *testing.T) {
	got := MaxFrameSize()
	want := HeaderSize + MaxPayloadLen
	if got != want {
		t.Errorf("MaxFrameSize() = %d, want %d", got, want)
	}
}

func TestNewFrameHeaderDefaults(t *testing.T) {
	h := NewFrameHeader(FrameData, 42, 99)
	if h.Magic != Magic {
		t.Errorf("Magic = 0x%08x, want 0x%08x", h.Magic, Magic)
	}
	if h.Version != Version {
		t.Errorf("Version = %d, want %d", h.Version, Version)
	}
	if h.FrameType != FrameData {
		t.Errorf("FrameType = %d, want %d", h.FrameType, FrameData)
	}
	if h.StreamID != 42 {
		t.Errorf("StreamID = %d, want 42", h.StreamID)
	}
	if h.Seq != 99 {
		t.Errorf("Seq = %d, want 99", h.Seq)
	}
	if h.Timestamp == 0 {
		t.Error("Timestamp should be set to nonzero")
	}
}

func TestFrameHeaderIsZero(t *testing.T) {
	h := &FrameHeader{}
	if !h.IsZero() {
		t.Error("zero FrameHeader should report IsZero() = true")
	}
	h.Magic = Magic
	_ = h.IsZero() // still has some fields zero, but Magic is set
}

func TestFrameHeaderMarshalUnmarshalRoundTrip(t *testing.T) {
	original := &FrameHeader{
		Magic:      Magic,
		Version:    Version,
		FrameType:  FrameData,
		StreamID:   12345,
		Seq:        67890,
		Timestamp:  time.Now().UnixNano(),
		PayloadLen: 4096,
	}

	buf := make([]byte, HeaderSize+4096)
	marshaled, err := MarshalFrame(original, buf)
	if err != nil {
		t.Fatalf("MarshalFrame: %v", err)
	}
	if len(marshaled) != HeaderSize {
		t.Fatalf("marshaled length = %d, want %d", len(marshaled), HeaderSize)
	}

	parsed, err := UnmarshalFrame(buf)
	if err != nil {
		t.Fatalf("UnmarshalFrame: %v", err)
	}

	if parsed.Magic != original.Magic {
		t.Errorf("Magic = 0x%08x, want 0x%08x", parsed.Magic, original.Magic)
	}
	if parsed.Version != original.Version {
		t.Errorf("Version = %d, want %d", parsed.Version, original.Version)
	}
	if parsed.FrameType != original.FrameType {
		t.Errorf("FrameType = %d, want %d", parsed.FrameType, original.FrameType)
	}
	if parsed.StreamID != original.StreamID {
		t.Errorf("StreamID = %d, want %d", parsed.StreamID, original.StreamID)
	}
	if parsed.Seq != original.Seq {
		t.Errorf("Seq = %d, want %d", parsed.Seq, original.Seq)
	}
	if parsed.Timestamp != original.Timestamp {
		t.Errorf("Timestamp = %d, want %d", parsed.Timestamp, original.Timestamp)
	}
	if parsed.PayloadLen != original.PayloadLen {
		t.Errorf("PayloadLen = %d, want %d", parsed.PayloadLen, original.PayloadLen)
	}
}

func TestMarshalFrame_BufferTooSmall(t *testing.T) {
	h := NewFrameHeader(FrameData, 0, 0)
	buf := make([]byte, HeaderSize-1)
	_, err := MarshalFrame(h, buf)
	if err == nil {
		t.Fatal("expected error for buffer too small")
	}
}

func TestMarshalFrame_PayloadLenExceedsMax(t *testing.T) {
	h := NewFrameHeader(FrameData, 0, 0)
	h.PayloadLen = MaxPayloadLen + 1
	buf := make([]byte, HeaderSize+MaxPayloadLen+10)
	_, err := MarshalFrame(h, buf)
	if err == nil {
		t.Fatal("expected error for payload len exceeding MaxPayloadLen")
	}
}

func TestUnmarshalFrame_BufferTooSmall(t *testing.T) {
	buf := make([]byte, HeaderSize-1)
	_, err := UnmarshalFrame(buf)
	if err == nil {
		t.Fatal("expected error for buffer too small")
	}
}

func TestUnmarshalFrame_InvalidMagic(t *testing.T) {
	buf := make([]byte, HeaderSize)
	binary.BigEndian.PutUint32(buf[0:4], 0xDEADBEEF)
	buf[4] = Version
	_, err := UnmarshalFrame(buf)
	if err == nil {
		t.Fatal("expected error for invalid magic")
	}
}

func TestUnmarshalFrame_InvalidVersion(t *testing.T) {
	buf := make([]byte, HeaderSize)
	binary.BigEndian.PutUint32(buf[0:4], Magic)
	buf[4] = 99 // bad version
	_, err := UnmarshalFrame(buf)
	if err == nil {
		t.Fatal("expected error for invalid version")
	}
}

func TestUnmarshalFrame_PayloadLenExceedsMax(t *testing.T) {
	buf := make([]byte, HeaderSize)
	binary.BigEndian.PutUint32(buf[0:4], Magic)
	buf[4] = Version
	binary.BigEndian.PutUint32(buf[26:30], MaxPayloadLen+1)
	_, err := UnmarshalFrame(buf)
	if err == nil {
		t.Fatal("expected error for payload len exceeding MaxPayloadLen")
	}
}

func TestMarshalFrame_MagicVersionZeroAreOverridden(t *testing.T) {
	h := &FrameHeader{
		Magic:      0, // should be overridden
		Version:    0, // should be overridden
		FrameType:  FrameData,
		PayloadLen: 100,
	}
	buf := make([]byte, HeaderSize+100)
	marshaled, err := MarshalFrame(h, buf)
	if err != nil {
		t.Fatalf("MarshalFrame: %v", err)
	}
	parsed, _ := UnmarshalFrame(marshaled)
	if parsed.Magic != Magic {
		t.Errorf("Magic = 0x%08x, want 0x%08x", parsed.Magic, Magic)
	}
	if parsed.Version != Version {
		t.Errorf("Version = %d, want %d", parsed.Version, Version)
	}
}

func TestFrameBounds_ShortBuffer(t *testing.T) {
	h := &FrameHeader{PayloadLen: 50}
	buf := make([]byte, HeaderSize+10) // too short
	_, err := FrameBounds(h, buf)
	if err == nil {
		t.Error("expected error for too-short buffer")
	}
}

func TestFrameBounds_Valid(t *testing.T) {
	h := &FrameHeader{PayloadLen: 50}
	buf := make([]byte, HeaderSize+50)
	payload, err := FrameBounds(h, buf)
	if err != nil {
		t.Fatalf("FrameBounds: %v", err)
	}
	if len(payload) != 0 {
		t.Errorf("payload slice length = %d, want 0 (empty)", len(payload))
	}
}

func TestFrameHeaderSetTimestampNow(t *testing.T) {
	h := &FrameHeader{}
	before := time.Now().UnixNano()
	h.SetTimestampNow()
	after := time.Now().UnixNano()
	if h.Timestamp < before || h.Timestamp > after {
		t.Errorf("Timestamp %d not in range [%d, %d]", h.Timestamp, before, after)
	}
}

func TestFrameHeaderTimestampTime(t *testing.T) {
	now := time.Now()
	h := &FrameHeader{Timestamp: now.UnixNano()}
	ts := h.TimestampTime()
	if ts.UnixNano() != now.UnixNano() {
		t.Errorf("TimestampTime() = %v, want %v", ts, now)
	}
}

func TestFrameHeaderString(t *testing.T) {
	h := &FrameHeader{
		FrameType:  FrameData,
		StreamID:   1,
		Seq:        2,
		Timestamp:  1000,
		PayloadLen: 64,
	}
	s := h.String()
	if s == "" {
		t.Error("String() should not be empty")
	}
	// nil header
	var nilH *FrameHeader
	if nilH.String() != "<nil>" {
		t.Errorf("nil header String() = %q, want %q", nilH.String(), "<nil>")
	}
}

func TestConstants(t *testing.T) {
	if Magic != 0x52464331 {
		t.Errorf("Magic = 0x%08x, want 0x52464331", Magic)
	}
	if Version != 1 {
		t.Errorf("Version = %d, want 1", Version)
	}
	if HeaderSize != 30 {
		t.Errorf("HeaderSize = %d, want 30", HeaderSize)
	}
	if DefaultPort != 37893 {
		t.Errorf("DefaultPort = %d, want 37893", DefaultPort)
	}
	if MaxPayloadLen != 16*1024*1024 {
		t.Errorf("MaxPayloadLen = %d, want %d", MaxPayloadLen, 16*1024*1024)
	}
	if KeepAliveInterval != 5*time.Second {
		t.Errorf("KeepAliveInterval = %v, want 5s", KeepAliveInterval)
	}
	if StaleTimeout != 15*time.Second {
		t.Errorf("StaleTimeout = %v, want 15s", StaleTimeout)
	}
}

func TestMarshalUnmarshalAllFrameTypes(t *testing.T) {
	types := []FrameType{
		FrameData, FrameProbe, FrameProbeOK, FrameAuth, FrameAuthOK,
		FrameClose, FrameKeepAlive, FrameStreamOpen, FrameStreamClose,
		FrameError, FrameDrain, FrameProbeStart,
	}
	for _, ft := range types {
		t.Run(ft.String(), func(t *testing.T) {
			h := NewFrameHeader(ft, 1, 1)
			buf := make([]byte, HeaderSize+MaxPayloadLen)
			m, err := MarshalFrame(h, buf)
			if err != nil {
				t.Fatalf("MarshalFrame: %v", err)
			}
			got, err := UnmarshalFrame(m)
			if err != nil {
				t.Fatalf("UnmarshalFrame: %v", err)
			}
			if got.FrameType != ft {
				t.Errorf("FrameType = %d, want %d", got.FrameType, ft)
			}
		})
	}
}

func TestMaxUint32PayloadLen(t *testing.T) {
	// PayloadLen is uint32, but MaxPayloadLen is lower. Ensure MaxPayloadLen is uint32-encodable.
	if MaxPayloadLen > math.MaxUint32 {
		t.Error("MaxPayloadLen exceeds uint32 max")
	}
}

func TestFrameHeaderNoPanicOnZero(t *testing.T) {
	// Ensure no panic on zero header
	h := &FrameHeader{}
	_ = h.String()
	_ = h.IsZero()
	_ = h.TimestampTime()
}

