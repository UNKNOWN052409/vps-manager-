package provider

import (
	"testing"
)

func TestNewAutoReviver(t *testing.T) {
	r := NewAutoReviver()
	if r == nil {
		t.Fatal("expected non-nil")
	}
}
