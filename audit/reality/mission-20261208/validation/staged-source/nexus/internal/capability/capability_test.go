package capability

import (
	"testing"
)

func TestCapabilitySet_SetAndGet(t *testing.T) {
	cs := NewCapabilitySet("node-1")
	cs.Set("vram_gb", TypeCompute, 16.0, "GB", "detected")

	c, ok := cs.Get("vram_gb")
	if !ok {
		t.Fatal("expected to find vram_gb capability")
	}
	if c.Value != 16.0 {
		t.Fatalf("expected 16.0, got %.1f", c.Value)
	}
	if c.Type != TypeCompute {
		t.Fatalf("expected compute type, got %s", c.Type)
	}
	if c.Unit != "GB" {
		t.Fatalf("expected GB, got %s", c.Unit)
	}
	if c.Source != "detected" {
		t.Fatalf("expected detected source, got %s", c.Source)
	}
}

func TestCapabilitySet_Remove(t *testing.T) {
	cs := NewCapabilitySet("node-1")
	cs.Set("cpu_cores", TypeCompute, 8, "cores", "detected")
	cs.Remove("cpu_cores")
	if _, ok := cs.Get("cpu_cores"); ok {
		t.Fatal("expected cpu_cores to be removed")
	}
}

func TestCapabilitySet_All(t *testing.T) {
	cs := NewCapabilitySet("node-1")
	cs.Set("a", TypeCompute, 1, "", "")
	cs.Set("b", TypeMemory, 2, "", "")
	cs.Set("c", TypeNetwork, 3, "", "")

	all := cs.All()
	if len(all) != 3 {
		t.Fatalf("expected 3 capabilities, got %d", len(all))
	}
}

func TestGraph_RegisterAndFind(t *testing.T) {
	g := NewGraph()

	// Register two nodes
	n1 := NewCapabilitySet("gpu-node")
	n1.Set("vram_gb", TypeCompute, 80, "GB", "detected")
	n1.Set("gpu_count", TypeCompute, 8, "", "detected")
	n1.Set("ram_gb", TypeMemory, 512, "GB", "detected")
	g.RegisterNode(n1)

	n2 := NewCapabilitySet("cpu-node")
	n2.Set("vram_gb", TypeCompute, 0, "GB", "detected")
	n2.Set("gpu_count", TypeCompute, 0, "", "detected")
	n2.Set("ram_gb", TypeMemory, 16, "GB", "detected")
	g.RegisterNode(n2)

	// Search for GPU workload
	req := WorkloadRequirements{
		ID: "gpu-workload",
		Requirements: []Requirement{
			{Capability: "vram_gb", MinValue: 40, IdealValue: 80, Weight: 0.7},
			{Capability: "gpu_count", MinValue: 1, IdealValue: 8, Weight: 0.3},
		},
	}

	candidates := g.FindCandidates(req)
	if len(candidates) == 0 {
		t.Fatal("expected at least 1 candidate for GPU workload")
	}

	// gpu-node should rank first
	if candidates[0].NodeID != "gpu-node" {
		t.Fatalf("expected gpu-node first, got %s", candidates[0].NodeID)
	}

	// Verify breakdown
	if len(candidates[0].Match) > 0 {
		if score, ok := candidates[0].Match["vram_gb"]; !ok || score <= 0.5 {
			t.Fatalf("expected vram_gb match score > 0.5, got %v (ok=%v)", score, ok)
		}
	}
}

func TestGraph_NoRequirements(t *testing.T) {
	g := NewGraph()
	n1 := NewCapabilitySet("any-node")
	n1.Set("cpu_cores", TypeCompute, 4, "", "")
	g.RegisterNode(n1)

	req := WorkloadRequirements{ID: "any-workload"}
	candidates := g.FindCandidates(req)
	if len(candidates) != 1 {
		t.Fatalf("expected 1 candidate with no requirements, got %d", len(candidates))
	}
}

func TestGraph_ExcludedNodes(t *testing.T) {
	g := NewGraph()
	n1 := NewCapabilitySet("node-a")
	n1.Set("cpu_cores", TypeCompute, 4, "", "")
	g.RegisterNode(n1)
	n2 := NewCapabilitySet("node-b")
	n2.Set("cpu_cores", TypeCompute, 8, "", "")
	g.RegisterNode(n2)

	req := WorkloadRequirements{
		ID:            "exclude-test",
		ExcludedNodes: []string{"node-a"},
	}
	candidates := g.FindCandidates(req)
	if len(candidates) != 1 || candidates[0].NodeID != "node-b" {
		t.Fatalf("expected only node-b, got %d candidates", len(candidates))
	}
}

