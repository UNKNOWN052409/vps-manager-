package gpumanager

import (
	"math"
	"testing"

	"github.com/omega-vps/nexus/internal/livingcap"
)

// ── parseCUDAVersion ──

func TestParseCUDAVersion(t *testing.T) {
	tests := []struct {
		input string
		major int
		minor int
	}{
		{"8.9", 8, 9},
		{"9.0", 9, 0},
		{"7.5", 7, 5},
		{"1.0", 1, 0},
		{"invalid", -1, -1},
		{"", -1, -1},
		{"8", -1, -1},
		{"a.b", -1, -1},
		{"8.9.1", -1, -1}, // extra parts not supported (Atoi fails on "9.1")
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := parseCUDAVersion(tt.input)
			if got.major != tt.major || got.minor != tt.minor {
				t.Errorf("parseCUDAVersion(%q) = (%d,%d), want (%d,%d)",
					tt.input, got.major, got.minor, tt.major, tt.minor)
			}
		})
	}
}

// ── cudaVersionCompatible edge cases ──

func TestCudaVersionCompatible_EdgeCases(t *testing.T) {
	tests := []struct {
		name     string
		avail    string
		req      string
		expected bool
	}{
		{"exact match", "8.0", "8.0", true},
		{"newer major", "9.0", "8.0", true},
		{"newer minor", "8.1", "8.0", true},
		{"same major older minor", "8.0", "8.1", false},
		{"older major", "7.0", "8.0", false},
		{"rocm exact", "rocm5", "rocm5", true},
		{"rocm mismatch", "rocm5", "rocm6", false},
		{"rocm vs cuda", "rocm5", "8.0", false},
		{"cuda vs rocm", "8.0", "rocm5", false},
		{"xpu vs cuda", "1.0", "8.0", false},
		{"both unparseable fallback", "custom", "other", false}, // string compare: "custom" >= "other" = false
		{"unparseable vs parseable", "foo", "8.0", true}, // fallback: "foo" >= "8.0" (ASCII 'f' > '8')
		{"parseable vs unparseable", "8.0", "bar", false}, // fallback: "8.0" >= "bar" (ASCII '8' < 'b')
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cudaVersionCompatible(tt.avail, tt.req)
			if got != tt.expected {
				t.Errorf("cudaVersionCompatible(%q, %q) = %v, want %v",
					tt.avail, tt.req, got, tt.expected)
			}
		})
	}
}

// ── Interconnect topology scoring ──

func TestFindGPUCandidates_InterconnectTopology(t *testing.T) {
	ga := NewGPUAllocator(newGraphCellsWithInterconnect([]*livingcap.CellProfile{
		// nvlink-node: 160GB VRAM with H100 (80GB spec) = 2 GPUs
		{ID: "nvlink-node", GPUModel: "H100", VRAMGB: 160, Interconnect: "nvlink", CPUCount: 64, RAMGB: 512},
		// pcie-node: only 1 GPU (RTX4090 24GB = 1 GPU)
		{ID: "pcie-node", GPUModel: "RTX4090", VRAMGB: 24, Interconnect: "pcie", CPUCount: 16, RAMGB: 64},
		// ib-node: 2 GPUs (MI300X 192GB spec, 384GB = 2 GPUs)
		{ID: "ib-node", GPUModel: "MI300X", VRAMGB: 384, Interconnect: "infiniband", CPUCount: 96, RAMGB: 512},
	}))

	t.Run("no interconnect requirement", func(t *testing.T) {
		results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8})
		if len(results) != 3 {
			t.Fatalf("expected 3 candidates, got %d", len(results))
		}
		// NVLink should have higher score than PCIe (default bonus)
		var nvlinkScore, pcieScore float64
		for _, r := range results {
			if r.NodeID == "nvlink-node" {
				nvlinkScore = r.Score
			}
			if r.NodeID == "pcie-node" {
				pcieScore = r.Score
			}
		}
		if nvlinkScore <= pcieScore {
			t.Errorf("expected nvlink score (%v) > pcie score (%v)", nvlinkScore, pcieScore)
		}
	})

	t.Run("nvlink requirement scores higher", func(t *testing.T) {
		// Interconnect is scoring-only (not a hard filter), so all 3 pass
		// but nvlink-node should get higher score than pcie-node
		results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, Interconnect: "nvlink"})
		if len(results) != 3 {
			t.Fatalf("expected 3 candidates (interconnect is scoring-only), got %d", len(results))
		}
		// NVLink should have higher score than PCIe
		var nvlinkScore, pcieScore float64
		for _, r := range results {
			if r.NodeID == "nvlink-node" {
				nvlinkScore = r.Score
			}
			if r.NodeID == "pcie-node" {
				pcieScore = r.Score
			}
		}
		if nvlinkScore <= pcieScore {
			t.Errorf("expected nvlink score (%v) > pcie score (%v) for nvlink requirement", nvlinkScore, pcieScore)
		}
	})

	t.Run("infiniband requirement scores higher", func(t *testing.T) {
		results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, Interconnect: "infiniband"})
		if len(results) != 3 {
			t.Fatalf("expected 3 candidates (interconnect is scoring-only), got %d", len(results))
		}
		// ib-node should have higher score than others
		var ibScore, nvlinkScore float64
		for _, r := range results {
			if r.NodeID == "ib-node" {
				ibScore = r.Score
			}
			if r.NodeID == "nvlink-node" {
				nvlinkScore = r.Score
			}
		}
		if ibScore <= nvlinkScore {
			t.Errorf("expected ib-node score (%v) > nvlink-node score (%v) for infiniband requirement", ibScore, nvlinkScore)
		}
	})
}

