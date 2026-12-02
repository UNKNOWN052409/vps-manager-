package kgraph

import (
	"testing"
)

func TestNewGraph(t *testing.T) {
	g := NewGraph()
	if g == nil {
		t.Fatal("NewGraph returned nil")
	}
	if len(g.nodes) != 0 {
		t.Fatalf("expected empty graph, got %d nodes", len(g.nodes))
	}
}

func TestAddNodeAndGetNode(t *testing.T) {
	g := NewGraph()
	n := g.AddNode("server-1", TypeCompute, "Main Compute Node", map[string]interface{}{
		"cpu": 8, "ram_gb": 32,
	})
	if n == nil {
		t.Fatal("AddNode returned nil")
	}
	if n.ID != "server-1" {
		t.Fatalf("expected ID server-1, got %s", n.ID)
	}

	got := g.GetNode("server-1")
	if got == nil {
		t.Fatal("GetNode returned nil")
	}
	if got.Label != "Main Compute Node" {
		t.Fatalf("expected label 'Main Compute Node', got %s", got.Label)
	}
}

func TestGetNode_Nonexistent(t *testing.T) {
	g := NewGraph()
	if g.GetNode("nonexistent") != nil {
		t.Fatal("expected nil for nonexistent node")
	}
}

func TestFindByType(t *testing.T) {
	g := NewGraph()
	g.AddNode("c1", TypeCompute, "compute-1", nil)
	g.AddNode("c2", TypeCompute, "compute-2", nil)
	g.AddNode("s1", TypeStorage, "storage-1", nil)

	computeNodes := g.FindByType(TypeCompute)
	if len(computeNodes) != 2 {
		t.Fatalf("expected 2 compute nodes, got %d", len(computeNodes))
	}

	storageNodes := g.FindByType(TypeStorage)
	if len(storageNodes) != 1 {
		t.Fatalf("expected 1 storage node, got %d", len(storageNodes))
	}

	networkNodes := g.FindByType(TypeNetwork)
	if len(networkNodes) != 0 {
		t.Fatalf("expected 0 network nodes, got %d", len(networkNodes))
	}
}

func TestAddEdgeAndGetEdges(t *testing.T) {
	g := NewGraph()
	g.AddNode("dc1", TypeCompute, "dc-1", nil)
	g.AddNode("ds1", TypeStorage, "ds-1", nil)

	g.AddEdge("dc1", "ds1", EdgeLocality, 0.9)
	g.AddEdge("dc1", "ds1", EdgeConnectedTo, 0.5)

	edges := g.GetEdges("dc1")
	if len(edges) != 2 {
		t.Fatalf("expected 2 edges, got %d", len(edges))
	}
}

func TestGetEdges_Nonexistent(t *testing.T) {
	g := NewGraph()
	edges := g.GetEdges("unknown")
	if len(edges) != 0 {
		t.Fatalf("expected 0 edges for unknown node, got %d", len(edges))
	}
}

func TestUpdateNodeProperties(t *testing.T) {
	g := NewGraph()
	g.AddNode("n1", TypeCompute, "node-1", map[string]interface{}{"cpu": 4})

	g.UpdateNodeProperties("n1", map[string]interface{}{"cpu": 8, "gpu": true})
	n := g.GetNode("n1")
	if n.Properties["cpu"] != 8 {
		t.Fatalf("expected cpu=8, got %v", n.Properties["cpu"])
	}
	if n.Properties["gpu"] != true {
		t.Fatalf("expected gpu=true, got %v", n.Properties["gpu"])
	}
	if n.Version != 2 {
		t.Fatalf("expected version 2 after update, got %d", n.Version)
	}
}

func TestUpdateNodeProperties_Nonexistent(t *testing.T) {
	g := NewGraph()
	// Should not panic
	g.UpdateNodeProperties("unknown", map[string]interface{}{"key": "val"})
}

// ── FindNearest Tests ──

func TestFindNearest_Basic(t *testing.T) {
	g := NewGraph()
	g.AddNode("compute-1", TypeCompute, "compute-node", nil)
	g.AddNode("data-1", TypeData, "data-node-1", nil)
	g.AddNode("data-2", TypeData, "data-node-2", nil)
	g.AddNode("data-3", TypeData, "data-node-3", nil)

	g.AddEdge("compute-1", "data-1", EdgeLocality, 0.9)
	g.AddEdge("compute-1", "data-2", EdgeLocality, 0.5)

	near := g.FindNearest("compute-1", TypeData, 2)
	if len(near) != 2 {
		t.Fatalf("expected 2 nearest, got %d", len(near))
	}
	if near[0].ID != "data-1" {
		t.Fatalf("expected data-1 as nearest (highest weight), got %s", near[0].ID)
	}
}

func TestFindNearest_NoEdges(t *testing.T) {
	g := NewGraph()
	g.AddNode("compute-1", TypeCompute, "compute", nil)
	g.AddNode("data-1", TypeData, "data", nil)

	// Even without edges, data locality bonus applies (compute→data)
	near := g.FindNearest("compute-1", TypeData, 10)
	if len(near) != 1 {
		t.Fatalf("expected 1 nearest (data locality bonus), got %d", len(near))
	}
}

func TestFindNearest_Limit(t *testing.T) {
	g := NewGraph()
	g.AddNode("c1", TypeCompute, "c1", nil)
	for i := 0; i < 10; i++ {
		id := "data-" + string(rune('a'+i))
		g.AddNode(id, TypeData, id, nil)
		g.AddEdge("c1", id, EdgeLocality, 0.5)
	}

	near := g.FindNearest("c1", TypeData, 3)
	if len(near) > 3 {
		t.Fatalf("expected at most 3 results, got %d", len(near))
	}
}

