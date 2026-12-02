package vnc

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// newTestManager creates an in-memory fleet.Manager for testing.
func newTestManager(t *testing.T) *fleet.Manager {
	t.Helper()
	mgr, err := fleet.NewManager(":memory:")
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	return mgr
}

// addAliveNode adds a node via UpdateHeartbeat (creates or updates).
func addAliveNode(mgr *fleet.Manager, id, group string, cpus int, ramGB float64, gpuModel string, gpus int) {
	mgr.UpdateHeartbeat(
		id, group, "linux", "ubuntu 22.04", "amd64",
		float64(cpus)/2.0, // cpu usage (half)
		0,                  // ram usage
		ramGB,
		100*1024*1024, // disk free 100MB
		200*1024*1024, // disk total 200MB
		0, 0,          // net sent/recv
		0.5, 0.3,      // load1, load5
		3600,          // uptime
		"10.0.0.1",    // ip
	)

	// Set GPU offering manually (UpdateHeartbeat doesn't set Offering fields)
	node := mgr.GetNode(id)
	if node != nil {
		node.Offering.GPUModel = gpuModel
		node.Offering.GPUs = gpus
	}
}

func addDeadNode(mgr *fleet.Manager, id, group string) {
	addAliveNode(mgr, id, group, 1, 1, "", 0)
	node := mgr.GetNode(id)
	if node != nil {
		node.Status = fleet.StatusCrashed
	}
}

// ---------------------------------------------------------------------------
// Constructor
// ---------------------------------------------------------------------------

func TestNewProxy_NilManager(t *testing.T) {
	p := NewProxy(nil, nil)
	if p == nil {
		t.Fatal("expected non-nil proxy")
	}
	if p.sessions == nil {
		t.Error("sessions map not initialized")
	}
	if p.nodeVNC == nil {
		t.Error("nodeVNC map not initialized")
	}
	// Default permission checker: allow all
	if !p.checkPerm("anyone", "any-device", "screen.control") {
		t.Error("default checker should allow everything")
	}
	if !p.checkPerm("", "", "") {
		t.Error("default checker should allow empty strings")
	}
}

func TestNewProxy_CustomPermissionChecker(t *testing.T) {
	allowNone := func(_, _, _ string) bool { return false }
	p := NewProxy(nil, allowNone)
	if p.checkPerm("x", "y", "z") {
		t.Error("custom checker should deny")
	}
}

// ---------------------------------------------------------------------------
// Register / Unregister VNC Server
// ---------------------------------------------------------------------------

func TestRegisterVNCServer(t *testing.T) {
	p := NewProxy(nil, nil)
	p.RegisterVNCServer("node-1", "10.0.0.1", 5900)

	p.nodeVNCMu.RLock()
	addr, ok := p.nodeVNC["node-1"]
	p.nodeVNCMu.RUnlock()

	if !ok {
		t.Fatal("expected node-1 to be registered")
	}
	if addr != "10.0.0.1:5900" {
		t.Fatalf("expected 10.0.0.1:5900, got %s", addr)
	}
}

func TestRegisterVNCServer_Overwrite(t *testing.T) {
	p := NewProxy(nil, nil)
	p.RegisterVNCServer("node-1", "10.0.0.1", 5900)
	p.RegisterVNCServer("node-1", "10.0.0.2", 5901)

	p.nodeVNCMu.RLock()
	addr, _ := p.nodeVNC["node-1"]
	p.nodeVNCMu.RUnlock()

	if addr != "10.0.0.2:5901" {
		t.Fatalf("expected overwritten address 10.0.0.2:5901, got %s", addr)
	}
}

func TestUnregisterVNCServer(t *testing.T) {
	p := NewProxy(nil, nil)
	p.RegisterVNCServer("node-1", "10.0.0.1", 5900)
	p.UnregisterVNCServer("node-1")

	p.nodeVNCMu.RLock()
	_, ok := p.nodeVNC["node-1"]
	p.nodeVNCMu.RUnlock()

	if ok {
		t.Fatal("expected node-1 to be unregistered")
	}
}

