package compat

import (
	"context"
	"testing"
)

// ═════════════════════════════════════════════════════════════════════
// ProtocolVersion
// ═════════════════════════════════════════════════════════════════════

func TestProtocolVersionString(t *testing.T) {
	v := ProtocolVersion{Major: 1, Minor: 2, Patch: 3}
	if s := v.String(); s != "1.2.3" {
		t.Fatalf("expected '1.2.3', got %q", s)
	}
}

func TestProtocolVersionZeroString(t *testing.T) {
	v := ProtocolVersion{}
	if s := v.String(); s != "0.0.0" {
		t.Fatalf("expected '0.0.0', got %q", s)
	}
}

func TestProtocolVersionCompareEqual(t *testing.T) {
	a := ProtocolVersion{Major: 1, Minor: 0, Patch: 0}
	b := ProtocolVersion{Major: 1, Minor: 0, Patch: 0}
	if c := a.Compare(b); c != 0 {
		t.Fatalf("expected 0, got %d", c)
	}
}

func TestProtocolVersionCompareLess(t *testing.T) {
	a := ProtocolVersion{Major: 1, Minor: 0, Patch: 0}
	b := ProtocolVersion{Major: 2, Minor: 0, Patch: 0}
	if c := a.Compare(b); c != -1 {
		t.Fatalf("expected -1, got %d", c)
	}
}

func TestProtocolVersionCompareGreater(t *testing.T) {
	a := ProtocolVersion{Major: 2, Minor: 0, Patch: 0}
	b := ProtocolVersion{Major: 1, Minor: 0, Patch: 0}
	if c := a.Compare(b); c != 1 {
		t.Fatalf("expected 1, got %d", c)
	}
}

func TestProtocolVersionCompareMinor(t *testing.T) {
	a := ProtocolVersion{Major: 1, Minor: 5, Patch: 0}
	b := ProtocolVersion{Major: 1, Minor: 3, Patch: 0}
	if c := a.Compare(b); c != 1 {
		t.Fatalf("expected 1, got %d", c)
	}
}

func TestProtocolVersionComparePatch(t *testing.T) {
	a := ProtocolVersion{Major: 1, Minor: 0, Patch: 2}
	b := ProtocolVersion{Major: 1, Minor: 0, Patch: 5}
	if c := a.Compare(b); c != -1 {
		t.Fatalf("expected -1, got %d", c)
	}
}

// ═════════════════════════════════════════════════════════════════════
// LayerImpl
// ═════════════════════════════════════════════════════════════════════

func TestNewLayer(t *testing.T) {
	l := NewLayer()
	if l == nil {
		t.Fatal("NewLayer returned nil")
	}
	v := l.SupportedVersions()
	if len(v) != 1 {
		t.Fatalf("expected 1 supported version, got %d", len(v))
	}
	if v[0].Compare(ProtocolVersion{Major: 1, Minor: 0, Patch: 0}) != 0 {
		t.Fatalf("expected 1.0.0, got %s", v[0].String())
	}
}

func TestLayerImplNegotiateExact(t *testing.T) {
	l := NewLayer()
	v, err := l.Negotiate(context.Background(), []ProtocolVersion{
		{Major: 1, Minor: 0, Patch: 0},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.Major != 1 || v.Minor != 0 || v.Patch != 0 {
		t.Fatalf("expected 1.0.0, got %s", v.String())
	}
}

func TestLayerImplNegotiateFallback(t *testing.T) {
	l := NewLayer()
	v, err := l.Negotiate(context.Background(), []ProtocolVersion{
		{Major: 1, Minor: 2, Patch: 0},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v.Major != 1 || v.Minor != 0 || v.Patch != 0 {
		t.Fatalf("expected 1.0.0 (fallback), got %s", v.String())
	}
}

func TestLayerImplNegotiateNoMatch(t *testing.T) {
	l := NewLayer()
	_, err := l.Negotiate(context.Background(), []ProtocolVersion{
		{Major: 2, Minor: 0, Patch: 0},
	})
	if err == nil {
		t.Fatal("expected error for no compatible version")
	}
}

func TestLayerImplNegotiateEmpty(t *testing.T) {
	l := NewLayer()
	_, err := l.Negotiate(context.Background(), []ProtocolVersion{})
	if err == nil {
		t.Fatal("expected error for empty client versions")
	}
}

func TestLayerImplTranslatePassthrough(t *testing.T) {
	l := NewLayer()
	v := ProtocolVersion{Major: 1, Minor: 0, Patch: 0}
	msg := []byte("hello")
	out, err := l.Translate(context.Background(), msg, v, v)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(out) != "hello" {
		t.Fatalf("expected 'hello', got %q", string(out))
	}
}

func TestLayerImplTranslateUnknownFrom(t *testing.T) {
	l := NewLayer()
	from := ProtocolVersion{Major: 1, Minor: 5, Patch: 0}
	to := ProtocolVersion{Major: 1, Minor: 0, Patch: 0}
	msg := []byte("passthrough")
	out, err := l.Translate(context.Background(), msg, from, to)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// No translator registered for 1.5.0, so passthrough
	if string(out) != "passthrough" {
		t.Fatalf("expected 'passthrough', got %q", string(out))
	}
}

func TestLayerImplSupportsVersion(t *testing.T) {
	l := NewLayer()
	if !l.SupportsVersion(ProtocolVersion{Major: 1, Minor: 0, Patch: 0}) {
		t.Fatal("expected 1.0.0 to be supported")
	}
	if l.SupportsVersion(ProtocolVersion{Major: 2, Minor: 0, Patch: 0}) {
		t.Fatal("expected 2.0.0 to NOT be supported")
	}
	if l.SupportsVersion(ProtocolVersion{Major: 0, Minor: 0, Patch: 0}) {
		t.Fatal("expected 0.0.0 to NOT be supported")
	}
}

func TestLayerImplSupportedVersionsCopySafety(t *testing.T) {
	l := NewLayer()
	sv := l.SupportedVersions()
	// Modify the returned slice — should not affect the layer
	sv[0] = ProtocolVersion{Major: 999, Minor: 999, Patch: 999}

	sv2 := l.SupportedVersions()
	if sv2[0].Major != 1 || sv2[0].Minor != 0 || sv2[0].Patch != 0 {
		t.Fatalf("original modified! got %s", sv2[0].String())
	}
}
