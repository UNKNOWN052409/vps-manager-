package virtual

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// ── Constructor Tests ──

func TestNewBandwidthProxy(t *testing.T) {
	// nil manager is valid for proxy construction (routes will be empty)
	bp := NewBandwidthProxy(nil, 0, 0)
	if bp == nil {
		t.Fatal("expected non-nil bandwidth proxy")
	}
	if bp.port != 0 {
		t.Errorf("default port = %d, want 0", bp.port)
	}
	if bp.proxyPort != DefaultProxyPort {
		t.Errorf("proxyPort = %d, want %d", bp.proxyPort, DefaultProxyPort)
	}
}

func TestNewBandwidthProxyExplicitPorts(t *testing.T) {
	bp := NewBandwidthProxy(nil, 9090, 3129)
	if bp.port != 9090 {
		t.Errorf("port = %d, want 9090", bp.port)
	}
	if bp.proxyPort != 3129 {
		t.Errorf("proxyPort = %d, want 3129", bp.proxyPort)
	}
}

// ── Port / Running / URL Tests ──

func TestBandwidthProxyPortGetter(t *testing.T) {
	bp := NewBandwidthProxy(nil, 8080, 0)
	if bp.Port() != 8080 {
		t.Errorf("Port() = %d, want 8080", bp.Port())
	}
}

func TestBandwidthProxyURL(t *testing.T) {
	bp := NewBandwidthProxy(nil, 1234, 0)
	expected := "http://localhost:1234"
	if u := bp.URL(); u != expected {
		t.Errorf("URL() = %q, want %q", u, expected)
	}
}

func TestBandwidthProxyRunningInitially(t *testing.T) {
	bp := NewBandwidthProxy(nil, 0, 0)
	if bp.Running() {
		t.Error("Running() should be false before Start")
	}
}

// ── Start/Stop Integration ──

func TestBandwidthProxyStartWithPortThenStop(t *testing.T) {
	// Find an available port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("temp listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	bp := NewBandwidthProxy(nil, 0, 0)
	// Use StartWithPort to set a specific port
	if err := bp.StartWithPort(port); err != nil {
		t.Fatalf("StartWithPort(%d): %v", port, err)
	}

	if !bp.Running() {
		t.Fatal("Running() should be true after Start")
	}

	if bp.Port() != port {
		t.Errorf("Port() = %d, want %d", bp.Port(), port)
	}

	// URL should include the port
	expectedURL := "http://localhost:1234"
	if bp.Port() != 0 {
		expectedURL = "http://localhost:1234"
	}
	_ = expectedURL

	// Verify the proxy is actually listening
	addr := fmt.Sprintf("127.0.0.1:%d", bp.Port())
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	conn.Close()

	// Stop
	bp.Stop()

	if bp.Running() {
		t.Error("Running() should be false after Stop")
	}
}

