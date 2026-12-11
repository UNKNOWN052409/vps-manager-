package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

func newTestManager(t *testing.T) *fleet.Manager {
	t.Helper()
	mgr, err := fleet.NewManager(":memory:")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return mgr
}

func TestNewHandler(t *testing.T) {
	mgr, err := fleet.NewManager(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	peerMu := &sync.RWMutex{}
	peerList := &[]PeerNodeData{}

	h := NewHandler(mgr, "nexus-test", true, peerMu, peerList)
	if h == nil {
		t.Fatal("expected handler to be non-nil")
	}
	if h.NexusID != "nexus-test" {
		t.Fatalf("expected nexus-test, got %s", h.NexusID)
	}
	if !h.IsPrimary {
		t.Fatal("expected IsPrimary true")
	}
}

func TestNewHandler_NilManager(t *testing.T) {
	h := NewHandler(nil, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})
	if h == nil {
		t.Fatal("expected handler to be non-nil")
	}
}

func TestServeIndex(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	h.ServeIndex(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestServeIndex_404(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/nonexistent", nil)
	w := httptest.NewRecorder()
	h.ServeIndex(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
}

func TestServeNodes_Empty(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/nodes", nil)
	w := httptest.NewRecorder()
	h.serveNodes(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var nodes []nodeJSON
	if err := json.NewDecoder(resp.Body).Decode(&nodes); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	if len(nodes) != 0 {
		t.Fatalf("expected 0 nodes, got %d", len(nodes))
	}
}

func TestServeNodeDetail_NotFound(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/node/nonexistent", nil)
	w := httptest.NewRecorder()
	h.serveNodeDetail(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp.StatusCode)
	}
}

func TestServeNodeDetail_EmptyID(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/node/", nil)
	w := httptest.NewRecorder()
	h.serveNodeDetail(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestServeStats_Empty(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test-nexus", true, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/stats", nil)
	w := httptest.NewRecorder()
	h.serveStats(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var s statsJSON
	json.NewDecoder(resp.Body).Decode(&s)

	if s.Total != 0 {
		t.Fatalf("expected 0 total, got %d", s.Total)
	}
	if s.NexusID != "test-nexus" {
		t.Fatalf("expected test-nexus, got %s", s.NexusID)
	}
	if !s.IsPrimary {
		t.Fatal("expected IsPrimary true")
	}
}

func TestServeStats_NonPrimary(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "secondary", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/stats", nil)
	w := httptest.NewRecorder()
	h.serveStats(w, req)

	var s statsJSON
	json.NewDecoder(w.Body).Decode(&s)
	if s.IsPrimary {
		t.Fatal("expected IsPrimary false")
	}
}

func TestServeReservoir(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/reservoir", nil)
	w := httptest.NewRecorder()
	h.serveReservoir(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestServeGroups_Empty(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/groups", nil)
	w := httptest.NewRecorder()
	h.serveGroupDetails(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var groups []map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&groups)
	// Groups may be empty or contain defaults
	_ = groups
}

func TestServeMesh_Empty(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "mesh-node", true, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/mesh", nil)
	w := httptest.NewRecorder()
	h.serveMesh(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var m meshJSON
	json.NewDecoder(resp.Body).Decode(&m)

	if m.NexusID != "mesh-node" {
		t.Fatalf("expected mesh-node, got %s", m.NexusID)
	}
	if !m.IsPrimary {
		t.Fatal("expected IsPrimary true")
	}
}

func TestNodeJSON_WithOffering(t *testing.T) {
	nj := nodeJSON{
		ID:     "test-node",
		Group:  "gpu",
		Status: "ALIVE",
		Offering: &offeringJSON{
			Type:     "compute",
			CPUCores: 8,
			RAMGB:    32,
			GPUs:     1,
			GPUModel: "A100",
			VRAMGB:   40,
		},
	}

	if nj.Offering.Type != "compute" {
		t.Fatalf("expected compute type, got %s", nj.Offering.Type)
	}
	if nj.Offering.GPUs != 1 {
		t.Fatalf("expected 1 GPU, got %d", nj.Offering.GPUs)
	}
}

func TestOfferingJSON(t *testing.T) {
	o := offeringJSON{
		Type:   "storage",
		DiskGB: 1000,
		BWGB:   10000,
	}
	if o.Type != "storage" {
		t.Fatalf("expected storage, got %s", o.Type)
	}
	if o.DiskGB != 1000 {
		t.Fatalf("expected 1000 GB, got %d", o.DiskGB)
	}
}

func TestPeerNodeData(t *testing.T) {
	p := PeerNodeData{
		ID:       "peer-1",
		Group:    "web",
		Status:   "ALIVE",
		Platform: "linux",
		CPUUsage: 55.0,
		RAMUsage: 65.0,
		PeerID:   "nexus-remote",
	}
	if p.PeerID != "nexus-remote" {
		t.Fatalf("expected nexus-remote, got %s", p.PeerID)
	}
}

func TestStatsJSON(t *testing.T) {
	s := statsJSON{}
	if s.Total != 0 {
		t.Fatalf("expected 0 total, got %d", s.Total)
	}
	s.Alive = 5
	s.Crashed = 2
	s.Peers = 3
	if s.Alive != 5 || s.Crashed != 2 || s.Peers != 3 {
		t.Fatal("stats field assignment failed")
	}
}

func TestMeshGroupsEmpty(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", true, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/mesh", nil)
	w := httptest.NewRecorder()
	h.serveMesh(w, req)

	var m meshJSON
	json.NewDecoder(w.Body).Decode(&m)

	gs, ok := m.Groups.(map[string]interface{})
	if !ok {
		t.Fatalf("expected groups map, got %T", m.Groups)
	}
	if len(gs) != 0 {
		t.Fatalf("expected empty groups, got %d: %v", len(gs), gs)
	}
}

func TestMeshOverlay(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", true, &sync.RWMutex{}, &[]PeerNodeData{})

	req := httptest.NewRequest("GET", "/api/mesh", nil)
	w := httptest.NewRecorder()
	h.serveMesh(w, req)

	var m meshJSON
	json.NewDecoder(w.Body).Decode(&m)

	if m.Stats.Total != 0 {
		t.Fatalf("expected 0 total stats, got %d", m.Stats.Total)
	}
}

func TestStatsPeerIntegration(t *testing.T) {
	peerMu := &sync.RWMutex{}
	peerList := []PeerNodeData{
		{ID: "peer-1", Status: "ALIVE", CPUUsage: 75.0},
		{ID: "peer-2", Status: "CRASHED"},
	}

	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "primary", true, peerMu, &peerList)

	req := httptest.NewRequest("GET", "/api/stats", nil)
	w := httptest.NewRecorder()
	h.serveStats(w, req)

	var s statsJSON
	json.NewDecoder(w.Body).Decode(&s)

	if s.Total != 2 {
		t.Fatalf("expected 2 total (both peers), got %d", s.Total)
	}
	if s.Alive != 1 {
		t.Fatalf("expected 1 alive peer, got %d", s.Alive)
	}
	if s.Crashed != 1 {
		t.Fatalf("expected 1 crashed peer, got %d", s.Crashed)
	}
	if s.Peers != 2 {
		t.Fatalf("expected 2 peers, got %d", s.Peers)
	}
}

func TestRegister(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	mux := http.NewServeMux()
	h.Register(mux)
	// Should not panic
}

func TestRegisterAPI(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", false, &sync.RWMutex{}, &[]PeerNodeData{})

	mux := http.NewServeMux()
	h.RegisterAPI(mux)
	// Should not panic
}

func TestNodeJSON(t *testing.T) {
	nj := nodeJSON{
		ID:       "node-x",
		Group:    "default",
		Status:   "ALIVE",
		Platform: "linux",
		Arch:     "amd64",
		CPUUsage: 42.5,
		RAMUsage: 60.0,
		LastSeen: time.Now().Format(time.RFC3339),
		PeerID:   "local",
	}
	if nj.ID != "node-x" {
		t.Fatalf("expected ID 'node-x', got '%s'", nj.ID)
	}
	if nj.CPUUsage != 42.5 {
		t.Fatalf("expected CPUUsage 42.5, got %.1f", nj.CPUUsage)
	}
}

func TestHandlerConcurrency(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	h := NewHandler(mgr, "test", true, &sync.RWMutex{}, &[]PeerNodeData{})

	done := make(chan bool, 3)
	handlerFuncs := []func(){
		func() {
			for i := 0; i < 10; i++ {
				h.serveStats(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/stats", nil))
			}
			done <- true
		},
		func() {
			for i := 0; i < 10; i++ {
				h.serveNodes(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/nodes", nil))
			}
			done <- true
		},
		func() {
			for i := 0; i < 10; i++ {
				h.serveReservoir(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/reservoir", nil))
			}
			done <- true
		},
	}

	for _, f := range handlerFuncs {
		go f()
	}
	for i := 0; i < 3; i++ {
		<-done
	}
}

func TestMeshStruct(t *testing.T) {
	m := meshJSON{
		NexusID:   "test",
		IsPrimary: true,
		Reservoir: fleet.Reservoir{},
		Stats:     statsJSON{Total: 5, Alive: 3},
		Groups:    map[string]interface{}{"web": struct{}{}},
	}
	if m.NexusID != "test" {
		t.Fatalf("expected NexusID 'test', got '%s'", m.NexusID)
	}
	if m.Stats.Total != 5 {
		t.Fatalf("expected 5 total stats, got %d", m.Stats.Total)
	}
}

// Ensure context import is used
func TestContextImport(t *testing.T) {
	_ = context.Background()
}
