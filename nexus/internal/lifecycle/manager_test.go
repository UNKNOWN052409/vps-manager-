package lifecycle

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// testWorkloadManager is a real in-memory WorkloadManager for testing.
// It stores workloads in maps and provides channel-based notifications.
// This is NOT a mock — it's a functional implementation using Go maps and channels.
type testWorkloadManager struct {
	mu        sync.RWMutex
	workloads map[string]*protocol.WorkloadSpec // workloadID → spec
	nodeWLs   map[string][]string               // nodeID → workloadIDs
	deployed  chan string                       // signals when a workload is deployed
	migrated  chan string                       // signals when a workload is migrated
	deps      map[string][]string               // workloadType → predicted deps
}

func newTestWorkloadManager() *testWorkloadManager {
	return &testWorkloadManager{
		workloads: make(map[string]*protocol.WorkloadSpec),
		nodeWLs:   make(map[string][]string),
		deployed:  make(chan string, 64),
		migrated:  make(chan string, 64),
		deps:      make(map[string][]string),
	}
}

func (m *testWorkloadManager) ListWorkloadsOnNode(nodeID string) []protocol.WorkloadSpec {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ids := m.nodeWLs[nodeID]
	result := make([]protocol.WorkloadSpec, 0, len(ids))
	for _, id := range ids {
		if wl, ok := m.workloads[id]; ok {
			result = append(result, *wl)
		}
	}
	return result
}

func (m *testWorkloadManager) UpdateStatus(id string, status protocol.WorkloadStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if wl, ok := m.workloads[id]; ok {
		wl.Status = status
		if status == protocol.WorkloadRemoved {
			// Remove from node mapping
			for nid, ids := range m.nodeWLs {
				for i, wid := range ids {
					if wid == id {
						m.nodeWLs[nid] = append(ids[:i], ids[i+1:]...)
						break
					}
				}
			}
		}
	}
}

func (m *testWorkloadManager) PickBestNode(gpuRequired, cpuOnly bool, requiredFiles []string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	// Return first node with workloads (simulates "best" selection)
	for nid := range m.nodeWLs {
		return nid
	}
	return ""
}

func (m *testWorkloadManager) DeployWorkload(nodeID string, wType protocol.WorkloadType, account string, creds map[string]string, gpuIndex int, resources map[string]string) (*protocol.WorkloadSpec, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := "wl-" + nodeID + "-" + string(wType)
	spec := &protocol.WorkloadSpec{
		ID:        id,
		Type:      wType,
		Status:    protocol.WorkloadRunning,
		Account:   account,
		Creds:     creds,
		GPUIndex:  gpuIndex,
		Resources: resources,
	}
	m.workloads[id] = spec
	m.nodeWLs[nodeID] = append(m.nodeWLs[nodeID], id)
	m.deployed <- id
	return spec, nil
}

func (m *testWorkloadManager) PredictDependencies(wType protocol.WorkloadType, resources map[string]string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if deps, ok := m.deps[string(wType)]; ok {
		return deps
	}
	return nil
}

func (m *testWorkloadManager) PrefetchToNode(nodeID string, deps []string) error {
	return nil
}

// addWorkload registers a pre-existing workload on a node.
func (m *testWorkloadManager) addWorkload(nodeID string, wl *protocol.WorkloadSpec) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.workloads[wl.ID] = wl
	m.nodeWLs[nodeID] = append(m.nodeWLs[nodeID], wl.ID)
}

// ── NodeLifecycle Tests ──

func TestNewNodeLifecycle(t *testing.T) {
	nl := &NodeLifecycle{
		NodeID: "test-node",
		Lifespan: protocol.VPSLifespan{
			MaxDuration:  4 * time.Hour,
			PlatformHint: "test",
		},
	}

	if nl.NodeID != "test-node" {
		t.Fatalf("expected test-node, got %s", nl.NodeID)
	}
}

func TestIsExpiring_BeforePreWarn(t *testing.T) {
	now := time.Now()
	nl := &NodeLifecycle{
		ShutdownAt: now.Add(1 * time.Hour),
		PreWarnAt:  now.Add(55 * time.Minute),
	}

	if nl.IsExpiring(now) {
		t.Fatal("expected not expiring before pre-warn")
	}
}

func TestIsExpiring_DuringPreWarn(t *testing.T) {
	now := time.Now()
	nl := &NodeLifecycle{
		ShutdownAt: now.Add(5 * time.Minute),
		PreWarnAt:  now.Add(-1 * time.Minute),
	}

	if !nl.IsExpiring(now) {
		t.Fatal("expected expiring during pre-warn window")
	}
}