func TestFindNearest_SelfExcluded(t *testing.T) {
	g := NewGraph()
	g.AddNode("n1", TypeCompute, "self", nil)
	// Self should be excluded
	near := g.FindNearest("n1", TypeCompute, 10)
	if len(near) != 0 {
		t.Fatalf("expected self excluded, got %d results", len(near))
	}
}

func TestFindNearest_MultipleEdgeTypes(t *testing.T) {
	g := NewGraph()
	g.AddNode("c1", TypeCompute, "c1", nil)
	g.AddNode("d1", TypeData, "d1", nil)
	g.AddNode("d2", TypeData, "d2", nil)

	// d1 has locality (weight 10) + affinity (weight 5) = 15
	g.AddEdge("c1", "d1", EdgeLocality, 1.0)
	g.AddEdge("c1", "d1", EdgeAffinity, 0.8)
	// d2 only has connected (weight 3)
	g.AddEdge("c1", "d2", EdgeConnectedTo, 0.6)

	near := g.FindNearest("c1", TypeData, 10)
	if len(near) != 2 {
		t.Fatalf("expected 2 results, got %d", len(near))
	}
	// d1 should be first (higher score)
	if near[0].ID != "d1" {
		t.Fatalf("expected d1 first (higher score), got %s", near[0].ID)
	}
}

// ── RecordHistoricalBehavior Tests ──

func TestRecordHistoricalBehavior(t *testing.T) {
	g := NewGraph()
	g.AddNode("n1", TypeCompute, "node-1", nil)

	g.RecordHistoricalBehavior("n1", true)
	g.RecordHistoricalBehavior("n1", true)
	g.RecordHistoricalBehavior("n1", false)

	n := g.GetNode("n1")
	total := n.Properties["total_observations"].(float64)
	success := n.Properties["success_observations"].(float64)
	reliability := n.Properties["reliability"].(float64)

	if total != 3 {
		t.Fatalf("expected 3 observations, got %.0f", total)
	}
	if success != 2 {
		t.Fatalf("expected 2 successes, got %.0f", success)
	}
	if reliability != 2.0/3.0 {
		t.Fatalf("expected reliability 0.667, got %.4f", reliability)
	}
}

func TestRecordHistoricalBehavior_Nonexistent(t *testing.T) {
	g := NewGraph()
	// Should not panic
	g.RecordHistoricalBehavior("unknown", true)
}

// ── Stats Tests ──

func TestStats_Empty(t *testing.T) {
	g := NewGraph()
	stats := g.Stats()
	if stats["nodes"] != 0 {
		t.Fatalf("expected 0 nodes, got %v", stats["nodes"])
	}
	if stats["edges"] != 0 {
		t.Fatalf("expected 0 edges, got %v", stats["edges"])
	}
}

func TestStats_WithData(t *testing.T) {
	g := NewGraph()
	g.AddNode("c1", TypeCompute, "c1", nil)
	g.AddNode("s1", TypeStorage, "s1", nil)
	g.AddNode("d1", TypeData, "d1", nil)
	g.AddEdge("c1", "s1", EdgeDependsOn, 1.0)
	g.AddEdge("c1", "d1", EdgeAffinity, 0.5)

	stats := g.Stats()
	if stats["nodes"] != 3 {
		t.Fatalf("expected 3 nodes, got %v", stats["nodes"])
	}
	if stats["edges"] != 2 {
		t.Fatalf("expected 2 edges, got %v", stats["edges"])
	}
}

// ── Edge Cases ──

func TestAddDuplicateNode(t *testing.T) {
	g := NewGraph()
	n1 := g.AddNode("n1", TypeCompute, "original", nil)
	n2 := g.AddNode("n1", TypeCompute, "replacement", nil)
	_ = n1
	_ = n2

	// GetNode should return the last one added (they share the same key)
	got := g.GetNode("n1")
	if got.Label != "replacement" {
		t.Fatalf("expected last label 'replacement', got %s", got.Label)
	}
}

func TestConcurrency(t *testing.T) {
	g := NewGraph()
	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func(idx int) {
			id := "node-" + string(rune('a'+idx))
			g.AddNode(id, TypeCompute, id, nil)
			g.GetNode(id)
			g.Stats()
			done <- true
		}(i)
	}
	for i := 0; i < 10; i++ {
		<-done
	}
	if g.Stats()["nodes"] != 10 {
		t.Fatalf("expected 10 nodes after concurrent adds, got %v", g.Stats()["nodes"])
	}
}

func TestNodeTypes(t *testing.T) {
	types := []NodeType{TypeCompute, TypeStorage, TypeNetwork, TypeData, TypeService, TypeProvider, TypeRegion, TypeUser}
	for _, nt := range types {
		g := NewGraph()
		id := string(nt) + "-test"
		g.AddNode(id, nt, "test", nil)
		got := g.GetNode(id)
		if got.Type != nt {
			t.Fatalf("expected type %s, got %s", nt, got.Type)
		}
	}
}

func TestEdgeTypes(t *testing.T) {
	edges := []EdgeType{EdgeLocality, EdgeDependsOn, EdgeAffinity, EdgeAntiAffinity, EdgeContains, EdgeConnectedTo, EdgeOwnedBy}
	g := NewGraph()
	g.AddNode("src", TypeCompute, "src", nil)
	g.AddNode("dst", TypeData, "dst", nil)

	for _, et := range edges {
		g.AddEdge("src", "dst", et, 0.5)
	}

	allEdges := g.GetEdges("src")
	if len(allEdges) != len(edges) {
		t.Fatalf("expected %d edges, got %d", len(edges), len(allEdges))
	}
}
