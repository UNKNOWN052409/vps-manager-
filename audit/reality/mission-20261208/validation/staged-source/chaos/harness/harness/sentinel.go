// Package harness simulates virtual sentinel nodes to test the Core under load
// and chaos conditions. It's the OmegaVPS equivalent of Chaos Monkey.
//
// Usage:
//
//	go run . --core ws://localhost:9090 --nodes 100 --rate 10s --chaos 0.1
package harness

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// SentinelSim represents a simulated node that acts like a real Sentry agent.
type SentinelSim struct {
	NodeID     string
	Group      string
	Platform   string
	Distro     string
	Arch       string
	conn       *websocket.Conn
	mu         sync.Mutex
	writeMu    sync.Mutex // guards all websocket writes (concurrent writes are forbidden)
	alive      atomic.Bool
	hbInterval time.Duration
	stopCh     chan struct{}
	stopOnce   sync.Once // prevents double-close of stopCh
	coreURL    string

	// Metrics
	HBsSent      atomic.Int64
	CommandsRecv atomic.Int64
	TotalLatency atomic.Int64 // sum of latencies in ns
	Disconnects  atomic.Int64

	// Chaos hooks
	OnBeforeHeartbeat func(id string)
	OnAfterHeartbeat  func(id string, err error)
}

// NewSentinelSim creates a virtual sentinel that connects to the Core.
func NewSentinelSim(coreURL, nodeID, group string) *SentinelSim {
	return &SentinelSim{
		NodeID:     nodeID,
		Group:      group,
		Platform:   fmt.Sprintf("linux-%d", 1+rand.Intn(5)),
		Distro:     []string{"ubuntu-24.04", "debian-12", "arch-latest", "alpine-3.20", "fedora-40"}[rand.Intn(5)],
		Arch:       "amd64",
		coreURL:    coreURL,
		hbInterval: 10 * time.Second,
		stopCh:     make(chan struct{}),
	}
}