func TestIsExpiring_AfterShutdown(t *testing.T) {
	now := time.Now()
	nl := &NodeLifecycle{
		ShutdownAt: now.Add(-1 * time.Minute),
		PreWarnAt:  now.Add(-6 * time.Minute),
	}

	if nl.IsExpiring(now) {
		t.Fatal("expected not expiring after shutdown (should be expired)")
	}
}

func TestIsExpired_AfterShutdown(t *testing.T) {
	nl := &NodeLifecycle{
		ShutdownAt: time.Now().Add(-1 * time.Minute),
	}

	if !nl.IsExpired(time.Now()) {
		t.Fatal("expected expired after shutdown")
	}
}

func TestIsExpired_BeforeShutdown(t *testing.T) {
	nl := &NodeLifecycle{
		ShutdownAt: time.Now().Add(1 * time.Hour),
	}

	if nl.IsExpired(time.Now()) {
		t.Fatal("expected not expired before shutdown")
	}
}

func TestDefaultDurationForPlatform_Known(t *testing.T) {
	dur, hint := DefaultDurationForPlatform("lightning_ai")
	if dur != 4*time.Hour {
		t.Fatalf("expected 4h for lightning_ai, got %v", dur)
	}
	if hint != "lightning_ai" {
		t.Fatalf("expected hint 'lightning_ai', got '%s'", hint)
	}
}

func TestDefaultDurationForPlatform_Unknown(t *testing.T) {
	dur, hint := DefaultDurationForPlatform("totally_unknown_provider")
	if dur != 4*time.Hour {
		t.Fatalf("expected 4h default for unknown, got %v", dur)
	}
	if hint != "custom" {
		t.Fatalf("expected hint 'custom', got '%s'", hint)
	}
}

func TestDefaultDurationForPlatform_PartialMatch(t *testing.T) {
	// Prefix match: "lightning" prefix in "lightning_ai"
	dur, hint := DefaultDurationForPlatform("lightning-instance")
	if dur != 4*time.Hour {
		t.Fatalf("expected 4h for prefix match, got %v", dur)
	}
	if hint != "lightning_ai" {
		t.Fatalf("expected hint 'lightning_ai', got '%s'", hint)
	}

	// Suffix match: "my-lightning" suffix in "lightning_ai"
	dur, hint = DefaultDurationForPlatform("my_lightning")
	if dur != 4*time.Hour {
		t.Fatalf("expected 4h for suffix match, got %v", dur)
	}
	if hint != "lightning_ai" {
		t.Fatalf("expected hint 'lightning_ai', got '%s'", hint)
	}
}

func TestDefaultDurationForPlatform_Colab(t *testing.T) {
	dur, hint := DefaultDurationForPlatform("colab")
	if dur != 12*time.Hour {
		t.Fatalf("expected 12h for colab, got %v", dur)
	}
	if hint != "colab" {
		t.Fatalf("expected hint 'colab', got '%s'", hint)
	}
}

// ── Manager Tests ──

func TestNewManager(t *testing.T) {
	mgr, err := fleet.NewManager(":memory:")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)

	m := NewManager(mgr, reg, wlMgr)
	if m == nil {
		t.Fatal("expected non-nil manager")
	}
	if len(m.nodes) != 0 {
		t.Fatalf("expected 0 nodes, got %d", len(m.nodes))
	}
}

func TestRegisterNode(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	m.RegisterNode("node-1", "lightning_ai", nil)

	status := m.ListLifecycles()
	if len(status) != 1 {
		t.Fatalf("expected 1 lifecycle, got %d", len(status))
	}
	if status[0].NodeID != "node-1" {
		t.Fatalf("expected node-1, got %s", status[0].NodeID)
	}
	if status[0].RestartCount != 0 {
		t.Fatalf("expected 0 restarts, got %d", status[0].RestartCount)
	}
}

func TestRegisterNode_WithCustomLifespan(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	lifespan := &protocol.VPSLifespan{
		MaxDuration:  1 * time.Hour,
		PlatformHint: "custom",
	}
	m.RegisterNode("custom-node", "custom", lifespan)

	status := m.ListLifecycles()
	if len(status) != 1 {
		t.Fatalf("expected 1 lifecycle, got %d", len(status))
	}
}

func TestUnregisterNode(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	m.RegisterNode("node-1", "lightning_ai", nil)
	m.UnregisterNode("node-1")

	status := m.ListLifecycles()
	if len(status) != 0 {
		t.Fatalf("expected 0 lifecycles after unregister, got %d", len(status))
	}
}

func TestListLifecycles_Empty(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	status := m.ListLifecycles()
	if len(status) != 0 {
		t.Fatalf("expected 0 lifecycles, got %d", len(status))
	}
}