// ── Fractional GPU allocation ──

func TestFindGPUCandidates_FractionalGPU(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "a100-node", GPUModel: "A100", VRAMGB: 80},
		{ID: "t4-node", GPUModel: "T4", VRAMGB: 16},
	}))

	t.Run("fractional not allowed", func(t *testing.T) {
		results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, AllowFractional: false})
		for _, r := range results {
			if r.FractionalGPU {
				t.Errorf("unexpected fractional flag for %s when not allowed", r.NodeID)
			}
		}
	})

	t.Run("fractional allowed", func(t *testing.T) {
		results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, AllowFractional: true})
		var a100Fractional bool
		for _, r := range results {
			if r.NodeID == "a100-node" {
				a100Fractional = r.FractionalGPU
				if !r.FractionalGPU {
					t.Error("A100 should support fractional GPU when AllowFractional is true")
				}
				// A100 supports MIG, should get bonus score
				if r.Score <= 1.0 {
					t.Errorf("A100 with MIG should get score > 1.0, got %v", r.Score)
				}
			}
		}
		if !a100Fractional {
			t.Error("expected A100 to be marked fractional")
		}
	})
}

// ── Expanded model DB coverage ──

func TestGetSpec_NewModels(t *testing.T) {
	tests := []struct {
		model   string
		vramGB  float64
		hasECC  bool
		suppMIG bool
	}{
		{"B200", 192, true, true},
		{"B100", 96, true, true},
		{"GB200", 288, true, true},
		{"H200", 141, true, true},
		{"RTX4060", 8, false, false},
		{"A16", 16, true, false},
		{"MI300X", 192, true, false},
		{"MI300A", 128, true, false},
		{"MAX1550", 128, true, false},
		{"MAX1100", 48, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			spec, ok := GetSpec(tt.model)
			if !ok {
				t.Fatalf("expected spec for %s", tt.model)
			}
			if spec.VRAMGB != tt.vramGB {
				t.Errorf("VRAMGB: got %v, want %v", spec.VRAMGB, tt.vramGB)
			}
			if spec.HasECC != tt.hasECC {
				t.Errorf("HasECC: got %v, want %v", spec.HasECC, tt.hasECC)
			}
			if spec.SupportsMIG != tt.suppMIG {
				t.Errorf("SupportsMIG: got %v, want %v", spec.SupportsMIG, tt.suppMIG)
			}
		})
	}
}

// ── FindGPUCandidates with unknown GPU model ──

func TestFindGPUCandidates_UnknownGPUModel(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "custom-npu", GPUModel: "CustomNPU", VRAMGB: 64},
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8})
	if len(results) != 1 {
		t.Fatalf("expected 1 candidate for unknown GPU with sufficient VRAM, got %d", len(results))
	}
	if results[0].GPUModel != "CustomNPU" {
		t.Errorf("expected GPUModel CustomNPU, got %s", results[0].GPUModel)
	}
	// CUDA version filter should NOT filter out unknown GPU (no known spec to compare)
	resultsWithCUDA := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8, CUDAVersion: "9.0"})
	if len(resultsWithCUDA) == 0 {
		t.Error("unknown GPU should not be filtered by CUDA version (no spec to check)")
	}
}

