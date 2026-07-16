// Package rfc defines the Fabric RFC Wire Spec — the binary packet format
// for all peer-to-peer and cell-to-core communication over UDP and WebSocket.
//
// # Wire Format
//
// Every frame begins with a fixed 30-byte header:
//
//	Offset  Size  Field        Description
//	0       4     Magic        0x52464331 ("RFC1")
//	4       1     Version      Protocol version (1)
//	5       1     FrameType    Type of frame (see FrameType enum)
//	6       4     StreamID     Unique stream identifier (big-endian uint32)
//	10      8     Seq          Monotonic sequence number (big-endian uint64)
//	18      8     Timestamp    Unix nanosecond timestamp (big-endian int64)
//	26      4     PayloadLen   Length of payload following header (big-endian uint32)
//
// Total header size: 30 bytes.
//
// After the header comes <PayloadLen> bytes of payload. The payload encoding
// depends on FrameType:
//   - Data, StreamOpen, StreamClose: TLV-encoded (see tlv.go)
//   - Auth: TLV with TagAuth
//   - AuthOK, KeepAlive, Probe, ProbeOK: zero-length payload
//   - Close, Error: TLV with TagError (optional reason string)
//   - Drain, ProbeStart: TLV with TagMetrics (optional)
//
// # Frame Types
//
//	0  Data       Bidirectional data payload (TLV: TagPayload)
//	1  Probe      Path quality probe request (no payload)
//	2  ProbeOK    Path quality probe response (no payload)
//	3  Auth       Authentication request (TLV: TagAuth with token)
//	4  AuthOK     Authentication accepted (no payload)
//	5  Close      Graceful connection close (TLV: TagError optional)
//	6  KeepAlive  Heartbeat / keepalive (no payload)
//	7  StreamOpen Open a new logical stream (TLV: TagStreamInfo)
//	8  StreamClose Close a logical stream (no payload)
//	9  Error      Error notification (TLV: TagError)
//	10 Drain      Draining signal — no new streams (no payload)
//	11 ProbeStart Start of probe burst sequence (TLV: TagMetrics optional)
//
// # Port
//
// Default UDP port: 37893 (same as bond package default).
//
// # Keepalive
//
// Recommended interval: 5 seconds. After 3 missed intervals (15s),
// the connection may be considered stale and subject to timeout.
package rfc

import (
	"encoding/binary"
	"fmt"
	"time"
)

// ── Constants ──

const (
	// Magic identifies the Fabric RFC Wire Spec protocol.
	Magic = 0x52464331 // "RFC1" in ASCII

	// Version is the current wire protocol version.
	Version = 1

	// HeaderSize is the fixed frame header size in bytes.
	HeaderSize = 30

	// DefaultPort is the default UDP port for the protocol.
	DefaultPort = 37893

	// MaxPayloadLen is the maximum allowed payload length (16 MiB).
	MaxPayloadLen = 16 * 1024 * 1024

	// KeepAliveInterval is the recommended keepalive interval.
	KeepAliveInterval = 5 * time.Second

	// StaleTimeout is how long without frames before a connection is stale.
	StaleTimeout = 15 * time.Second
)

// ── Frame Type ──

// FrameType identifies the type of a frame.
type FrameType uint8

const (
	FrameData       FrameType = 0  // Data payload
	FrameProbe      FrameType = 1  // Path quality probe
	FrameProbeOK    FrameType = 2  // Probe response
	FrameAuth       FrameType = 3  // Authentication
	FrameAuthOK     FrameType = 4  // Auth accepted
	FrameClose      FrameType = 5  // Graceful close
	FrameKeepAlive  FrameType = 6  // Heartbeat
	FrameStreamOpen FrameType = 7  // Open logical stream
	FrameStreamClose FrameType = 8  // Close logical stream
	FrameError      FrameType = 9  // Error notification
	FrameDrain      FrameType = 10 // Draining signal
	FrameProbeStart FrameType = 11 // Start of probe burst
)

// String returns a human-readable frame type name.
func (ft FrameType) String() string {
	switch ft {
	case FrameData:
		return "data"
	case FrameProbe:
		return "probe"
	case FrameProbeOK:
		return "probe_ok"
	case FrameAuth:
		return "auth"
	case FrameAuthOK:
		return "auth_ok"
	case FrameClose:
		return "close"
	case FrameKeepAlive:
		return "keepalive"
	case FrameStreamOpen:
		return "stream_open"
	case FrameStreamClose:
		return "stream_close"
	case FrameError:
		return "error"
	case FrameDrain:
		return "drain"
	case FrameProbeStart:
		return "probe_start"
	default:
		return fmt.Sprintf("unknown(0x%02x)", uint8(ft))
	}
}

// ── Frame Header ──

// FrameHeader is the fixed-size header preceding every frame.
type FrameHeader struct {
	Magic      uint32
	Version    uint8
	FrameType  FrameType
	StreamID   uint32
	Seq        uint64
	Timestamp  int64 // unix nano
	PayloadLen uint32
}

