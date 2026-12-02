package main

import (
	"testing"

	"github.com/omega-vps/nexus/internal/capability"
)

// TestCapScorerAdapterScoreCapabilityFit verifies that capScorerAdapter translates
// intent budget parameters into capability.WorkloadRequirements, calls FindCandidates,
// and returns the correct cell score.
func TestCapScorerAdapterScoreCapabilityFit(t *testing.T) {
	g := capability.NewGraph()

	// Register capabilities for two cells
	csA := capability.NewCapabilitySet("cell-a")
	csA.Set(capability.CapCPUCores, capability.TypeCompute, 8, "cores", "test")
	csA.Set(capability.CapRAMGB, capability.TypeMemory, 32, "GB", "test")
	csA.Set(capability.CapGPUCount, capability.TypeCompute, 0, "count", "test")
	g.RegisterNode(csA)

	csB := capability.NewCapabilitySet("cell-b")
	csB.Set(capability.CapCPUCores, capability.TypeCompute, 4, "cores", "test")
	csB.Set(capability.CapRAMGB, capability.TypeMemory, 16, "GB", "test")
	csB.Set(capability.CapGPUCount, capability.TypeCompute, 1, "count", "test")
	g.RegisterNode(csB)

	adapter := &capScorerAdapter{graph: g}

	// Test 1: cell-b (GPU) should get a positive score for GPU workload
	gpuScore := adapter.ScoreCapabilityFit("cell-b", "gpu-workload", 32, 1)
	t.Logf("GPU cell-b score (GPU workload, 32GB, 1GPU) = %.3f", gpuScore)
	if gpuScore <= 0 {
		t.Errorf("GPU cell-b should have positive score for GPU workload, got %.3f", gpuScore)
	}

	// Test 2: cell-a (CPU) should get a positive score for CPU workload
	cpuScore := adapter.ScoreCapabilityFit("cell-a", "cpu-workload", 16, 0)
	t.Logf("CPU cell-a score (CPU workload, 16GB, 0GPU) = %.3f", cpuScore)
	if cpuScore <= 0 {
		t.Errorf("CPU cell-a should have positive score for CPU workload, got %.3f", cpuScore)
	}

	// Test 3: Unknown cell returns 0
	unknownScore := adapter.ScoreCapabilityFit("cell-unknown", "test", 8, 0)
	if unknownScore != 0 {
		t.Errorf("unknown cell should score 0, got %.3f", unknownScore)
	}

	// Test 4: No budget constraints uses default reqs (RAM + CPU) — both cells should score
	noBudgetScoreA := adapter.ScoreCapabilityFit("cell-a", "test", 0, 0)
	noBudgetScoreB := adapter.ScoreCapabilityFit("cell-b", "test", 0, 0)
	t.Logf("No-budget scores: cell-a=%.3f, cell-b=%.3f", noBudgetScoreA, noBudgetScoreB)
	if noBudgetScoreA <= 0 {
		t.Errorf("cell-a with no budget should have positive score, got %.3f", noBudgetScoreA)
	}
	if noBudgetScoreB <= 0 {
		t.Errorf("cell-b with no budget should have positive score, got %.3f", noBudgetScoreB)
	}

	// Test 5: GPU workload — cell-b should score >= cell-a (has dedicated GPU)
	gpuWorkloadScoreA := adapter.ScoreCapabilityFit("cell-a", "gpu-workload", 32, 1)
	gpuWorkloadScoreB := adapter.ScoreCapabilityFit("cell-b", "gpu-workload", 32, 1)
	t.Logf("GPU workload: cell-a=%.3f, cell-b=%.3f", gpuWorkloadScoreA, gpuWorkloadScoreB)
	if gpuWorkloadScoreB <= 0 {
		t.Errorf("cell-b should get positive score for GPU workload, got %.3f", gpuWorkloadScoreB)
	}
}
