package protocol

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBinaryEnvelopeWireBytes(t *testing.T) {
	tests := []struct {
		name    string
		typeID  string
		payload []byte
		wire    []byte
	}{
		{"empty", "", nil, []byte("\x01\x00\x00\x00\x00\x00\x00")},
		{"raw payload", "ping", []byte{0x00, 0xff, 0x80}, []byte("\x01\x00\x04ping\x00\x00\x00\x03\x00\xff\x80")},
		{"multibyte", "é雪🙂", []byte{0x00, 0xff, 0x80}, []byte("\x01\x00\x09é雪🙂\x00\x00\x00\x03\x00\xff\x80")},
		{"NUL and replacement rune", "\x00\uFFFD", nil, []byte("\x01\x00\x04\x00\uFFFD\x00\x00\x00\x00")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MarshalEnvBinary(Envelope{Type: tt.typeID, Data: tt.payload}); !bytes.Equal(got, tt.wire) {
				t.Fatalf("wire = %x, want %x", got, tt.wire)
			}
			got, err := UnmarshalEnvBinary(tt.wire)
			if err != nil {
				t.Fatal(err)
			}
			if got.Type != tt.typeID || !bytes.Equal(got.Data, tt.payload) {
				t.Fatalf("decoded (%q, %x), want (%q, %x)", got.Type, got.Data, tt.typeID, tt.payload)
			}
		})
	}
}

func TestStreamDataBinaryWireBytes(t *testing.T) {
	tests := []struct {
		name    string
		id      string
		payload []byte
		wire    []byte
	}{
		{"empty", "", nil, []byte("\x01\x00\x0bstream_data\x00\x00\x00\x02\x00\x00")},
		{"raw payload", "s1", []byte{0x00, 0xff}, []byte("\x01\x00\x0bstream_data\x00\x00\x00\x06\x00\x02s1\x00\xff")},
		{"multibyte", "é雪🙂", []byte{0x00, 0xff, 0x80}, []byte("\x01\x00\x0bstream_data\x00\x00\x00\x0e\x00\x09é雪🙂\x00\xff\x80")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MarshalStreamDataBinary(tt.id, tt.payload); !bytes.Equal(got, tt.wire) {
				t.Fatalf("wire = %x, want %x", got, tt.wire)
			}
			env, err := UnmarshalEnvBinary(tt.wire)
			if err != nil {
				t.Fatal(err)
			}
			if env.Type != TypeStreamData {
				t.Fatalf("type = %q, want %q", env.Type, TypeStreamData)
			}
			id, payload, err := UnmarshalStreamDataBinary(env.Data)
			if err != nil {
				t.Fatal(err)
			}
			if id != tt.id || !bytes.Equal(payload, tt.payload) {
				t.Fatalf("decoded (%q, %x), want (%q, %x)", id, payload, tt.id, tt.payload)
			}
		})
	}
}

func TestBinaryEnvelopeRejectsMalformedLengths(t *testing.T) {
	tests := []struct {
		name string
		wire []byte
	}{
		{"nil", nil},
		{"empty", []byte{}},
		{"bad magic", []byte("\x02\x00\x00\x00\x00\x00\x00")},
		{"missing type", []byte("\x01\x00\x01\x00\x00\x00\x00")},
		{"partial data length", []byte("\x01\x00\x01x\x00\x00\x00")},
		{"max type length", []byte("\x01\xff\xff\x00\x00\x00\x00")},
		{"missing payload", []byte("\x01\x00\x00\x00\x00\x00\x01")},
		{"trailing byte", []byte("\x01\x00\x00\x00\x00\x00\x00x")},
		{"concatenated envelopes", []byte("\x01\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := UnmarshalEnvBinary(tt.wire)
			if err == nil {
				t.Fatal("accepted malformed envelope")
			}
			if env.Type != "" || env.Data != nil {
				t.Fatal("returned a partial envelope on error")
			}
		})
	}

	// These lengths used to become negative ints or overflow header arithmetic
	// on 386. The same cases must return errors on both 386 and amd64.
	for _, declared := range []uint32{1, 0x7ffffff8, 0x7fffffff, 0x80000000, 0xfffffff9, 0xffffffff} {
		wire := []byte("\x01\x00\x00\x00\x00\x00\x00")
		binary.BigEndian.PutUint32(wire[3:], declared)
		if _, err := UnmarshalEnvBinary(wire); err == nil {
			t.Errorf("accepted declared payload length %#x with no payload", declared)
		}
	}
}

func TestBinaryEnvelopeRejectsEveryTruncation(t *testing.T) {
	wire := []byte("\x01\x00\x03雪\x00\x00\x00\x03\x00\xff\x80")
	for length := 0; length < len(wire); length++ {
		if _, err := UnmarshalEnvBinary(wire[:length]); err == nil {
			t.Errorf("accepted envelope truncated to %d bytes", length)
		}
	}
}

func TestStreamDataBinaryRejectsMalformedLengths(t *testing.T) {
	for _, wire := range [][]byte{nil, {}, {0x00}, {0x00, 0x01}, {0x00, 0x02, 'x'}, {0xff, 0xff}} {
		id, payload, err := UnmarshalStreamDataBinary(wire)
		if err == nil {
			t.Errorf("accepted malformed stream data %x", wire)
		}
		if id != "" || payload != nil {
			t.Errorf("returned partial stream data on error for %x", wire)
		}
	}
}