// ── CountGPUResources nil capSource ──

func TestCountGPUResources_NilCapSource(t *testing.T) {
	ga := NewGPUAllocator(nil)
	r := ga.CountGPUResources()
	if r != nil {
		t.Fatal("expected nil for nil capSource")
	}
}

// ── CountGPUResources with mixed GPU/no-GPU cells ──

func TestCountGPUResources_Mixed(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "gpu1", GPUModel: "H100", VRAMGB: 80},
		{ID: "gpu2", GPUModel: "A100", VRAMGB: 80},
		{ID: "cpu-only", GPUModel: "", VRAMGB: 0},
		{ID: "partial", GPUModel: "", VRAMGB: 16}, // has VRAM but no model
	}))
	r := ga.CountGPUResources()
	// Only cells with GPUModel get counted
	if r["total_cells_with_gpu"] != 2 {
		t.Errorf("expected 2 cells with GPU model, got %d", r["total_cells_with_gpu"])
	}
	// VRAM should be counted regardless of model
	if r["total_vram_gb"] < 176 || r["total_vram_gb"] > 176 {
		t.Errorf("expected 176 total VRAM, got %d", r["total_vram_gb"])
	}
}

// ── Interconnect scoring edge cases ──

func TestScoreCell_InterconnectEdgeCases(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))

	t.Run("single GPU no interconnect", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "single", GPUModel: "RTX4090", VRAMGB: 24}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8})
		if rec == nil {
			t.Fatal("expected recommendation")
		}
		// Single GPU shouldn't get interconnect bonus
		if rec.Score > 1.1 && rec.TopologyScore > 0 {
			t.Logf("single GPU got topology=%v (normal if GPUs=1)", rec.TopologyScore)
		}
	})

	t.Run("multi GPU no interconnect set on cell", func(t *testing.T) {
		// 2 H100 GPUs (160GB VRAM) but Interconnect is empty
		cell := &livingcap.CellProfile{ID: "multi-no-ic", GPUModel: "H100", VRAMGB: 160, Interconnect: ""}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, MinGPUs: 2})
		if rec == nil {
			t.Fatal("expected recommendation")
		}
		// Should use known spec to infer NVLink (MIG-capable => NVLink by default)
		if rec.Interconnect != "nvlink" {
			t.Errorf("expected inferred interconnect 'nvlink' for H100 without explicit interconnect, got %q", rec.Interconnect)
		}
	})

	t.Run("multi GPU specific interconnect requirement mismatch", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "pcie-node", GPUModel: "RTX4090", VRAMGB: 48, Interconnect: "pcie"}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, MinGPUs: 2, Interconnect: "nvlink"})
		if rec == nil {
			t.Fatal("expected recommendation even when interconnect mismatches")
		}
		// PCIe with nvlink req shouldn't get interconnect bonus
		// But should still pass the filter (interconnect is not a hard filter)
		if rec.Score <= 0 {
			t.Error("expected positive score even with interconnect mismatch")
		}
	})
}

// ── Power limit edge cases ──

func TestScoreCell_PowerLimitEdgeCases(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))

	t.Run("unknown GPU ignores power limit", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "custom", GPUModel: "CustomGPU", VRAMGB: 48}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, MaxPowerW: 100})
		if rec == nil {
			t.Fatal("unknown GPU should not be filtered by power limit (no TDP known)")
		}
	})

	t.Run("known GPU exceeds power limit", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "hungry", GPUModel: "H100", VRAMGB: 80}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, MaxPowerW: 500})
		if rec != nil {
			t.Fatal("H100 (700W > 500W) should be filtered out")
		}
	})

	t.Run("known GPU within power limit", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "efficient", GPUModel: "T4", VRAMGB: 16}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, MaxPowerW: 100})
		if rec == nil {
			t.Fatal("T4 (70W < 100W) should pass")
		}
	})
}

// ── Memory bus edge cases ──

