package overlay

import (
	"testing"
)

func TestNewVirtualSwitch(t *testing.T) {
	s := NewVirtualSwitch(nil)
	if s == nil {
		t.Fatal("expected non-nil")
	}
}
