// Package consensus implements Raft-based distributed consensus for the OmegaVPS
// control plane. It replaces the fragile primary/secondary health-check approach
// with proper leader election using HashiCorp Raft.
//
// Design:
//   - Each Nexus instance is a Raft node
//   - The Raft FSM (Finite State Machine) wraps cluster membership state
//   - Only the Raft leader runs controllers (reconciler, autoscaler, lifecycle)
//   - Followers forward write operations to the leader over internal HTTP
//   - Leader discovery is automatic — no manual primary/secondary configuration
//
// For a single-computer mesh (all Nexus instances on the same machine), this
// provides crash-safe leader election without the split-brain risk of manual
// primary/promotion logic.
package consensus

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/hashicorp/raft"
)

// ── Configuration ──

// Config defines the parameters for a Raft consensus node.
type Config struct {
	// NodeID is a unique identifier for this Raft node (e.g., "nexus-1").
	NodeID string

	// RaftDir is the directory for Raft's persistent snapshot store.
	// Created automatically if it doesn't exist. Logs are kept in-memory
	// (suitable for single-computer mesh where all instances share the same
	// underlying SQLite database).
	RaftDir string

	// BindAddress is the address this node listens on for Raft consensus traffic.
	// Format: "ip:port" (e.g., "127.0.0.1:10001").
	BindAddress string

	// AdvertiseAddress is the address advertised to other Raft peers.
	// If empty, BindAddress is used.
	AdvertiseAddress string

	// Peers is the list of all Raft node addresses in the cluster.
	// The leader is automatically elected from this set.
	Peers []string

	// SingleNode starts the node alone (first node in a new cluster).
	// Set to true for the first Nexus instance.
	SingleNode bool

	// HeartbeatTimeout controls how often the leader sends heartbeats.
	// Default: 500ms (aggressive for single-machine).
	HeartbeatTimeout time.Duration

	// ElectionTimeout controls how long before a follower starts an election.
	// Default: 500ms.
	ElectionTimeout time.Duration

	// LeaderLeaseTimeout controls how long a lease lasts.
	// Default: 250ms.
	LeaderLeaseTimeout time.Duration
}

// DefaultConfig returns sensible defaults for a single-computer mesh.
func DefaultConfig() Config {
	return Config{
		HeartbeatTimeout:   500 * time.Millisecond,
		ElectionTimeout:    500 * time.Millisecond,
		LeaderLeaseTimeout: 250 * time.Millisecond,
	}
}

// ── Node ──

// Node wraps the HashiCorp Raft instance and provides a simple interface
// for leader election and cluster membership.
type Node struct {
	config Config
	raft   *raft.Raft
	fsm    *MeshFSM

	// Leader change notification
	leaderCh   chan bool
	observerCh chan raft.Observation
	observer   *raft.Observer
}

// MeshFSM implements raft.FSM, storing cluster membership state.
type MeshFSM struct {
	mu      sync.RWMutex
	leader  string
	members []string
	log     [][]byte // recent log entries (for demonstration; real FSM wraps SQLite)
}

// CacheEntry is a sample FSM log entry for testing replication.
type CacheEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ── Construction ──