func TestUnregisterVNCServer_NoOp(t *testing.T) {
	p := NewProxy(nil, nil)
	p.UnregisterVNCServer("nonexistent") // should not panic
	// Verify proxy still functional after no-op
	p.RegisterVNCServer("vnc1", "127.0.0.1", 5900)
	sessions := p.GetActiveSessions()
	if sessions == nil {
		t.Fatal("GetActiveSessions should return non-nil")
	}
}

// ---------------------------------------------------------------------------
// resolveTarget
// ---------------------------------------------------------------------------

func TestResolveTarget_ExplicitNode(t *testing.T) {
	mgr := newTestManager(t)
	addAliveNode(mgr, "node-a", "gpu", 8, 32, "A100", 1)
	p := NewProxy(mgr, nil)

	target := p.resolveTarget("node-a", "")
	if target != "node-a" {
		t.Fatalf("expected node-a, got %s", target)
	}
}

func TestResolveTarget_ExplicitNode_Dead(t *testing.T) {
	mgr := newTestManager(t)
	addDeadNode(mgr, "node-dead", "")
	p := NewProxy(mgr, nil)

	target := p.resolveTarget("node-dead", "")
	if target != "" {
		t.Fatalf("expected empty for dead node, got %s", target)
	}
}

func TestResolveTarget_ExplicitNode_Missing(t *testing.T) {
	mgr := newTestManager(t)
	p := NewProxy(mgr, nil)

	target := p.resolveTarget("node-missing", "")
	if target != "" {
		t.Fatalf("expected empty for missing node, got %s", target)
	}
}

func TestResolveTarget_Group(t *testing.T) {
	mgr := newTestManager(t)
	addAliveNode(mgr, "cpu-node", "pool", 4, 8, "", 0)
	addAliveNode(mgr, "gpu-node", "pool", 8, 64, "T4", 1)
	p := NewProxy(mgr, nil)

	target := p.resolveTarget("", "pool")
	if target != "gpu-node" {
		t.Fatalf("expected gpu-node (GPU bonus), got %s", target)
	}
}

func TestResolveTarget_Group_AllDead(t *testing.T) {
	mgr := newTestManager(t)
	addDeadNode(mgr, "dead-1", "pool")
	addDeadNode(mgr, "dead-2", "pool")
	p := NewProxy(mgr, nil)

	target := p.resolveTarget("", "pool")
	if target != "" {
		t.Fatalf("expected empty when all dead, got %s", target)
	}
}

func TestResolveTarget_BestOverall(t *testing.T) {
	mgr := newTestManager(t)
	addAliveNode(mgr, "small", "", 2, 2, "", 0)
	addAliveNode(mgr, "big", "", 16, 128, "A100", 4)
	addDeadNode(mgr, "dead-big", "")
	p := NewProxy(mgr, nil)

	target := p.resolveTarget("", "")
	if target != "big" {
		t.Fatalf("expected big (best alive), got %s", target)
	}
}

// ---------------------------------------------------------------------------
// GetActiveSessions
// ---------------------------------------------------------------------------

func TestGetActiveSessions_Empty(t *testing.T) {
	p := NewProxy(nil, nil)
	sessions := p.GetActiveSessions()
	if len(sessions) != 0 {
		t.Fatalf("expected 0 sessions, got %d", len(sessions))
	}
}

func TestGetActiveSessions_AfterSession(t *testing.T) {
	p := NewProxy(nil, nil)

	// Manually insert a session
	p.sessionsMu.Lock()
	p.sessions["test-sess"] = &session{
		id:       "test-sess",
		nodeID:   "node-1",
		bridgeCh: make(chan struct{}),
		created:  time.Now().Add(-30 * time.Second),
	}
	p.sessionsMu.Unlock()

	sessions := p.GetActiveSessions()
	if len(sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(sessions))
	}
	if sessions[0]["node_id"] != "node-1" {
		t.Fatalf("expected node_id node-1, got %v", sessions[0]["node_id"])
	}
	dur, ok := sessions[0]["duration"].(int)
	if !ok || dur < 29 {
		t.Fatalf("expected duration >= 29s, got %v (type %T)", sessions[0]["duration"], sessions[0]["duration"])
	}
}

// ---------------------------------------------------------------------------
// HandleNoVNC
// ---------------------------------------------------------------------------