// MarshalFrame serializes a FrameHeader into buf.
// buf must be at least HeaderSize (30) bytes.
// Returns the header bytes (subslice of buf).
func MarshalFrame(h *FrameHeader, buf []byte) ([]byte, error) {
	if len(buf) < HeaderSize {
		return nil, fmt.Errorf("rfc: buffer too small for frame header: need %d, have %d", HeaderSize, len(buf))
	}
	if h.Magic == 0 {
		h.Magic = Magic
	}
	if h.Version == 0 {
		h.Version = Version
	}
	if h.PayloadLen > MaxPayloadLen {
		return nil, fmt.Errorf("rfc: payload length %d exceeds max %d", h.PayloadLen, MaxPayloadLen)
	}

	binary.BigEndian.PutUint32(buf[0:4], h.Magic)
	buf[4] = h.Version
	buf[5] = uint8(h.FrameType)
	binary.BigEndian.PutUint32(buf[6:10], h.StreamID)
	binary.BigEndian.PutUint64(buf[10:18], h.Seq)
	binary.BigEndian.PutUint64(buf[18:26], uint64(h.Timestamp))
	binary.BigEndian.PutUint32(buf[26:30], h.PayloadLen)
	return buf[:HeaderSize], nil
}

// UnmarshalFrame parses a FrameHeader from buf.
// buf must be at least HeaderSize (30) bytes.
func UnmarshalFrame(buf []byte) (*FrameHeader, error) {
	if len(buf) < HeaderSize {
		return nil, fmt.Errorf("rfc: frame header too short: need %d, have %d", HeaderSize, len(buf))
	}
	magic := binary.BigEndian.Uint32(buf[0:4])
	if magic != Magic {
		return nil, fmt.Errorf("rfc: invalid magic: 0x%08x (expected 0x%08x)", magic, Magic)
	}
	ver := buf[4]
	if ver != Version {
		return nil, fmt.Errorf("rfc: unsupported version %d (expected %d)", ver, Version)
	}
	payloadLen := binary.BigEndian.Uint32(buf[26:30])
	if payloadLen > MaxPayloadLen {
		return nil, fmt.Errorf("rfc: payload length %d exceeds max %d", payloadLen, MaxPayloadLen)
	}

	return &FrameHeader{
		Magic:      magic,
		Version:    ver,
		FrameType:  FrameType(buf[5]),
		StreamID:   binary.BigEndian.Uint32(buf[6:10]),
		Seq:        binary.BigEndian.Uint64(buf[10:18]),
		Timestamp:  int64(binary.BigEndian.Uint64(buf[18:26])),
		PayloadLen: payloadLen,
	}, nil
}

// NewFrameHeader creates a FrameHeader with defaults for the given frame type.
func NewFrameHeader(ft FrameType, streamID uint32, seq uint64) *FrameHeader {
	return &FrameHeader{
		Magic:     Magic,
		Version:   Version,
		FrameType: ft,
		StreamID:  streamID,
		Seq:       seq,
		Timestamp: time.Now().UnixNano(),
	}
}

// HasPayload returns true if this frame type typically carries a payload.
func (ft FrameType) HasPayload() bool {
	switch ft {
	case FrameData, FrameAuth, FrameClose, FrameError, FrameStreamOpen, FrameProbeStart:
		return true
	default:
		return false
	}
}

// MaxFrameSize returns the maximum allowed frame size (header + payload).
func MaxFrameSize() int {
	return HeaderSize + MaxPayloadLen
}

// ── Validating frame with payload bounds ──

// FrameBounds checks that payload fits inside a buffer after the header.
// Returns the payload slice or an error if bounds are exceeded.
func FrameBounds(hdr *FrameHeader, buf []byte) ([]byte, error) {
	need := HeaderSize + int(hdr.PayloadLen)
	if len(buf) < need {
		return nil, fmt.Errorf("rfc: frame too short: need %d bytes for %d payload, have %d",
			need, hdr.PayloadLen, len(buf))
	}
	return buf[HeaderSize:HeaderSize], nil
}

// IsZero returns true if the header is uninitialized.
func (h *FrameHeader) IsZero() bool {
	return h.Magic == 0 && h.Version == 0 && h.FrameType == 0 && h.StreamID == 0 && h.Seq == 0 && h.Timestamp == 0 && h.PayloadLen == 0
}

// String returns a readable summary of the header.
func (h *FrameHeader) String() string {
	if h == nil {
		return "<nil>"
	}
	return fmt.Sprintf("type=%s stream=%d seq=%d ts=%d payload=%d",
		h.FrameType, h.StreamID, h.Seq, h.Timestamp, h.PayloadLen)
}

// ── Timestamp helpers ──

// SetTimestampNow sets the timestamp to the current time.
func (h *FrameHeader) SetTimestampNow() {
	h.Timestamp = time.Now().UnixNano()
}

// TimestampTime returns the header timestamp as a time.Time.
func (h *FrameHeader) TimestampTime() time.Time {
	return time.Unix(0, h.Timestamp)
}
