package gpumanager

import (
	"math"
	"sort"
	"testing"

	"github.com/omega-vps/nexus/internal/livingcap"
)

// newGraphCells creates a real livingcap.Graph populated with cells for tests.
func newGraphCells(cells []*livingcap.CellProfile) *livingcap.Graph {
	g := livingcap.NewGraph()
	for _, c := range cells {
		cp := g.RegisterCell(c.ID, "test-provider", "test-region")
		cp.GPUModel = c.GPUModel
		cp.VRAMGB = c.VRAMGB
		cp.CPUCount = c.CPUCount
		cp.RAMGB = c.RAMGB
		cp.DiskGB = c.DiskGB
	}
	return g
}

func TestFindGPUCandidates_NoCapSource(t *testing.T) {
	ga := NewGPUAllocator(nil)
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8})
	if results != nil {
		t.Fatal("expected nil with nil capSource")
	}
}

func TestFindGPUCandidates_EmptyCells(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8})
	if results != nil {
		t.Fatal("expected nil with empty cells")
	}
}

func TestFindGPUCandidates_NoGPU(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "cpu-only", GPUModel: "", VRAMGB: 0, CPUCount: 8, RAMGB: 32},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 1})
	if len(results) != 0 {
		t.Fatal("expected no candidates for CPU-only cell")
	}
}

func TestFindGPUCandidates_BasicVRAM(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "a100-node", GPUModel: "A100", VRAMGB: 80, CPUCount: 32, RAMGB: 256},
		{ID: "t4-node", GPUModel: "T4", VRAMGB: 16, CPUCount: 8, RAMGB: 32},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 40})
	if len(results) != 1 {
		t.Fatalf("expected 1 candidate (A100 with 80GB > 40GB req), got %d", len(results))
	}
	if results[0].NodeID != "a100-node" {
		t.Fatalf("expected a100-node, got %s", results[0].NodeID)
	}
}

func TestFindGPUCandidates_VRAMFilter(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100", GPUModel: "H100", VRAMGB: 80, CPUCount: 64, RAMGB: 512},
		{ID: "t4", GPUModel: "T4", VRAMGB: 16, CPUCount: 8, RAMGB: 32},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 40})
	if len(results) != 1 || results[0].NodeID != "h100" {
		t.Fatalf("expected only h100 (VRAM>=40), got %d", len(results))
	}
}

func TestFindGPUCandidates_PreferredGPU(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
		{ID: "a100", GPUModel: "A100", VRAMGB: 80},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, PreferredGPU: "A100"})
	if len(results) != 2 {
		t.Fatalf("expected 2 candidates, got %d", len(results))
	}
	if results[0].NodeID != "a100" {
		t.Fatalf("expected a100 as top candidate (preferred), got %s", results[0].NodeID)
	}
}

func TestFindGPUCandidates_CUDAVersionFilter(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
		{ID: "v100", GPUModel: "V100", VRAMGB: 32},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, CUDAVersion: "8.0"})
	if len(results) != 1 || results[0].NodeID != "h100" {
		t.Fatalf("expected only h100 (CUDA 9.0 >= 8.0), got %d", len(results))
	}
}

func TestFindGPUCandidates_ECCRequirement(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "a100", GPUModel: "A100", VRAMGB: 80},
		{ID: "rtx4090", GPUModel: "RTX4090", VRAMGB: 24},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, RequireECC: true})
	if len(results) != 1 || results[0].NodeID != "a100" {
		t.Fatalf("expected only a100 (ECC true), got %d", len(results))
	}
}

func TestFindGPUCandidates_MIGRequirement(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "a100", GPUModel: "A100", VRAMGB: 80},
		{ID: "v100", GPUModel: "V100", VRAMGB: 32},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, RequireMIG: true})
	if len(results) != 1 || results[0].NodeID != "a100" {
		t.Fatalf("expected only a100 (MIG true), got %d", len(results))
	}
}