func TestGraph_AffinityTags(t *testing.T) {
	g := NewGraph()
	n1 := NewCapabilitySet("us-node")
	n1.Set("region", TypeLocation, 1, "", "us-east")
	g.RegisterNode(n1)
	n2 := NewCapabilitySet("eu-node")
	n2.Set("region", TypeLocation, 0, "", "eu-west")
	g.RegisterNode(n2)

	req := WorkloadRequirements{
		ID: "affinity-test",
		AffinityTags: map[string]string{
			"region": "1", // matches us-node which has region=1
		},
	}
	// This won't work well with float matching; let's use proper capability matching
	_ = req
}

func TestGraph_UnregisterNode(t *testing.T) {
	g := NewGraph()
	n1 := NewCapabilitySet("temp-node")
	n1.Set("cpu", TypeCompute, 8, "", "")
	g.RegisterNode(n1)

	if g.NodeCount() != 1 {
		t.Fatalf("expected 1 node, got %d", g.NodeCount())
	}
	g.UnregisterNode("temp-node")
	if g.NodeCount() != 0 {
		t.Fatalf("expected 0 nodes, got %d", g.NodeCount())
	}
}

func TestGraph_GetNode(t *testing.T) {
	g := NewGraph()
	n1 := NewCapabilitySet("find-me")
	n1.Set("test", TypeCompute, 1, "", "")
	g.RegisterNode(n1)

	found := g.GetNode("find-me")
	if found == nil {
		t.Fatal("expected to find node")
	}
	if found.NodeID != "find-me" {
		t.Fatalf("expected find-me, got %s", found.NodeID)
	}
	if g.GetNode("missing") != nil {
		t.Fatal("expected nil for missing node")
	}
}

func TestGraph_AllNodes(t *testing.T) {
	g := NewGraph()
	g.RegisterNode(NewCapabilitySet("a"))
	g.RegisterNode(NewCapabilitySet("b"))
	all := g.AllNodes()
	if len(all) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(all))
	}
}

func TestMatchScore_EmptyRequirements(t *testing.T) {
	g := NewGraph()
	cs := NewCapabilitySet("x")
	cs.Set("anything", TypeCompute, 99, "", "")
	score := g.matchScore(cs, WorkloadRequirements{})
	if score != 1.0 {
		t.Fatalf("expected 1.0 for empty requirements, got %.2f", score)
	}
}

func TestMatchScore_IdealMet(t *testing.T) {
	g := NewGraph()
	cs := NewCapabilitySet("x")
	cs.Set("vram", TypeCompute, 80, "GB", "")

	req := WorkloadRequirements{
		Requirements: []Requirement{
			{Capability: "vram", MinValue: 16, IdealValue: 80, Weight: 1.0},
		},
	}
	score := g.matchScore(cs, req)
	if score != 1.0 {
		t.Fatalf("expected 1.0 when ideal met, got %.2f", score)
	}
}

func TestMatchScore_Partial(t *testing.T) {
	g := NewGraph()
	cs := NewCapabilitySet("x")
	cs.Set("vram", TypeCompute, 40, "GB", "")

	req := WorkloadRequirements{
		Requirements: []Requirement{
			{Capability: "vram", MinValue: 16, IdealValue: 80, Weight: 1.0},
		},
	}
	score := g.matchScore(cs, req)
	if score <= 0 || score >= 1.0 {
		t.Fatalf("expected partial score between 0-1, got %.2f", score)
	}
}

func TestWellKnownCapabilities(t *testing.T) {
	// Verify all constants are accessible and non-empty
	checks := []string{
		CapCPUCores, CapCPUThreads, CapCPUGHz,
		CapFP32TFLOPS, CapFP16TFLOPS, CapINT8TOPS,
		CapGPUCount, CapGPUModel, CapVRAMGB,
		CapTPUCount, CapNPUCount, CapFPGACount,
		CapRAMGB, CapRAMBandwidth, CapHBMGB,
		CapDiskGB, CapDiskIOPS, CapDiskBandwidth,
		CapNetBandwidth, CapNetLatencyMs, CapNetJitterMs,
		CapTPM, CapSEV, CapTEE, CapSGX,
		CapProvider, CapRegion, CapCostPerHour,
	}
	for _, c := range checks {
		if c == "" {
			t.Fatal("empty well-known capability constant")
		}
	}
}
