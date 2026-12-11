package env

import "testing"

// TestCompileCheck ensures the env package compiles.
func TestCompileCheck(t *testing.T) {
	d := NewDetector()
	if d == nil {
		t.Fatal("expected non-nil detector")
	}
}

func TestDetector_Detect(t *testing.T) {
	d := NewDetector()
	info := d.Detect()
	if info == nil {
		t.Fatal("expected non-nil info")
	}
	if info.OS == "" {
		t.Error("expected non-empty OS")
	}
	if info.Arch == "" {
		t.Error("expected non-empty Arch")
	}
}

func TestDetector_Hostname(t *testing.T) {
	d := NewDetector()
	hostname := d.Hostname()
	if hostname == "" {
		t.Error("expected non-empty hostname")
	}
}

func TestDetector_IsContainer(t *testing.T) {
	d := NewDetector()
	_ = d.IsContainer() // should not panic
}