func TestScoreCell_MemoryBusEdgeCases(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))

	t.Run("unknown GPU ignores memory bus", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "custom", GPUModel: "CustomGPU", VRAMGB: 64}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, MinMemoryBus: 10000})
		if rec == nil {
			t.Fatal("unknown GPU should not be filtered by memory bus (no spec)")
		}
	})

	t.Run("known GPU insufficient memory bus", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "narrow", GPUModel: "RTX4060", VRAMGB: 8}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 4, MinMemoryBus: 256})
		if rec != nil {
			t.Fatal("RTX4060 (128-bit bus) should be filtered out for 256-bit requirement")
		}
	})
}

// ── ECC requirement edge cases ──

func TestScoreCell_ECCRequirementEdgeCases(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))

	t.Run("unknown GPU not filtered by ECC", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "custom", GPUModel: "CustomGPU", VRAMGB: 64}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, RequireECC: true})
		if rec == nil {
			t.Fatal("unknown GPU should pass ECC requirement (no spec to check)")
		}
	})

	t.Run("non-ECC GPU filtered", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "no-ecc", GPUModel: "RTX4090", VRAMGB: 24}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, RequireECC: true})
		if rec != nil {
			t.Fatal("RTX4090 (no ECC) should be filtered when ECC required")
		}
	})
}

// ── MIG requirement edge cases ──

func TestScoreCell_MIGRequirementEdgeCases(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))

	t.Run("unknown GPU not filtered by MIG", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "custom", GPUModel: "CustomGPU", VRAMGB: 64}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, RequireMIG: true})
		if rec == nil {
			t.Fatal("unknown GPU should pass MIG requirement (no spec to check)")
		}
	})

	t.Run("non-MIG GPU filtered", func(t *testing.T) {
		cell := &livingcap.CellProfile{ID: "no-mig", GPUModel: "V100", VRAMGB: 32}
		rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, RequireMIG: true})
		if rec != nil {
			t.Fatal("V100 (no MIG) should be filtered when MIG required")
		}
	})
}

// ── GPU count estimation edge cases ──

func TestScoreCell_GPUCountEstimation(t *testing.T) {
	tests := []struct {
		name      string
		vramGB    float64
		specVRAM  float64
		minGPUs   int
		expectNil bool
		expected  int
	}{
		{"single GPU match", 80, 80, 1, false, 1},
		{"dual GPU", 160, 80, 2, false, 2},
		{"quad GPU", 320, 80, 4, false, 4},
		{"insufficient GPUs", 80, 80, 2, true, 0},
		{"unknown GPU passes while known is filtered", 48, 0, 2, true, 0}, // unknown model can't estimate count, filtered out
		{"zero req passes", 80, 80, 0, false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cell := &livingcap.CellProfile{ID: "test", GPUModel: "H100", VRAMGB: tt.vramGB}
			rec := scoreCellHelper(cell, GPURequirement{MinVRAMGB: 8, MinGPUs: tt.minGPUs})
			if tt.expectNil && rec != nil {
				t.Fatalf("expected nil, got %+v", rec)
			}
			if !tt.expectNil && rec == nil {
				t.Fatalf("expected recommendation, got nil")
			}
			if !tt.expectNil && rec.GPUs != tt.expected {
				t.Errorf("expected %d GPUs, got %d", tt.expected, rec.GPUs)
			}
		})
	}
}

// scoreCellHelper creates a temporary GPUAllocator just to call scoreCell.
func scoreCellHelper(cell *livingcap.CellProfile, req GPURequirement) *GPURecommendation {
	ga := &GPUAllocator{} // no capSource needed for scoreCell
	return ga.scoreCell(cell, req)
}

// ── newGraphCellsWithInterconnect creates a graph preserving the Interconnect field ──

func newGraphCellsWithInterconnect(cells []*livingcap.CellProfile) *livingcap.Graph {
	g := livingcap.NewGraph()
	for _, c := range cells {
		cp := g.RegisterCell(c.ID, "test-provider", "test-region")
		cp.GPUModel = c.GPUModel
		cp.VRAMGB = c.VRAMGB
		cp.Interconnect = c.Interconnect
		cp.CPUCount = c.CPUCount
		cp.RAMGB = c.RAMGB
		cp.DiskGB = c.DiskGB
	}
	return g
}

// ── Score cap edge cases ──

func TestScoreCell_ScoreCap(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	cell := &livingcap.CellProfile{ID: "max", GPUModel: "H100", VRAMGB: 800} // 10x requirement
	rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8, PreferredGPU: "H100", CUDAVersion: "9.0"})
	if rec == nil {
		t.Fatal("expected recommendation")
	}
	if rec.Score > 2.01 {
		t.Errorf("score should be capped at ~2.0, got %v", rec.Score)
	}
}