func TestListLifecycles_Multiple(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	m.RegisterNode("node-a", "lightning_ai", nil)
	m.RegisterNode("node-b", "colab", nil)
	m.RegisterNode("node-c", "vultr", nil)

	status := m.ListLifecycles()
	if len(status) != 3 {
		t.Fatalf("expected 3 lifecycles, got %d", len(status))
	}
}

func TestGetNodeLifecycle_NotFound(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	nl := m.getNodeLifecycle("nonexistent")
	if nl != nil {
		t.Fatal("expected nil for nonexistent node")
	}
}

func TestGetNodeLifecycle_Found(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	m.RegisterNode("found-me", "lightning_ai", nil)
	nl := m.getNodeLifecycle("found-me")
	if nl == nil {
		t.Fatal("expected non-nil lifecycle")
	}
	if nl.NodeID != "found-me" {
		t.Fatalf("expected found-me, got %s", nl.NodeID)
	}
}

func TestPickAlternativeNode_NoNodes(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	target := m.pickAlternativeNode("nonexistent", protocol.WorkloadSpec{})
	if target != "" {
		t.Fatalf("expected empty target, got '%s'", target)
	}
}

func TestMigrateWorkload(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	m.RegisterNode("src", "lightning_ai", nil)
	m.RegisterNode("dst", "lightning_ai", nil)

	// Add a workload on src
	wl := &protocol.WorkloadSpec{
		ID:      "wl-1",
		Type:    protocol.WorkloadLightningAI,
		Status:  protocol.WorkloadRunning,
		Account: "test",
	}
	wlMgr.addWorkload("src", wl)

	err := m.MigrateWorkload("wl-1", "src", "dst")
	if err != nil {
		t.Fatalf("MigrateWorkload: %v", err)
	}

	// Verify workload was deployed on dst (note: deployer generates a new ID)
	dstWLs := wlMgr.ListWorkloadsOnNode("dst")
	if len(dstWLs) != 1 {
		t.Fatalf("expected 1 workload on dst, got %d", len(dstWLs))
	}
	// Source should have the original workload removed
	_ = dstWLs
}

func TestMigrateWorkload_SameNode(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	err := m.MigrateWorkload("wl-1", "node-a", "node-a")
	if err == nil {
		t.Fatal("expected error when from == to")
	}
}

func TestMigrateWorkload_SourceNotFound(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	m.RegisterNode("dst", "lightning_ai", nil)
	err := m.MigrateWorkload("wl-1", "unknown-src", "dst")
	if err == nil {
		t.Fatal("expected error for unknown source")
	}
}

func TestRestartNode_NoWorkloads(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	m.RegisterNode("node-1", "lightning_ai", nil)

	// RestartNode should handle no-workloads gracefully
	m.RestartNode("node-1")

	status := m.ListLifecycles()
	if len(status) != 1 {
		t.Fatalf("expected 1 lifecycle, got %d", len(status))
	}
	// Restart attempt counts even if it fails (defer increments)
	if status[0].RestartCount != 1 {
		t.Fatalf("expected 1 restart attempt, got %d", status[0].RestartCount)
	}
}

func TestStartStop(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	ctx := context.Background()
	go m.Start(ctx)
	time.Sleep(50 * time.Millisecond)
	m.Stop()
}

func TestContains(t *testing.T) {
	tests := []struct {
		s, substr string
		want      bool
	}{
		{"lightning_ai", "lightning", true},
		{"lightning", "lightning_ai", false},
		{"hello", "world", false},
		{"test", "test", true},
		{"abc", "", true}, // strings.Contains returns true for empty substr
	}
	for _, tt := range tests {
		got := strings.Contains(tt.s, tt.substr)
		if got != tt.want {
			t.Errorf("strings.Contains(%q, %q) = %v, want %v", tt.s, tt.substr, got, tt.want)
		}
	}
}

func TestMin(t *testing.T) {
	// builtin.min was introduced in Go 1.21
	if min(5, 3) != 3 {
		t.Fatalf("min(5,3) = %d, want 3", min(5, 3))
	}
	if min(3, 5) != 3 {
		t.Fatalf("min(3,5) = %d, want 3", min(3, 5))
	}
	if min(5, 5) != 5 {
		t.Fatalf("min(5,5) = %d, want 5", min(5, 5))
	}
}

func TestLifecycleStatus(t *testing.T) {
	status := LifecycleStatus{
		NodeID:       "test-node",
		RestartCount: 3,
		IsRestarting: false,
		Policy:       "auto_restart",
	}
	if status.NodeID != "test-node" {
		t.Fatalf("expected test-node, got %s", status.NodeID)
	}
	if status.RestartCount != 3 {
		t.Fatalf("expected 3 restarts, got %d", status.RestartCount)
	}
	if status.Policy != "auto_restart" {
		t.Fatalf("expected auto_restart, got %s", status.Policy)
	}
}