func TestBinaryCodecsRejectInvalidUTF8(t *testing.T) {
	invalidIDs := []string{
		"\xff",
		"\x80",
		// Overlong encoding.
		"\xc0\xaf",
		// Incomplete rune.
		"\xe2\x82",
		// Surrogate code point.
		"\xed\xa0\x80",
		// Above the Unicode maximum.
		"\xf4\x90\x80\x80",
		// Invalid suffix must not disappear in truncation.
		strings.Repeat("a", 65535) + "\xff",
	}
	for index, invalid := range invalidIDs {
		// The over-limit case is an encoder check; the others fit a uint16.
		if len(invalid) <= 65535 {
			wire := make([]byte, 7+len(invalid))
			wire[0] = 0x01
			binary.BigEndian.PutUint16(wire[1:3], uint16(len(invalid)))
			copy(wire[3:], invalid)
			if _, err := UnmarshalEnvBinary(wire); err == nil {
				t.Errorf("accepted non-UTF-8 envelope type in case %d", index)
			}
			stream := make([]byte, 2+len(invalid))
			binary.BigEndian.PutUint16(stream[:2], uint16(len(invalid)))
			copy(stream[2:], invalid)
			if _, _, err := UnmarshalStreamDataBinary(stream); err == nil {
				t.Errorf("accepted non-UTF-8 stream ID in case %d", index)
			}
		}
		if got := MarshalEnvBinary(Envelope{Type: invalid}); got != nil {
			t.Errorf("encoded non-UTF-8 envelope type in case %d", index)
		}
		if got := MarshalStreamDataBinary(invalid, []byte{0xff}); got != nil {
			t.Errorf("encoded non-UTF-8 stream ID in case %d", index)
		}
	}
}

func TestBinaryIdentifierRuneBoundaries(t *testing.T) {
	const limit = 65535
	type identifierCase struct {
		name  string
		input string
		want  string
	}
	tests := []identifierCase{
		{"empty", "", ""},
		{"short unicode", "é雪🙂\x00\uFFFD", "é雪🙂\x00\uFFFD"},
		{"ASCII at limit", strings.Repeat("a", limit), strings.Repeat("a", limit)},
		{"ASCII over limit", strings.Repeat("a", limit+1), strings.Repeat("a", limit)},
	}
	for _, runeText := range []string{"é", "雪", "🙂", "\uFFFD"} {
		prefix := strings.Repeat("a", limit-len(runeText))
		atLimit := prefix + runeText
		tests = append(tests,
			identifierCase{runeText + " at limit", atLimit, atLimit},
			identifierCase{runeText + " aligned overflow", atLimit + "tail", atLimit},
		)
		for available := 1; available < len(runeText); available++ {
			prefix := strings.Repeat("a", limit-available)
			tests = append(tests, identifierCase{runeText + " split", prefix + runeText + "tail", prefix})
		}
		count := limit / len(runeText)
		tests = append(tests, identifierCase{
			runeText + " repeated", strings.Repeat(runeText, count+1), strings.Repeat(runeText, count),
		})
	}

	payload := []byte{0x00, 0xff, 0x80, 0x01, 0x7f}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := MarshalEnvBinary(Envelope{Type: tt.input, Data: payload})
			env, err := UnmarshalEnvBinary(wire)
			if err != nil {
				t.Fatal(err)
			}
			if env.Type != tt.want || !utf8.ValidString(env.Type) || !bytes.Equal(env.Data, payload) {
				t.Fatalf("envelope round trip: type length %d, want %d; payload %x", len(env.Type), len(tt.want), env.Data)
			}

			wire = MarshalStreamDataBinary(tt.input, payload)
			env, err = UnmarshalEnvBinary(wire)
			if err != nil {
				t.Fatal(err)
			}
			id, gotPayload, err := UnmarshalStreamDataBinary(env.Data)
			if err != nil {
				t.Fatal(err)
			}
			if id != tt.want || !utf8.ValidString(id) || !bytes.Equal(gotPayload, payload) {
				t.Fatalf("stream round trip: ID length %d, want %d; payload %x", len(id), len(tt.want), gotPayload)
			}
		})
	}
}

func FuzzUnmarshalEnvBinary(f *testing.F) {
	for _, seed := range [][]byte{
		{},
		{0x01},
		[]byte("\x01\x00\x00\x00\x00\x00\x00"),
		[]byte("\x01\x00\x03雪\x00\x00\x00\x03\x00\xff\x80"),
		[]byte("\x01\x00\x01\xff\x00\x00\x00\x00"),
		[]byte("\x01\x00\x00\x80\x00\x00\x00"),
		[]byte("\x01\x00\x00\xff\xff\xff\xff"),
		[]byte("\x01\x00\x00\x00\x00\x00\x00x"),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, wire []byte) {
		env, err := UnmarshalEnvBinary(wire)
		if err != nil {
			return
		}
		if !utf8.ValidString(env.Type) {
			t.Fatal("accepted non-UTF-8 envelope type")
		}
		if got := MarshalEnvBinary(env); !bytes.Equal(got, wire) {
			t.Fatalf("successful decode changed wire bytes: got %x, want %x", got, wire)
		}
	})
}

func FuzzUnmarshalStreamDataBinary(f *testing.F) {
	for _, seed := range [][]byte{
		{},
		{0x00},
		{0x00, 0x00},
		{0xff, 0xff},
		{0x00, 0x01, 0xff},
		[]byte("\x00\x03雪\x00\xff\x80"),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		id, payload, err := UnmarshalStreamDataBinary(data)
		if err != nil {
			return
		}
		if !utf8.ValidString(id) {
			t.Fatal("accepted non-UTF-8 stream ID")
		}
		env, err := UnmarshalEnvBinary(MarshalStreamDataBinary(id, payload))
		if err != nil {
			t.Fatal(err)
		}
		if env.Type != TypeStreamData || !bytes.Equal(env.Data, data) {
			t.Fatal("successful stream decode changed wire bytes")
		}
	})
}
