package harness

// ═══════════════════════════════════════════════════════════════
// Ceiling-Level Tests for SentinelSim
//
// Tests use a real WebSocket echo server (httptest) real integration.
// Every test builds real connections, sends real heartbeats.
//
// Per rule.md §6.1: functional tests for connection, heartbeat,
// kill, stats, and graceful shutdown.
// ═══════════════════════════════════════════════════════════════

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// newWSServer creates a real WebSocket server that acts as a simple Core.
// It echoes heartbeat responses and tracks connections.
func newWSServer(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var connCount int32

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade error: %v", err)
			return
		}
		atomic.AddInt32(&connCount, 1)

		// Read loop — echo back a simple acknowledgment for heartbeats
		go func() {
			defer conn.Close()
			for {
				_, msg, err := conn.ReadMessage()
				if err != nil {
					return
				}
				// Parse envelope, echo back a command if requested
				var env protocol.Envelope
				if err := json.Unmarshal(msg, &env); err != nil {
					continue
				}
				// For heartbeats, send back a simple command to verify bidirectional comms
				if env.Type == protocol.TypeHeartbeat {
					cmd := protocol.MarshalCommand(protocol.Command{
						CmdID:  "echo-test",
						Action: "uptime",
					})
					resp, _ := json.Marshal(cmd)
					conn.WriteMessage(websocket.TextMessage, resp)
				}
			}
		}()
	}))

	return srv, &connCount
}

// TestSentinelSimConnect verifies that a sentinel can connect to a real Core.
func TestSentinelSimConnect(t *testing.T) {
	srv, _ := newWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := NewSentinelSim(wsURL, "test-node-1", "default")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer s.Stop()

	if !s.IsAlive() {
		t.Error("sentinel should be alive after Connect")
	}
}

// TestSentinelSimStartStop creates a sentinel, connects, starts the heartbeat
// loop, waits for a few heartbeats, then stops gracefully.
func TestSentinelSimStartStop(t *testing.T) {
	srv, _ := newWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := NewSentinelSim(wsURL, "test-node-2", "gpu")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	// Fast heartbeats for testing
	s.SetHeartbeatInterval(50 * time.Millisecond)

	s.Start()
	defer s.Stop()

	// Wait for at least 3 heartbeats
	time.Sleep(200 * time.Millisecond)

	hb := s.HBsSent.Load()
	if hb == 0 {
		t.Error("expected at least 1 heartbeat, got 0")
	}

	t.Logf("Heartbeats sent in 200ms: %d", hb)

	if !s.IsAlive() {
		t.Error("sentinel should still be alive")
	}
}

// TestSentinelSimKillForcefully creates a sentinel, has it send heartbeats,
// then kills it forcefully (simulates crash).
func TestSentinelSimKillForcefully(t *testing.T) {
	srv, _ := newWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := NewSentinelSim(wsURL, "test-node-3", "default")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	s.SetHeartbeatInterval(50 * time.Millisecond)
	s.Start()

	// Let it send a few heartbeats
	time.Sleep(150 * time.Millisecond)

	// Force kill
	s.KillForcefully()

	if s.IsAlive() {
		t.Error("sentinel should NOT be alive after KillForcefully")
	}

	// Verify disconnects counter
	disc := s.Disconnects.Load()
	if disc == 0 {
		t.Error("Disconnects should be > 0 after KillForcefully")
	}

	// Now try to reconnect
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Reconnect failed: %v", err)
	}

	if !s.IsAlive() {
		t.Error("sentinel should be alive after reconnect")
	}
}

// TestSentinelSimMultipleHeartbeats creates a sentinel and measures
// that it sends heartbeats at the correct interval.
func TestSentinelSimMultipleHeartbeats(t *testing.T) {
	srv, _ := newWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := NewSentinelSim(wsURL, "test-node-4", "default")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	s.SetHeartbeatInterval(100 * time.Millisecond)
	s.Start()
	defer s.Stop()

	time.Sleep(350 * time.Millisecond)

	hb := s.HBsSent.Load()
	if hb < 2 {
		t.Errorf("expected at least 2 heartbeats in 350ms (interval 100ms), got %d", hb)
	}

	t.Logf("Heartbeats: %d, Commands: %d", hb, s.CommandsRecv.Load())
}