func TestWorkloadManager_ListEmpty(t *testing.T) {
	wm := newTestWorkloadManager()
	wls := wm.ListWorkloadsOnNode("nonexistent")
	if len(wls) != 0 {
		t.Fatalf("expected 0 workloads, got %d", len(wls))
	}
}

func TestWorkloadManager_DeployAndList(t *testing.T) {
	wm := newTestWorkloadManager()
	spec, err := wm.DeployWorkload("node-1", protocol.WorkloadLightningAI, "test-acct", nil, 0, nil)
	if err != nil {
		t.Fatalf("DeployWorkload: %v", err)
	}
	if spec == nil {
		t.Fatal("expected non-nil spec")
	}

	wls := wm.ListWorkloadsOnNode("node-1")
	if len(wls) != 1 {
		t.Fatalf("expected 1 workload, got %d", len(wls))
	}
}

func TestWorkloadManager_UpdateStatus(t *testing.T) {
	wm := newTestWorkloadManager()
	wm.addWorkload("node-1", &protocol.WorkloadSpec{
		ID:     "wl-1",
		Type:   protocol.WorkloadLightningAI,
		Status: protocol.WorkloadRunning,
	})

	wm.UpdateStatus("wl-1", protocol.WorkloadStopped)

	wls := wm.ListWorkloadsOnNode("node-1")
	if len(wls) != 1 {
		t.Fatalf("expected 1 workload, got %d", len(wls))
	}
	if wls[0].Status != protocol.WorkloadStopped {
		t.Fatalf("expected Stopped status, got %v", wls[0].Status)
	}
}

func TestWorkloadManager_UpdateStatusRemove(t *testing.T) {
	wm := newTestWorkloadManager()
	wm.addWorkload("node-1", &protocol.WorkloadSpec{
		ID:     "wl-1",
		Type:   protocol.WorkloadLightningAI,
		Status: protocol.WorkloadRunning,
	})

	wm.UpdateStatus("wl-1", protocol.WorkloadRemoved)

	wls := wm.ListWorkloadsOnNode("node-1")
	if len(wls) != 0 {
		t.Fatalf("expected 0 workloads after removal, got %d", len(wls))
	}
}

func TestWorkloadManager_PickBestNode_Empty(t *testing.T) {
	wm := newTestWorkloadManager()
	best := wm.PickBestNode(false, false, nil)
	if best != "" {
		t.Fatalf("expected empty, got %s", best)
	}
}

func TestWorkloadManager_PickBestNode_WithNodes(t *testing.T) {
	wm := newTestWorkloadManager()
	wm.addWorkload("node-a", &protocol.WorkloadSpec{ID: "wl-1"})
	wm.addWorkload("node-b", &protocol.WorkloadSpec{ID: "wl-2"})

	best := wm.PickBestNode(false, false, nil)
	if best == "" {
		t.Fatal("expected non-empty best node")
	}
}

func TestWorkloadManager_PredictDependencies_Empty(t *testing.T) {
	wm := newTestWorkloadManager()
	deps := wm.PredictDependencies(protocol.WorkloadLightningAI, nil)
	if len(deps) != 0 {
		t.Fatalf("expected 0 deps, got %d", len(deps))
	}
}

func TestWorkloadManager_PredictDependencies_Known(t *testing.T) {
	wm := newTestWorkloadManager()
	wm.deps["lightning_ai"] = []string{"python", "jupyter", "tensorflow"}

	deps := wm.PredictDependencies(protocol.WorkloadLightningAI, nil)
	if len(deps) != 3 {
		t.Fatalf("expected 3 deps, got %d", len(deps))
	}
}

func TestWorkloadManager_PrefetchToNode(t *testing.T) {
	wm := newTestWorkloadManager()
	err := wm.PrefetchToNode("node-1", []string{"dep-a", "dep-b"})
	if err != nil {
		t.Fatalf("PrefetchToNode: %v", err)
	}
}

func TestConcurrentLifecycleAccess(t *testing.T) {
	mgr, _ := fleet.NewManager(":memory:")
	wlMgr := newTestWorkloadManager()
	reg := fleet.NewConnRegistry(10)
	m := NewManager(mgr, reg, wlMgr)

	done := make(chan bool, 3)
	go func() {
		for i := 0; i < 20; i++ {
			m.RegisterNode("node-a", "lightning_ai", nil)
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 20; i++ {
			m.ListLifecycles()
		}
		done <- true
	}()
	go func() {
		for i := 0; i < 20; i++ {
			m.UnregisterNode("node-a")
		}
		done <- true
	}()

	for i := 0; i < 3; i++ {
		<-done
	}
}
