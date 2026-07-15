package gpumanager

import (
	"testing"
)

func TestNewGPUAllocatorBasic(t *testing.T) {
	a := NewGPUAllocator(nil)
	if a == nil {
		t.Fatal("expected non-nil")
	}
}

func TestGPURequirement(t *testing.T) {
	req := GPURequirement{MinVRAMGB: 80, MinGPUs: 4, PreferredGPU: "A100"}
	if req.MinVRAMGB != 80 {
		t.Errorf("MinVRAMGB = %f", req.MinVRAMGB)
	}
}