// Connect establishes the WebSocket connection to the Core.
// Blocks until connected or timeout.
func (s *SentinelSim) Connect(timeout time.Duration) error {
	dialer := websocket.Dialer{
		HandshakeTimeout: timeout,
	}
	conn, _, err := dialer.Dial(s.coreURL, nil)
	if err != nil {
		return fmt.Errorf("dial %s: %w", s.coreURL, err)
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	s.alive.Store(true)
	return nil
}

// Start begins the heartbeat loop and read loop.
// Blocks until both goroutines are running.
func (s *SentinelSim) Start() {
	go s.heartbeatLoop()
	go s.readLoop()
}

// Stop gracefully disconnects by sending a shutdown notice.
// Safe to call multiple times (uses sync.Once for stopCh).
func (s *SentinelSim) Stop() {
	s.alive.Store(false)
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()

	if conn != nil {
		// Send graceful shutdown
		shutdown := protocol.Envelope{
			Type: protocol.TypeShutdown,
			Data: []byte(fmt.Sprintf(`{"node_id":"%s"}`, s.NodeID)),
		}
		data, _ := json.Marshal(shutdown)
		s.writeMu.Lock()
		conn.WriteMessage(websocket.TextMessage, data)
		conn.Close()
		s.writeMu.Unlock()

		s.mu.Lock()
		s.conn = nil
		s.mu.Unlock()
	}
}

// KillForcefully kills the connection without sending shutdown (simulates crash).
// Does NOT close stopCh — the heartbeat goroutines will exit via IsAlive() check.
func (s *SentinelSim) KillForcefully() {
	s.alive.Store(false)
	s.Disconnects.Add(1)
	s.mu.Lock()
	if s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
	s.mu.Unlock()
}

// SetHeartbeatInterval changes the heartbeat frequency.
func (s *SentinelSim) SetHeartbeatInterval(d time.Duration) {
	s.hbInterval = d
}

// IsAlive returns true if the sentinel is still connected.
func (s *SentinelSim) IsAlive() bool {
	return s.alive.Load()
}

// Stats returns the sentinel's performance stats.
func (s *SentinelSim) Stats() map[string]interface{} {
	hb := s.HBsSent.Load()
	lat := s.TotalLatency.Load()
	return map[string]interface{}{
		"node_id":     s.NodeID,
		"alive":       s.IsAlive(),
		"heartbeats":  hb,
		"avg_latency": fmt.Sprintf("%.2fms", float64(lat)/float64(max(hb, 1))/1e6),
		"commands":    s.CommandsRecv.Load(),
	}
}

func (s *SentinelSim) heartbeatLoop() {
	ticker := time.NewTicker(s.hbInterval)
	defer ticker.Stop()

	// Initial heartbeat on connect
	s.sendHeartbeat()

	for {
		select {
		case <-ticker.C:
			if !s.IsAlive() {
				return
			}
			s.sendHeartbeat()
		case <-s.stopCh:
			return
		}
	}
}

func (s *SentinelSim) sendHeartbeat() {
	if s.OnBeforeHeartbeat != nil {
		s.OnBeforeHeartbeat(s.NodeID)
	}

	start := time.Now()

	generation := rand.Intn(100)
	hb := protocol.Heartbeat{
		NodeID:    s.NodeID,
		NodeGroup: s.Group,
		Platform:  s.Platform,
		Distro:    s.Distro,
		Arch:      s.Arch,
		CPU:       float64(rand.Intn(100)),
		RAM:       float64(rand.Intn(64 * 1024)),
		RAMTotal:  float64(64 * 1024),
		Disk:      uint64(rand.Intn(500 * 1024 * 1024)),
		DiskTotal: uint64(500 * 1024 * 1024),
		NetSent:   uint64(rand.Intn(1_000_000_000)),
		NetRecv:   uint64(rand.Intn(1_000_000_000)),
		Load1:     float64(rand.Intn(100)) / 10.0,
		Load5:     float64(rand.Intn(80)) / 10.0,
		Uptime:    uint64(generation * 60),
	}

	env := protocol.MarshalHeartbeat(hb)
	data, _ := json.Marshal(env)

	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()

	if conn == nil {
		return
	}

	s.writeMu.Lock()
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err := conn.WriteMessage(websocket.TextMessage, data)
	s.writeMu.Unlock()

	latency := time.Since(start)
	s.HBsSent.Add(1)
	s.TotalLatency.Add(latency.Nanoseconds())

	if s.OnAfterHeartbeat != nil {
		s.OnAfterHeartbeat(s.NodeID, err)
	}

	if err != nil {
		slog.Error("Heartbeat error", "node", s.NodeID, "error", err)
		s.alive.Store(false)
	}
}

func (s *SentinelSim) readLoop() {
	for {
		s.mu.Lock()
		conn := s.conn
		s.mu.Unlock()
		if conn == nil {
			return
		}

		_, msg, err := conn.ReadMessage()
		if err != nil {
			if s.IsAlive() {
				slog.Error("Read error", "node", s.NodeID, "error", err)
				s.alive.Store(false)
			}
			return
		}

		var env protocol.Envelope
		if err := json.Unmarshal(msg, &env); err != nil {
			continue
		}

		switch env.Type {
		case protocol.TypeCommand:
			s.CommandsRecv.Add(1)
			// Parse and run command
			var cmd protocol.Command
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				continue
			}
			// Send result back (simulated execution)
			result := protocol.CommandResult{
				Success: true,
				Output:  fmt.Sprintf("[sim] %s executed on %s", cmd.Action, s.NodeID),
				CmdID:   cmd.CmdID,
			}
			respEnv := protocol.MarshalResult(result)
			respData, _ := json.Marshal(respEnv)
			s.writeMu.Lock()
			conn.WriteMessage(websocket.TextMessage, respData)
			s.writeMu.Unlock()

		case "error":
			slog.Error("Core error", "node", s.NodeID, "data", string(env.Data))
		}
	}
}