// New creates and starts a Raft consensus node.
func New(cfg Config) (*Node, error) {
	if cfg.NodeID == "" {
		return nil, fmt.Errorf("consensus: NodeID is required")
	}
	if cfg.BindAddress == "" {
		return nil, fmt.Errorf("consensus: BindAddress is required")
	}

	// Apply defaults
	if cfg.HeartbeatTimeout == 0 {
		cfg.HeartbeatTimeout = 500 * time.Millisecond
	}
	if cfg.ElectionTimeout == 0 {
		cfg.ElectionTimeout = 500 * time.Millisecond
	}
	if cfg.LeaderLeaseTimeout == 0 {
		cfg.LeaderLeaseTimeout = 250 * time.Millisecond
	}
	if cfg.RaftDir == "" {
		cfg.RaftDir = fmt.Sprintf("./raft_%s", cfg.NodeID)
	}
	if cfg.AdvertiseAddress == "" {
		cfg.AdvertiseAddress = cfg.BindAddress
	}

	// Create directories
	if err := os.MkdirAll(cfg.RaftDir, 0755); err != nil {
		return nil, fmt.Errorf("consensus: mkdir %s: %w", cfg.RaftDir, err)
	}

	n := &Node{
		config:   cfg,
		fsm:      &MeshFSM{},
		leaderCh: make(chan bool, 1),
	}

	// In-memory log and stable stores (fast, suitable for co-located processes)
	logStore := raft.NewInmemStore()
	stableStore := raft.NewInmemStore()

	// File-backed snapshot store
	snapStore, err := raft.NewFileSnapshotStore(cfg.RaftDir, 2, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("consensus: snapshot store: %w", err)
	}

	// TCP transport for Raft communication
	bindAddr, err := net.ResolveTCPAddr("tcp", cfg.BindAddress)
	if err != nil {
		return nil, fmt.Errorf("consensus: resolve %s: %w", cfg.BindAddress, err)
	}

	transport, err := raft.NewTCPTransport(cfg.BindAddress, bindAddr, 3, 10*time.Second, os.Stderr)
	if err != nil {
		return nil, fmt.Errorf("consensus: transport: %w", err)
	}

	// Raft configuration
	raftCfg := raft.DefaultConfig()
	raftCfg.LocalID = raft.ServerID(cfg.NodeID)
	raftCfg.HeartbeatTimeout = cfg.HeartbeatTimeout
	raftCfg.ElectionTimeout = cfg.ElectionTimeout
	raftCfg.LeaderLeaseTimeout = cfg.LeaderLeaseTimeout

	// Create Raft instance
	raftNode, err := raft.NewRaft(raftCfg, n.fsm, logStore, stableStore, snapStore, transport)
	if err != nil {
		return nil, fmt.Errorf("consensus: new raft: %w", err)
	}
	n.raft = raftNode

	if cfg.SingleNode {
		// Bootstrap the cluster with just this node
		bootCfg := raft.Configuration{
			Servers: []raft.Server{
				{
					ID:      raft.ServerID(cfg.NodeID),
					Address: raft.ServerAddress(cfg.AdvertiseAddress),
				},
			},
		}
		future := raftNode.BootstrapCluster(bootCfg)
		if err := future.Error(); err != nil {
			slog.Info("[Consensus] Bootstrap result: (OK if already bootstrapped)", "err", err)
		}
		slog.Info("[Consensus] Node bootstrapped as single node at", "id", cfg.NodeID, "arg", cfg.AdvertiseAddress)
	} else if len(cfg.Peers) > 0 {
		// Join existing cluster — every node adds itself as a voter
		for _, peer := range cfg.Peers {
			if peer == cfg.AdvertiseAddress {
				continue
			}
			slog.Info("[Consensus] Attempting to add self () via peer", "arg", cfg.AdvertiseAddress, "arg", peer)

			// Try to add this node as a voter. This is a non-voter first,
			// then promoted. The leader will respond.
			// Since we're joining, we need to reach the leader via one of the peers.
			// We use AddVoter to add ourselves to the cluster.
			future := raftNode.AddVoter(
				raft.ServerID(cfg.NodeID),
				raft.ServerAddress(cfg.AdvertiseAddress),
				0, // prevIndex: 0 = try until committed
				5*time.Second,
			)
			if err := future.Error(); err != nil {
				slog.Info("[Consensus] AddVoter via: (will retry)", "arg", peer, "err", err)
				continue
			}
			slog.Info("[Consensus] Successfully added self as voter via", "arg", peer)
			break
		}
	}

	// Set up observer for leadership changes
	n.observerCh = make(chan raft.Observation, 1)
	n.observer = raft.NewObserver(n.observerCh, false, func(o *raft.Observation) bool {
		_, ok := o.Data.(raft.LeaderObservation)
		return ok
	})
	n.raft.RegisterObserver(n.observer)

	// Start leader change monitoring
	go n.monitorLeader()

	slog.Info("[Consensus] Node listening on (single=, peers=)", "id", cfg.NodeID, "arg", cfg.BindAddress, "node", cfg.SingleNode, "count", len(cfg.Peers))
	return n, nil
}