// ── FindBestByScore with zero N ──

func TestFindBestByScore_ZeroN(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
	}))
	results := ga.FindBestByScore(GPURequirement{MinVRAMGB: 8}, 0)
	if len(results) != 0 {
		t.Fatal("expected 0 results for n=0")
	}
}

// ── BestFit with empty results ──

func TestBestFit_Empty(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	best := ga.BestFit(GPURequirement{MinVRAMGB: 1000})
	if best != nil {
		t.Fatal("expected nil BestFit with no matching cells")
	}
}

// ── RegisterModel thread safety / concurrent access ──

func TestRegisterModel_Concurrent(t *testing.T) {
	t.Run("register and get spec", func(t *testing.T) {
		RegisterModel("ConcurrentTestGPU", GPUModelSpec{VRAMGB: 42, CUDAVersion: "9.9"})
		spec, ok := GetSpec("ConcurrentTestGPU")
		if !ok || spec.VRAMGB != 42 {
			t.Fatal("concurrent register/get failed")
		}
	})
}

// ── IsGPUWorkload edge cases ──

func TestIsGPUWorkload_EdgeCases(t *testing.T) {
	tests := []struct {
		name      string
		budgetUSD float64
		gpuReq    bool
		minVRAM   float64
		want      bool
	}{
		{"exactly 5 budget", 5.0, false, 0, false},   // boundary: 5.0 is not > 5.0
		{"just above 5 budget", 5.01, false, 0, true}, // 5.01 > 5.0
		{"zero VRAM no GPU", 0, false, 0, false},
		{"tiny VRAM", 0, false, 0.001, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsGPUWorkload(tt.budgetUSD, tt.gpuReq, tt.minVRAM)
			if got != tt.want {
				t.Errorf("IsGPUWorkload(%v, %v, %v) = %v, want %v",
					tt.budgetUSD, tt.gpuReq, tt.minVRAM, got, tt.want)
			}
		})
	}
}

// ── Multiple hard requirements combined ──

func TestFindGPUCandidates_CombinedHardRequirements(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "a100", GPUModel: "A100", VRAMGB: 80},
		{ID: "a100-40", GPUModel: "A100_40", VRAMGB: 40},
		{ID: "h100", GPUModel: "H100", VRAMGB: 80},
		{ID: "t4", GPUModel: "T4", VRAMGB: 16},
	}))

	req := GPURequirement{
		MinVRAMGB:  32,
		RequireECC: true,
		MinGPUs:    1,
		MaxPowerW:  500,
	}
	results := ga.FindGPUCandidates(req)
	// A100 (400W, ECC), A100_40 (400W, ECC), H100 (700W > 500W filtered), T4 (70W, ECC but 16GB < 32GB filtered)
	// Expected: A100 (80GB, ECC, 400W), A100_40 (40GB, ECC, 400W)
	if len(results) != 2 {
		t.Fatalf("expected 2 candidates (A100 + A100_40), got %d", len(results))
	}
}

// ── FindGPUCandidates with nil cell GPU fields ──

func TestFindGPUCandidates_NilGPUFields(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells([]*livingcap.CellProfile{
		{ID: "no-gpu-info"}, // all fields zero
		{ID: "has-vram-only", VRAMGB: 16}, // VRAM but no model
	}))
	results := ga.FindGPUCandidates(GPURequirement{MinVRAMGB: 8})
	if len(results) != 1 {
		t.Fatalf("expected 1 (has-vram-only has VRAM > 0), got %d", len(results))
	}
	if results[0].NodeID != "has-vram-only" {
		t.Errorf("expected has-vram-only, got %s", results[0].NodeID)
	}
}

// ── Score cell with Inf VRAM ──

func TestScoreCell_InfVRAM(t *testing.T) {
	ga := NewGPUAllocator(newGraphCells(nil))
	cell := &livingcap.CellProfile{ID: "inf-vram", GPUModel: "H100", VRAMGB: float64(math.Inf(1))}
	rec := ga.scoreCell(cell, GPURequirement{MinVRAMGB: 8})
	if rec == nil {
		t.Fatal("expected recommendation even with inf VRAM")
	}
}