func TestFindGPUCandidates_PowerLimit(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "t4", GPUModel: "T4", VRAMGB: 16},
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, MaxPowerW: 300})
	if len(results) != 1 || results[0].NodeID != "t4" {
		t.Fatalf("expected only t4 (70W < 300W), got %d", len(results))
	}
}

func TestFindGPUCandidates_MemoryBusFilter(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
		{ID: "rtx4090", GPUModel: "RTX4090", VRAMGB: 24},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, MinMemoryBus: 4000})
	if len(results) != 1 || results[0].NodeID != "h100" {
		t.Fatalf("expected only h100 (5120-bit bus), got %d", len(results))
	}
}

func TestFindGPUCandidates_MultiGPU(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100-x2", GPUModel: "H100", VRAMGB: 160, CPUCount: 128, RAMGB: 1024},
		{ID: "h100-x1", GPUModel: "H100", VRAMGB: 80, CPUCount: 64, RAMGB: 512},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, MinGPUs: 2})
	if len(results) != 1 || results[0].NodeID != "h100-x2" {
		t.Fatalf("expected only h100-x2 (2 GPUs >= 2), got %d", len(results))
	}
}

func TestFindGPUCandidates_SortByScore(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
		{ID: "t4", GPUModel: "T4", VRAMGB: 16},
		{ID: "a100", GPUModel: "A100", VRAMGB: 80},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8})
	if len(results) != 3 {
		t.Fatalf("expected 3 candidates, got %d", len(results))
	}
	if !sort.SliceIsSorted(results, func(i, j int) bool { return results[i].Score > results[j].Score }) {
		t.Fatal("results not sorted by score descending")
	}
}

func TestCountGPUResources_Empty(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	r := ga.CountGPUResources()
	if r == nil || len(r) != 0 {
		t.Fatalf("expected empty map, got %v", r)
	}
}

func TestCountGPUResources_WithGPU(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "a100", GPUModel: "A100", VRAMGB: 80},
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
		{ID: "t4", GPUModel: "T4", VRAMGB: 16},
		{ID: "cpu", GPUModel: "", VRAMGB: 0},
	}))
	r := ga.CountGPUResources()
	if r["total_cells_with_gpu"] != 3 {
		t.Fatalf("expected 3 GPU cells, got %d", r["total_cells_with_gpu"])
	}
	if r["total_vram_gb"] < 176 || r["total_vram_gb"] > 176 {
		t.Fatalf("expected 176 total VRAM GB, got %d", r["total_vram_gb"])
	}
	if r["gpu_A100"] != 1 || r["gpu_H100"] != 1 || r["gpu_T4"] != 1 {
		t.Fatalf("unexpected GPU model counts: %v", r)
	}
}

func TestBestFit_Nil(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	best := ga.BestFit(GPURequirement{MinVRAMGB: 1000})
	if best != nil {
		t.Fatal("expected nil BestFit")
	}
}

func TestBestFit_Found(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
		{ID: "t4", GPUModel: "T4", VRAMGB: 16},
	}))
	best := ga.BestFit(GPURequirement{MinVRAMGB: 8, PreferredGPU: "H100"})
	if best == nil || best.NodeID != "h100" {
		t.Fatalf("expected h100 as best fit, got %v", best)
	}
}

func TestIsGPUWorkload(t *testing.T) {
	tests := []struct {
		name      string
		budgetUSD float64
		gpuReq    bool
		minVRAM   float64
		expectGPU bool
	}{
		{"explicit gpu required", 0, true, 0, true},
		{"min VRAM set", 0, false, 8, true},
		{"high budget", 10, false, 0, true},
		{"low budget no gpu", 1, false, 0, false},
		{"zero everything", 0, false, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsGPUWorkload(tt.budgetUSD, tt.gpuReq, tt.minVRAM)
			if got != tt.expectGPU {
				t.Errorf("IsGPUWorkload(%v, %v, %v) = %v, want %v", tt.budgetUSD, tt.gpuReq, tt.minVRAM, got, tt.expectGPU)
			}
		})
	}
}

