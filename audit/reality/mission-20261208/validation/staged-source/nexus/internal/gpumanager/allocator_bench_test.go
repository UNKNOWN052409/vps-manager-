package gpumanager

import (
	"fmt"
	"testing"

	"github.com/omega-vps/nexus/internal/livingcap"
)

// CPUAllocator is a minimal CPU-only allocator for benchmarking comparison.
type CPUAllocator struct{}

func (c *CPUAllocator) FindGPUCandidates(req GPURequirement) []GPURecommendation {
	return nil
}

func BenchmarkFindGPUCandidates(b *testing.B) {
	// Build a capability lister with synthetic data
	source := &capSourceFixture{
		cells: generateBenchCells(100),
	}
	ga := NewGPUAllocator(source)

	req := GPURequirement{
		MinVRAMGB:    8,
		MinGPUs:      1,
		PreferredGPU: "A100",
		CUDAVersion:  "8.0",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		results := ga.FindGPUCandidates(req)
		if len(results) == 0 {
			b.Fatal("expected at least one result")
		}
	}
}

func BenchmarkFindBestByScore(b *testing.B) {
	source := &capSourceFixture{
		cells: generateBenchCells(100),
	}
	ga := NewGPUAllocator(source)

	req := GPURequirement{
		MinVRAMGB: 8,
		MinGPUs:   1,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		results := ga.FindBestByScore(req, 5)
		if len(results) == 0 {
			b.Fatal("expected at least one result")
		}
	}
}

func BenchmarkCountGPUResources(b *testing.B) {
	source := &capSourceFixture{
		cells: generateBenchCells(100),
	}
	ga := NewGPUAllocator(source)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ga.CountGPUResources()
	}
}

func BenchmarkBestFit(b *testing.B) {
	source := &capSourceFixture{
		cells: generateBenchCells(100),
	}
	ga := NewGPUAllocator(source)

	req := GPURequirement{
		MinVRAMGB:    8,
		MinGPUs:      1,
		PreferredGPU: "A100",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := ga.BestFit(req)
		if rec == nil {
			b.Fatal("expected a best fit result")
		}
	}
}

// BenchmarkLargeCluster tests GPU allocation at 5000-node scale.
func BenchmarkLargeCluster(b *testing.B) {
	source := &capSourceFixture{
		cells: generateBenchCells(5000),
	}
	ga := NewGPUAllocator(source)

	req := GPURequirement{
		MinVRAMGB: 16,
		MinGPUs:   1,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		results := ga.FindGPUCandidates(req)
		_ = len(results)
	}
}

// ── Benchmark helpers ──

type capSourceFixture struct {
	cells []*livingcap.CellProfile
}

func (m *capSourceFixture) AllCells() []*livingcap.CellProfile {
	return m.cells
}

func (m *capSourceFixture) FindBest(workloadType string, maxResults int) []livingcap.CellProfileSnapshot {
	return nil
}

func generateBenchCells(count int) []*livingcap.CellProfile {
	models := []string{"A100", "H100", "RTX4090", "T4", "V100", "A10G", ""}
	cells := make([]*livingcap.CellProfile, count)
	for i := 0; i < count; i++ {
		model := models[i%len(models)]
		vram := 0.0
		switch model {
		case "A100":
			vram = 80
		case "H100":
			vram = 80
		case "RTX4090":
			vram = 24
		case "T4":
			vram = 16
		case "V100":
			vram = 32
		case "A10G":
			vram = 24
		}
		cells[i] = &livingcap.CellProfile{
			ID:       fmt.Sprintf("cell-%d", i),
			GPUModel: model,
			VRAMGB:   vram,
		}
	}
	return cells
}