// TestSentinelSimStats verifies the Stats() method returns correct data.
func TestSentinelSimStats(t *testing.T) {
	srv, _ := newWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := NewSentinelSim(wsURL, "stats-node", "default")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	s.SetHeartbeatInterval(50 * time.Millisecond)
	s.Start()
	defer s.Stop()

	time.Sleep(150 * time.Millisecond)

	stats := s.Stats()
	if stats["node_id"] != "stats-node" {
		t.Errorf("stats node_id = %v", stats["node_id"])
	}
	alive := stats["alive"].(bool)
	if !alive {
		t.Error("stats alive should be true")
	}
	hb := stats["heartbeats"].(int64)
	if hb == 0 {
		t.Error("stats heartbeats should be > 0")
	}
}

// TestSentinelSimSetHeartbeatInterval verifies that the interval can be changed.
func TestSentinelSimSetHeartbeatInterval(t *testing.T) {
	s := NewSentinelSim("ws://localhost:9999", "test-node", "default")
	if s.hbInterval != 10*time.Second {
		t.Errorf("default interval = %v, want 10s", s.hbInterval)
	}
	s.SetHeartbeatInterval(5 * time.Second)
	if s.hbInterval != 5*time.Second {
		t.Errorf("after SetHeartbeat interval = %v, want 5s", s.hbInterval)
	}
}

// TestSentinelSimStopMultipleCalls verifies Stop() is safe to call multiple times.
func TestSentinelSimStopMultipleCalls(t *testing.T) {
	srv, _ := newWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	s := NewSentinelSim(wsURL, "test-stop", "default")
	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	s.Start()
	s.Stop()
	s.Stop() // second call must not panic
	s.Stop() // third call must not panic either

	if s.IsAlive() {
		t.Error("after Stop, sentinel should not be alive")
	}
}

// TestSentinelSimChaosHooks verifies the chaos hook callbacks are invoked.
func TestSentinelSimChaosHooks(t *testing.T) {
	srv, _ := newWSServer(t)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	var beforeCount, afterCount int32

	s := NewSentinelSim(wsURL, "test-hooks", "default")
	s.OnBeforeHeartbeat = func(id string) {
		atomic.AddInt32(&beforeCount, 1)
	}
	s.OnAfterHeartbeat = func(id string, err error) {
		atomic.AddInt32(&afterCount, 1)
	}

	if err := s.Connect(5 * time.Second); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}

	s.SetHeartbeatInterval(50 * time.Millisecond)
	s.Start()
	defer s.Stop()

	time.Sleep(200 * time.Millisecond)

	if atomic.LoadInt32(&beforeCount) == 0 {
		t.Error("OnBeforeHeartbeat was not called")
	}
	if atomic.LoadInt32(&afterCount) == 0 {
		t.Error("OnAfterHeartbeat was not called")
	}
}

// TestNewSentinelSim checks default values.
func TestNewSentinelSim(t *testing.T) {
	s := NewSentinelSim("ws://localhost:9090/ws", "test-node", "test-group")
	if s.NodeID != "test-node" {
		t.Errorf("NodeID = %q", s.NodeID)
	}
	if s.Group != "test-group" {
		t.Errorf("Group = %q", s.Group)
	}
	if s.coreURL != "ws://localhost:9090/ws" {
		t.Errorf("coreURL = %q", s.coreURL)
	}
	if s.hbInterval != 10*time.Second {
		t.Errorf("default hbInterval = %v", s.hbInterval)
	}
	if s.Arch != "amd64" {
		t.Errorf("default Arch = %q", s.Arch)
	}
}