func TestGetSpec(t *testing.T) {
	spec, ok := GetSpec("A100")
	if !ok {
		t.Fatal("expected A100 spec")
	}
	if spec.VRAMGB != 80 {
		t.Fatalf("expected 80GB VRAM for A100, got %v", spec.VRAMGB)
	}
	if !spec.HasECC {
		t.Fatal("A100 should have ECC")
	}
	if !spec.SupportsMIG {
		t.Fatal("A100 should support MIG")
	}
	_, ok = GetSpec("NonExistentGPU")
	if ok {
		t.Fatal("expected no spec for unknown GPU")
	}
}

func TestRegisterModel(t *testing.T) {
	RegisterModel("TestGPU", GPUModelSpec{VRAMGB: 999, CUDAVersion: "9.9"})
	spec, ok := GetSpec("TestGPU")
	if !ok || spec.VRAMGB != 999 {
		t.Fatal("RegisterModel failed")
	}
}

func TestFindBestByScore(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "a", GPUModel: "H100", VRAMGB: 80},
		{ID: "b", GPUModel: "A100", VRAMGB: 80},
		{ID: "c", GPUModel: "T4", VRAMGB: 16},
	}))
	top2 := ga.FindBestByScore(GPURequirement{MinVRAMGB: 8}, 2)
	if len(top2) != 2 {
		t.Fatalf("expected 2 top results, got %d", len(top2))
	}
	top100 := ga.FindBestByScore(GPURequirement{MinVRAMGB: 8}, 100)
	if len(top100) != 3 {
		t.Fatalf("expected 3 (capped at total), got %d", len(top100))
	}
}

func TestScoreCell_UnknownGPU(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	cell := &livingcap.CellProfile{ID: "unknown-gpu", GPUModel: "CustomGPU", VRAMGB: 48}
	rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8})
	if rec == nil {
		t.Fatal("expected recommendation for unknown GPU with sufficient VRAM")
	}
	if rec.Score < 1.0 {
		t.Fatalf("expected score >= 1.0 (no penalty for unknown GPU), got %v", rec.Score)
	}
}

func TestScoreCell_VRAMExcessScoring(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	tests := []struct {
		name     string
		vramGB   float64
		minVRAM  float64
		minScore float64
	}{
		{"2x excess", 80, 8, 1.3},
		{"1.5x excess", 24, 16, 1.2},
		{"1.25x excess", 80, 64, 1.1},
		{"barely meets", 8, 8, 1.0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cell := &livingcap.CellProfile{ID: "test", GPUModel: "H100", VRAMGB: tt.vramGB}
			rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: tt.minVRAM})
			if rec == nil {
				t.Fatal("expected recommendation")
			}
			if rec.Score < tt.minScore {
				t.Errorf("expected score >= %v for %s, got %v", tt.minScore, tt.name, rec.Score)
			}
		})
	}
}

func TestCudaVersionCompatible(t *testing.T) {
	tests := []struct {
		avail string
		req   string
		want  bool
	}{
		{"9.0", "8.0", true},
		{"8.9", "8.0", true},
		{"8.0", "8.0", true},
		{"7.5", "8.0", false},
		{"7.0", "8.0", false},
		{"rocm5", "rocm5", true},
		{"rocm5", "8.0", false},
		{"8.0", "rocm5", false},
	}
	for _, tt := range tests {
		t.Run(tt.avail+">="+tt.req, func(t *testing.T) {
			got := cudaVersionCompatible(tt.avail, tt.req)
			if got != tt.want {
				t.Errorf("cudaVersionCompatible(%q, %q) = %v, want %v", tt.avail, tt.req, got, tt.want)
			}
		})
	}
}

func TestNewGPUAllocator(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	if ga == nil {
		t.Fatal("NewGPUAllocator returned nil")
	}
}

func TestScoreEdgeCases(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	cell := &livingcap.CellProfile{ID: "bad", GPUModel: "A100", VRAMGB: math.Inf(1)}
	rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8})
	if rec != nil {
		t.Logf("inf VRAM produced recommendation (score=%v)", rec.Score)
	}
}