func TestHandleNoVNC(t *testing.T) {
	p := NewProxy(nil, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/vnc/", nil)

	p.HandleNoVNC(rec, req)

	resp := rec.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "text/html; charset=utf-8" {
		t.Fatalf("expected text/html, got %s", ct)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("expected non-empty HTML body")
	}
}

// ---------------------------------------------------------------------------
// checkVNCWebSocketOrigin
// ---------------------------------------------------------------------------

func TestCheckOrigin_NoOrigin(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	if !checkVNCWebSocketOrigin(req) {
		t.Error("expected allow when no Origin header")
	}
}

func TestCheckOrigin_SameOrigin(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Host = "example.com:8080"
	req.Header.Set("Origin", "http://example.com:8080")

	if !checkVNCWebSocketOrigin(req) {
		t.Error("expected allow for same-origin request")
	}
}

func TestCheckOrigin_CrossOriginDenied(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Host = "example.com"
	req.Header.Set("Origin", "https://evil.com")

	if checkVNCWebSocketOrigin(req) {
		t.Error("expected deny for cross-origin request")
	}
}

func TestCheckOrigin_WildcardEnv(t *testing.T) {
	os.Setenv("ALLOWED_ORIGINS", "*")
	defer os.Unsetenv("ALLOWED_ORIGINS")

	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set("Origin", "https://anything.com")

	if !checkVNCWebSocketOrigin(req) {
		t.Error("expected allow when ALLOWED_ORIGINS=*")
	}
}

func TestCheckOrigin_ExplicitAllowlist(t *testing.T) {
	os.Setenv("ALLOWED_ORIGINS", "https://trusted.com,https://app.com")
	defer os.Unsetenv("ALLOWED_ORIGINS")

	tests := []struct {
		origin string
		allow  bool
	}{
		{"https://trusted.com", true},
		{"https://app.com", true},
		{"https://evil.com", false},
		{"http://trusted.com", false}, // different scheme
	}
	for _, tt := range tests {
		t.Run(tt.origin, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/ws", nil)
			req.Header.Set("Origin", tt.origin)
			if got := checkVNCWebSocketOrigin(req); got != tt.allow {
				t.Errorf("checkOrigin(%q) = %v, want %v", tt.origin, got, tt.allow)
			}
		})
	}
}

func TestCheckOrigin_OriginMismatch(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Host = "myserver.com:9090"
	req.Header.Set("Origin", "http://myserver.com:8080") // port mismatch

	if checkVNCWebSocketOrigin(req) {
		t.Error("expected deny for origin port mismatch")
	}
}

// ---------------------------------------------------------------------------
// SetDialer
// ---------------------------------------------------------------------------

func TestSetDialer(t *testing.T) {
	p := NewProxy(nil, nil)
	if p.dial != nil {
		t.Fatal("expected nil dialer initially")
	}

	dialer := func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, fmt.Errorf("dial not configured for test")
	}
	p.SetDialer(dialer)
	if p.dial == nil {
		t.Fatal("expected non-nil dialer after SetDialer")
	}
}

// ---------------------------------------------------------------------------
// Concurrency: concurrent register/unregister
// ---------------------------------------------------------------------------

func TestConcurrentRegisterUnregister(t *testing.T) {
	p := NewProxy(nil, nil)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("node-%d", i%10)
			p.RegisterVNCServer(id, "10.0.0.1", 5900)
			p.UnregisterVNCServer(id)
		}(i)
	}
	wg.Wait()
	// Should not race or panic
}

// ---------------------------------------------------------------------------
// Edge cases: resolveTarget with nil manager
// ---------------------------------------------------------------------------

func TestResolveTarget_EmptyManager(t *testing.T) {
	mgr := newTestManager(t)
	p := NewProxy(mgr, nil)
	if target := p.resolveTarget("", ""); target != "" {
		t.Fatalf("expected empty with no nodes, got %s", target)
	}
}

// ---------------------------------------------------------------------------
// HandleWebSocket (connection-level tests via httptest)
// ---------------------------------------------------------------------------

func TestHandleWebSocket_NoNodeParam(t *testing.T) {
	mgr := newTestManager(t)
	p := NewProxy(mgr, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/vnc/ws", nil)

	p.HandleWebSocket(rec, req)

	resp := rec.Result()
	defer resp.Body.Close()

	// No node param → no target, expect 503
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", resp.StatusCode)
	}
}
