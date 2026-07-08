package learnsched

import (
	"testing"
)

func TestNewScheduler(t *testing.T) {
	s := NewScheduler()
	if s == nil {
		t.Fatal("expected non-nil")
	}
}

func TestCreateShadow(t *testing.T) {
	s := NewScheduler()
	shadow := s.CreateShadow("primary-1", "shadow-1", "wl-1")
	if shadow == nil {
		t.Fatal("expected non-nil")
	}
	if shadow.PrimaryNodeID != "primary-1" {
		t.Errorf("PrimaryNodeID = %q", shadow.PrimaryNodeID)
	}
}
