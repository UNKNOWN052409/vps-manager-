package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAuditLegacyWire(t *testing.T) {
	want := []byte{1, 0, 1, 'x', 0, 0, 0, 3, 0, 1, 255}
	got := MarshalEnvBinary(Envelope{Type: "x", Data: json.RawMessage{0, 1, 255}})
	if !bytes.Equal(got, want) {
		t.Fatalf("wire changed: %x, want %x", got, want)
	}
	env, err := UnmarshalEnvBinary(want)
	if err != nil || env.Type != "x" || !bytes.Equal(env.Data, []byte{0, 1, 255}) {
		t.Fatalf("legacy decode: %+v, %v", env, err)
	}
}

func TestAuditUTF8Boundary(t *testing.T) {
	for _, prefix := range []int{65532, 65533, 65534, 65535} {
		for _, suffix := range []string{"é", "€", "😀"} {
			name := strings.Repeat("a", prefix) + suffix
			want := name
			if len(want) > 65535 {
				want = want[:65535]
				for !utf8.ValidString(want) {
					want = want[:len(want)-1]
				}
			}
			env, err := UnmarshalEnvBinary(MarshalEnvBinary(Envelope{Type: name, Data: json.RawMessage{0, 255}}))
			if err != nil || env.Type != want || !bytes.Equal(env.Data, []byte{0, 255}) {
				t.Fatalf("type boundary prefix=%d rune=%q: len=%d err=%v", prefix, suffix, len(env.Type), err)
			}
		}
	}
}

func TestAuditMalformed(t *testing.T) {
	frame := MarshalEnvBinary(Envelope{Type: "hello", Data: json.RawMessage{1, 2, 3}})
	for end := 0; end < len(frame); end++ {
		if _, err := UnmarshalEnvBinary(frame[:end]); err == nil {
			t.Fatalf("accepted truncated envelope at %d", end)
		}
	}
	for _, frame := range [][]byte{{2, 0, 0, 0, 0, 0, 0}, {1, 0, 1, 255, 0, 0, 0, 0}} {
		if _, err := UnmarshalEnvBinary(frame); err == nil {
			t.Fatalf("accepted malformed envelope: %x", frame)
		}
	}
	for _, raw := range [][]byte{{}, {0}, {0, 2, 'a'}, {0, 1, 255}} {
		if _, _, err := UnmarshalStreamDataBinary(raw); err == nil {
			t.Fatalf("accepted malformed stream payload: %x", raw)
		}
	}
}

func TestAuditDeclaredLengths(t *testing.T) {
	for _, size := range []uint32{1, 65535, 0x7fffffff, 0x80000000, 0xffffffff} {
		frame := []byte{1, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(frame[3:], size)
		if _, err := UnmarshalEnvBinary(frame); err == nil {
			t.Fatalf("accepted payload length %d without payload", size)
		}
	}
}

func TestAuditArbitraryFrames(t *testing.T) {
	rng := rand.New(rand.NewSource(54725))
	for i := 0; i < 20000; i++ {
		raw := make([]byte, rng.Intn(128))
		_, _ = rng.Read(raw)
		_, _ = UnmarshalEnvBinary(raw)
		_, _, _ = UnmarshalStreamDataBinary(raw)
	}
}

func TestAuditStreamRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(704))
	for i := 0; i < 256; i++ {
		payload := make([]byte, rng.Intn(2048))
		_, _ = rng.Read(payload)
		id := strings.Repeat("€", i)
		if i == 255 {
			id = strings.Repeat("x", 65534) + "😀"
		}
		wantID := id
		if len(wantID) > 65535 {
			wantID = strings.Repeat("x", 65534)
		}
		env, err := UnmarshalEnvBinary(MarshalStreamDataBinary(id, payload))
		if err != nil || env.Type != TypeStreamData {
			t.Fatalf("stream envelope: %v", err)
		}
		gotID, gotData, err := UnmarshalStreamDataBinary(env.Data)
		if err != nil || gotID != wantID || !bytes.Equal(gotData, payload) {
			t.Fatalf("stream roundtrip i=%d id len=%d: %v", i, len(gotID), err)
		}
	}
}