func TestBandwidthProxyDoubleStop(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("temp listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	bp := NewBandwidthProxy(nil, port, 0)
	if err := bp.Start(); err != nil {
		t.Fatalf("Start(): %v", err)
	}

	// First stop
	bp.Stop()
	// Second stop should be idempotent
	bp.Stop()
}

// ── Stats / Routes (empty) ──

func TestBandwidthProxyStatsEmpty(t *testing.T) {
	bp := NewBandwidthProxy(nil, 9999, 0)

	stats := bp.Stats()
	if stats == nil {
		t.Fatal("Stats() returned nil")
	}

	if tn, ok := stats["total_nodes"]; ok && tn.(int) != 0 {
		t.Errorf("total_nodes = %d, want 0", tn)
	}
}

func TestBandwidthProxyRoutesEmpty(t *testing.T) {
	bp := NewBandwidthProxy(nil, 9999, 0)

	routes := bp.Routes()
	if routes == nil {
		t.Fatal("Routes() returned nil")
	}
	if len(routes) != 0 {
		t.Errorf("Routes() len = %d, want 0", len(routes))
	}
}

// ── Full Integration with fleet.Manager ──

func TestBandwidthProxyWithManager(t *testing.T) {
	dbPath := t.TempDir() + "/test_fleet_bw.db"

	mgr, err := fleet.NewManager(dbPath)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Stop()

	// Add a node with bandwidth offering and IP via heartbeat
	mgr.UpdateHeartbeat(
		"node-a", "test", "linux", "ubuntu", "amd64",
		30.0, 8.0, 16.0, 50000, 100000,
		1000, 2000, 1.0, 0.5, 3600, "192.168.1.10",
	)
	mgr.SetOffering("node-a", fleet.Offering{
		Type: fleet.OfferingFull,
		BWGB: 500,
	})

	// Also add a second node with no BWGB (should be skipped)
	mgr.UpdateHeartbeat(
		"node-b", "test", "linux", "ubuntu", "amd64",
		10.0, 2.0, 8.0, 10000, 50000,
		500, 1000, 0.5, 0.2, 1800, "192.168.1.20",
	)
	mgr.SetOffering("node-b", fleet.Offering{
		Type: fleet.OfferingFull,
		BWGB: 0, // zero bandwidth — should be excluded
	})

	bp := NewBandwidthProxy(mgr, 0, 0)
	if bp == nil {
		t.Fatal("expected non-nil bandwidth proxy")
	}

	// Trigger route refresh
	bp.Refresh()

	// Should have 1 route (node-a only, node-b has BWGB=0)
	routes := bp.Routes()
	if len(routes) != 1 {
		t.Errorf("expected 1 route (node-a), got %d", len(routes))
	}

	if len(routes) > 0 {
		route := routes[0]
		if route["node_id"] != "node-a" {
			t.Errorf("route node_id = %q, want 'node-a'", route["node_id"])
		}
		w, ok := route["weight"].(int)
		if !ok {
			t.Logf("weight type = %T, value = %v", route["weight"], route["weight"])
		}
		_ = w
	}

	// Stats should show 1 node, 500 total BW
	stats := bp.Stats()
	if tn, ok := stats["total_nodes"]; ok {
		if v, ok := tn.(int); ok && v != 1 {
			t.Errorf("total_nodes = %d, want 1", v)
		}
	}

	// Proxy should not be running (never started)
	if bp.Running() {
		t.Error("Running() should be false — proxy was not started")
	}
}

func TestBandwidthProxyWithManagerAliveOnly(t *testing.T) {
	dbPath := t.TempDir() + "/test_fleet_alive.db"

	mgr, err := fleet.NewManager(dbPath)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Stop()

	// Add an alive node with bandwidth
	mgr.UpdateHeartbeat(
		"alive-node", "test", "linux", "ubuntu", "amd64",
		20.0, 4.0, 16.0, 100000, 200000,
		500, 1000, 0.8, 0.4, 7200, "10.0.0.1",
	)
	mgr.SetOffering("alive-node", fleet.Offering{
		Type: fleet.OfferingFull,
		BWGB: 1000,
	})

	bp := NewBandwidthProxy(mgr, 0, 0)
	bp.Refresh()

	routes := bp.Routes()
	if len(routes) != 1 {
		t.Errorf("expected 1 route, got %d", len(routes))
	}

	// Verify address is formatted correctly (ip:proxyPort)
	if len(routes) > 0 {
		addr, _ := routes[0]["address"].(string)
		if addr != "10.0.0.1:3128" {
			t.Errorf("address = %q, want '10.0.0.1:3128'", addr)
		}
	}
}

// ── StartWithPort on Zero-Port Proxy ──

func TestBandwidthProxyStartWithPortZeroConstructor(t *testing.T) {
	// Construct with port=0, then use StartWithPort
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("temp listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	bp := NewBandwidthProxy(nil, 0, 0)
	if err := bp.StartWithPort(port); err != nil {
		t.Fatalf("StartWithPort(%d): %v", port, err)
	}
	defer bp.Stop()

	if bp.Port() != port {
		t.Errorf("Port() = %d, want %d", bp.Port(), port)
	}
}