// ── Accessors ──

// IsLeader returns true if this node is the current Raft leader.
func (n *Node) IsLeader() bool {
	return n.raft.State() == raft.Leader
}

// LeaderID returns the server ID of the current leader, or empty string.
func (n *Node) LeaderID() string {
	leader := n.raft.Leader()
	if leader == "" {
		return ""
	}
	return string(leader)
}

// LeaderCh returns a channel that receives true on becoming leader, false on stepping down.
func (n *Node) LeaderCh() <-chan bool {
	return n.leaderCh
}

// Raft exposes the underlying Raft instance for advanced operations.
func (n *Node) Raft() *raft.Raft {
	return n.raft
}

// Close shuts down the Raft node.
func (n *Node) Close() error {
	future := n.raft.Shutdown()
	return future.Error()
}

// ── Leadership Monitoring ──

func (n *Node) monitorLeader() {
	for obs := range n.observerCh {
		switch obs.Data.(type) {
		case raft.LeaderObservation:
			isLeader := n.raft.State() == raft.Leader
			n.fsm.mu.Lock()
			if isLeader {
				n.fsm.leader = n.config.NodeID
				slog.Info("[Consensus] 🏆 Node is now LEADER", "id", n.config.NodeID)
			} else {
				leaderAddr := n.raft.Leader()
				n.fsm.leader = string(leaderAddr)
				slog.Info("[Consensus] Node is now FOLLOWER (leader=)", "id", n.config.NodeID, "arg", string(leaderAddr))
			}
			n.fsm.mu.Unlock()

			// Notify (non-blocking)
			select {
			case n.leaderCh <- isLeader:
			default:
			}
		}
	}
}

// ── Status ──

// Status returns a snapshot of the consensus state.
func (n *Node) Status() map[string]interface{} {
	state := n.raft.State()
	stats := n.raft.Stats()
	leaderAddr := n.raft.Leader()

	return map[string]interface{}{
		"node_id":       n.config.NodeID,
		"state":         state.String(),
		"is_leader":     state == raft.Leader,
		"leader_addr":   string(leaderAddr),
		"applied_index": stats["applied_index"],
		"commit_index":  stats["commit_index"],
		"last_contact":  stats["last_contact"],
		"num_peers":     stats["num_peers"],
		"protocol_max":  raft.ProtocolVersionMax,
		"term":          stats["term"],
	}
}

// ── MeshFSM ──

// Apply applies a log entry to the FSM.
func (f *MeshFSM) Apply(log *raft.Log) interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, log.Data)
	return nil
}

// Snapshot returns a point-in-time snapshot of the FSM.
func (f *MeshFSM) Snapshot() (raft.FSMSnapshot, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return &meshSnapshot{
		Leader:  f.leader,
		Members: f.members,
		Data:    f.log,
	}, nil
}

// Restore restores the FSM from a snapshot.
func (f *MeshFSM) Restore(rc io.ReadCloser) error {
	defer rc.Close()
	var snap meshSnapshot
	if err := json.NewDecoder(rc).Decode(&snap); err != nil {
		return err
	}
	f.mu.Lock()
	f.leader = snap.Leader
	f.members = snap.Members
	f.log = snap.Data
	f.mu.Unlock()
	return nil
}

// meshSnapshot implements raft.FSMSnapshot.
type meshSnapshot struct {
	Leader  string   `json:"leader"`
	Members []string `json:"members"`
	Data    [][]byte `json:"data"`
}

func (s *meshSnapshot) Persist(sink raft.SnapshotSink) error {
	err := func() error {
		if err := json.NewEncoder(sink).Encode(s); err != nil {
			return err
		}
		return sink.Close()
	}()
	if err != nil {
		sink.Cancel()
		return err
	}
	return nil
}

func (s *meshSnapshot) Release() {}
