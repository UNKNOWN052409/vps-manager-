package reimage

import (
	"testing"
)

func TestNewReImager(t *testing.T) {
	r := NewReImager()
	if r == nil { t.Fatal("expected non-nil") }
}

func TestOSSpec(t *testing.T) {
	os := OSSpec{Distro: "ubuntu", Version: "22.04", Arch: "amd64"}
	if os.Distro != "ubuntu" { t.Errorf("Distro = %q", os.Distro) }
}
