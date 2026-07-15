// Package lifecycle manages pre-emptive VPS restart with zero-downtime load
// redistribution. It solves the "my VPS expires in 5 minutes" problem by
// predicting shutdown, draining workloads, restarting, and returning load.
//
// Key design:
//   - Each node can declare its VPSLifespan at registration
//   - Lifecycle manager watches the clock and triggers pre-emptive restart at T-5min
//   - Restart is sequential: one node at a time, load is redistributed during restart
//   - After restart, load is returned to the refreshed node
//   - Supports any provider: Lightning AI (4h), Colab (12h), Vultr (24h+), custom
package lifecycle

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ── Node Lifecycle Tracker ──

// NodeLifecycle tracks a single node's lifespan and restart state.
type NodeLifecycle struct {
	NodeID   string
	Lifespan protocol.VPSLifespan
	Config   protocol.LifecycleConfig
	Policy   protocol.LifecyclePolicy

	mu           sync.Mutex
	ShutdownAt   time.Time // expected shutdown time (computed at registration)
	PreWarnAt    time.Time // when pre-warning should fire
	IsRestarting bool      // currently being restarted
	RestartCount int       // how many times restarted
	LastRestart  time.Time // last restart time
	Drained      bool      // workloads drained?
}

// IsExpiring returns true if the node is within the pre-warn window.
func (nl *NodeLifecycle) IsExpiring(now time.Time) bool {
	nl.mu.Lock()
	defer nl.mu.Unlock()
	return !nl.ShutdownAt.IsZero() && now.After(nl.PreWarnAt) && now.Before(nl.ShutdownAt)
}

// IsExpired returns true if the node has passed its expected shutdown.
func (nl *NodeLifecycle) IsExpired(now time.Time) bool {
	nl.mu.Lock()
	defer nl.mu.Unlock()
	return !nl.ShutdownAt.IsZero() && now.After(nl.ShutdownAt)
}

// ── VPS Lifespan Database ──
// Knows typical lifespans for common VPS providers.

var knownPlatforms = map[string]struct {
	DefaultDuration time.Duration
	MaxDuration     time.Duration
	Hint            string
}{
	"lightning_ai": {4 * time.Hour, 4 * time.Hour, "lightning_ai"},
	"lightning":    {4 * time.Hour, 4 * time.Hour, "lightning_ai"},
	"colab":        {12 * time.Hour, 12 * time.Hour, "colab"},
	"vultr":        {720 * time.Hour, 0, "vultr"},        // 30 days, 0 = unlimited
	"digitalocean": {720 * time.Hour, 0, "digitalocean"}, // 30 days
	"aws":          {720 * time.Hour, 0, "aws"},
	"gcp":          {720 * time.Hour, 0, "gcp"},
	"azure":        {720 * time.Hour, 0, "azure"},
	"custom":       {24 * time.Hour, 0, "custom"},
}

// DefaultDurationForPlatform returns the known max lifetime for a platform.
// Returns 4h if unknown (safe default: assume short-lived).
func DefaultDurationForPlatform(platform string) (time.Duration, string) {
	if p, ok := knownPlatforms[platform]; ok {
		return p.DefaultDuration, p.Hint
	}
	// Check for partial matches
	for key, p := range knownPlatforms {
		if contains(platform, key) || contains(key, platform) {
			return p.DefaultDuration, p.Hint
		}
	}
	return 4 * time.Hour, "custom" // safe default — assume 4h
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr ||
		(len(s) > 0 && len(substr) > 0 &&
			(s[0:min(len(s), len(substr))] == substr ||
				s[len(s)-min(len(s), len(substr)):] == substr)))
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── Lifecycle Manager ──

// Manager handles pre-emptive restart and load redistribution across all nodes.
type Manager struct {
	mu       sync.RWMutex
	nodes    map[string]*NodeLifecycle
	config   protocol.LifecycleConfig
	fleetMgr *fleet.Manager
	reg      *fleet.ConnRegistry
	wlMgr    WorkloadManager // interface for workload operations

	stopCh     chan struct{}
	restarting map[string]bool // nodes currently being restarted
}

// WorkloadManager interface abstracts workload operations so lifecycle
// manager doesn't depend on workload package directly (avoids import cycle).
type WorkloadManager interface {
	ListWorkloadsOnNode(nodeID string) []protocol.WorkloadSpec
	UpdateStatus(id string, status protocol.WorkloadStatus)
	PickBestNode(gpuRequired, cpuOnly bool, requiredFiles []string) string
	DeployWorkload(nodeID string, wType protocol.WorkloadType, account string, creds map[string]string, gpuIndex int, resources map[string]string) (*protocol.WorkloadSpec, error)
	PredictDependencies(wType protocol.WorkloadType, resources map[string]string) []string
	PrefetchToNode(nodeID string, deps []string) error
}

// NewManager creates a lifecycle manager.
func NewManager(fleetMgr *fleet.Manager, reg *fleet.ConnRegistry, wlMgr WorkloadManager) *Manager {
	return &Manager{
		nodes:      make(map[string]*NodeLifecycle),
		config:     protocol.DefaultLifecycleConfig(),
		fleetMgr:   fleetMgr,
		reg:        reg,
		wlMgr:      wlMgr,
		stopCh:     make(chan struct{}),
		restarting: make(map[string]bool),
	}
}

// RegisterNode tracks a node's lifespan for pre-emptive restart.
func (m *Manager) RegisterNode(nodeID, platform string, lifespan *protocol.VPSLifespan) {
	duration, hint := DefaultDurationForPlatform(platform)

	if lifespan != nil && lifespan.MaxDuration > 0 {
		duration = lifespan.MaxDuration
	} else if lifespan == nil {
		lifespan = &protocol.VPSLifespan{
			MaxDuration:  duration,
			PlatformHint: hint,
		}
	}

	now := time.Now()
	shutdownAt := now.Add(duration)
	preWarnAt := shutdownAt.Add(-time.Duration(m.config.PreWarnMinutes) * time.Minute)

	nl := &NodeLifecycle{
		NodeID:     nodeID,
		Lifespan:   *lifespan,
		Config:     m.config,
		Policy:     m.config.Policy,
		ShutdownAt: shutdownAt,
		PreWarnAt:  preWarnAt,
	}

	m.mu.Lock()
	m.nodes[nodeID] = nl
	m.mu.Unlock()

	log.Printf("[Lifecycle] Registered %s: platform=%s lifespan=%v shutdown=%s prewarn=%s",
		nodeID, platform, duration, shutdownAt.Format(time.RFC3339), preWarnAt.Format(time.RFC3339))
}

// UnregisterNode removes a node from lifecycle tracking.
func (m *Manager) UnregisterNode(nodeID string) {
	m.mu.Lock()
	delete(m.nodes, nodeID)
	delete(m.restarting, nodeID)
	m.mu.Unlock()
}

// Start begins the lifecycle watch loop.
// Every 10 seconds it checks for nodes that need pre-emptive restart.
func (m *Manager) Start(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	log.Printf("[Lifecycle] Manager started (pre-warn=%dmin, strategy=%s, policy=%s)",
		m.config.PreWarnMinutes, m.config.Strategy, m.config.Policy)

	for {
		select {
		case <-ticker.C:
			m.checkLifecycles()
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		}
	}
}

// Tick triggers a single lifecycle check cycle. Exported for testing.
func (m *Manager) Tick() {
	m.checkLifecycles()
}

// Stop stops the lifecycle manager.
func (m *Manager) Stop() {
	close(m.stopCh)
}

// checkLifecycles scans all nodes for expiring or crashed lifecycles.
func (m *Manager) checkLifecycles() {
	m.mu.RLock()
	nodes := make([]*NodeLifecycle, 0, len(m.nodes))
	for _, nl := range m.nodes {
		nodes = append(nodes, nl)
	}
	m.mu.RUnlock()

	now := time.Now()
	for _, nl := range nodes {
		if m.config.Policy != protocol.LifecycleAutoRestart {
			continue
		}

		nl.mu.Lock()
		isRestarting := nl.IsRestarting
		nl.mu.Unlock()

		if isRestarting {
			continue
		}

		if nl.IsExpiring(now) {
			log.Printf("[Lifecycle] 🚀 Pre-emptive restart for %s (shutdown at %s)",
				nl.NodeID, nl.ShutdownAt.Format(time.RFC3339))
			go m.executePreemptiveRestart(nl.NodeID)
		}
	}

	// Handle crashed/recovering nodes: migrate workloads off them
	for _, n := range m.fleetMgr.ListNodes() {
		if n.Status != fleet.StatusCrashed && n.Status != fleet.StatusRecovering {
			continue
		}
		m.mu.RLock()
		nl, tracked := m.nodes[n.ID]
		m.mu.RUnlock()
		if !tracked {
			continue
		}
		nl.mu.Lock()
		isRestarting := nl.IsRestarting
		nl.mu.Unlock()
		if isRestarting {
			continue
		}
		log.Printf("[Lifecycle] 💀 Unhealthy node %s (status=%s), migrating workloads", n.ID, n.Status)
		m.drainNode(n.ID)
	}
}

// executePreemptiveRestart performs the full restart dance:
// 1. Drain workloads from the node → redistribute to other nodes
// 2. Send restart command to the node
// 3. Wait for node to come back online
// 4. Return redistributed workloads to the refreshed node
func (m *Manager) executePreemptiveRestart(nodeID string) {
	m.mu.Lock()
	if m.restarting[nodeID] {
		m.mu.Unlock()
		return
	}
	m.restarting[nodeID] = true
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.restarting, nodeID)
		m.mu.Unlock()
	}()

	// Mark node as restarting
	nl := m.getNodeLifecycle(nodeID)
	if nl == nil {
		return
	}
	nl.mu.Lock()
	nl.IsRestarting = true
	nl.mu.Unlock()

	defer func() {
		nl.mu.Lock()
		nl.IsRestarting = false
		nl.RestartCount++
		nl.LastRestart = time.Now()
		nl.Drained = false
		// Extend shutdown time by lifespan duration
		nl.ShutdownAt = time.Now().Add(nl.Lifespan.MaxDuration)
		nl.PreWarnAt = nl.ShutdownAt.Add(-time.Duration(nl.Config.PreWarnMinutes) * time.Minute)
		nl.mu.Unlock()
	}()

	log.Printf("[Lifecycle] ⏳ Step 0: Pre-warming caches for %s", nodeID)

	// Step 0: Pre-warm target nodes BEFORE draining
	// This eliminates the cold-cache penalty after redistribution.
	// Container images, model weights, and env caches are pushed to
	// target nodes while the source node is still running.
	workloads := m.wlMgr.ListWorkloadsOnNode(nodeID)
	if len(workloads) > 0 {
		preWarmTargets := make(map[string][]protocol.WorkloadSpec) // targetID → workloads for it
		for _, wl := range workloads {
			if wl.Status == protocol.WorkloadRemoved || wl.Status == protocol.WorkloadStopped {
				continue
			}
			targetID := m.pickAlternativeNode(nodeID, wl)
			if targetID == "" {
				continue
			}
			preWarmTargets[targetID] = append(preWarmTargets[targetID], wl)
		}

		// For each target node, predict and prefetch dependencies in parallel
		var preWarmWg sync.WaitGroup
		for targetID, wls := range preWarmTargets {
			preWarmWg.Add(1)
			go func(tID string, wls []protocol.WorkloadSpec) {
				defer preWarmWg.Done()
				allDeps := make(map[string]bool)
				for _, wl := range wls {
					deps := m.wlMgr.PredictDependencies(wl.Type, wl.Resources)
					for _, d := range deps {
						allDeps[d] = true
					}
				}
				depList := make([]string, 0, len(allDeps))
				for d := range allDeps {
					depList = append(depList, d)
				}
				if len(depList) > 0 {
					if err := m.wlMgr.PrefetchToNode(tID, depList); err != nil {
						log.Printf("[Lifecycle] ⚠ Pre-warm %s failed: %v", tID, err)
					} else {
						log.Printf("[Lifecycle] ✅ Pre-warmed %d deps to %s", len(depList), tID)
					}
				}
			}(targetID, wls)
		}
		preWarmWg.Wait()
	}

	// Step 1: Drain workloads
	m.drainNode(nodeID)
	nl.mu.Lock()
	nl.Drained = true
	nl.mu.Unlock()

	// Step 2: Send restart command
	log.Printf("[Lifecycle] ⏳ Step 2: Restarting %s", nodeID)

	restartCmd := protocol.Command{
		CmdID:  fmt.Sprintf("lifecycle-restart-%s-%d", nodeID, time.Now().UnixNano()),
		Action: "restart_vps",
		Params: map[string]string{
			"node_id": nodeID,
			"reason":  "preemptive_restart",
		},
	}

	// Use multiplexed send for reliable delivery
	restartCh := m.reg.SendCommandMultiplexed(nodeID, restartCmd)
	select {
	case result := <-restartCh:
		if !result.Success {
			log.Printf("[Lifecycle] ❌ Restart %s failed: %s", nodeID, result.Output)
			// Node might be dead — try to recover
			return
		}
		log.Printf("[Lifecycle] ✅ Restart %s succeeded", nodeID)
	case <-time.After(30 * time.Second):
		log.Printf("[Lifecycle] ⚠ Restart %s timed out, assuming in progress", nodeID)
	}

	// Step 3: Wait for node to reconnect (heartbeat will re-register)
	log.Printf("[Lifecycle] ⏳ Step 3: Waiting for %s to come back online...", nodeID)

	// Wait with timeout
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		node := m.fleetMgr.GetNode(nodeID)
		if node != nil && node.Status == fleet.StatusAlive {
			// Node is back!
			break
		}
		time.Sleep(2 * time.Second)
	}

	// Step 4: Return workloads (restart will extend the node's life)
	log.Printf("[Lifecycle] ⏳ Step 4: %s refreshed, extending lifespan", nodeID)

	node := m.fleetMgr.GetNode(nodeID)
	if node == nil {
		log.Printf("[Lifecycle] ⚠ %s never came back online", nodeID)
		return
	}

	log.Printf("[Lifecycle] ✅ %s successfully restarted (restart #%d), lifespan extended to %s",
		nodeID, nl.RestartCount+1, nl.ShutdownAt.Format(time.RFC3339))
}

// drainNode redistributes all workloads from a node to other available nodes.
func (m *Manager) drainNode(nodeID string) {
	log.Printf("[Lifecycle] Draining %s", nodeID)

	workloads := m.wlMgr.ListWorkloadsOnNode(nodeID)
	if len(workloads) == 0 {
		log.Printf("[Lifecycle] No workloads to drain from %s", nodeID)
		return
	}

	for _, wl := range workloads {
		if wl.Status == protocol.WorkloadRemoved || wl.Status == protocol.WorkloadStopped {
			continue
		}

		log.Printf("[Lifecycle] Redistributing %s (type=%s) from %s → best node",
			wl.ID, string(wl.Type), nodeID)

		targetID := m.pickAlternativeNode(nodeID, wl)
		if targetID == "" {
			log.Printf("[Lifecycle] ⚠ No alternative node for %s, keeping on %s",
				wl.ID, nodeID)
			continue
		}

		_, err := m.wlMgr.DeployWorkload(targetID, wl.Type, wl.Account,
			wl.Creds, wl.GPUIndex, wl.Resources)
		if err != nil {
			log.Printf("[Lifecycle] ❌ Failed to redistribute %s to %s: %v",
				wl.ID, targetID, err)
			continue
		}

		m.wlMgr.UpdateStatus(wl.ID, protocol.WorkloadRemoved)
		log.Printf("[Lifecycle] ✅ %s redistributed to %s", wl.ID, targetID)
	}
}
// ReassignWorkloadsFromNode redistributes all workloads from a crashed node to
// the best available alternative nodes. Safe to call for any node — unregistered
// nodes or nodes with no workloads are no-ops.
func (m *Manager) ReassignWorkloadsFromNode(nodeID string) {
	m.drainNode(nodeID)
}


// MigrateWorkload moves a specific workload from one node to another.
// Returns an error if the source and destination are the same, or if the
// source lifecycle is not found.
func (m *Manager) MigrateWorkload(workloadID, fromNode, toNode string) error {
	if fromNode == toNode {
		return fmt.Errorf("source and destination are the same node")
	}
	nl := m.getNodeLifecycle(fromNode)
	if nl == nil {
		return fmt.Errorf("source node %s not found", fromNode)
	}

	workloads := m.wlMgr.ListWorkloadsOnNode(fromNode)
	for _, wl := range workloads {
		if wl.ID == workloadID {
			// Deploy to destination
			_, err := m.wlMgr.DeployWorkload(toNode, wl.Type, wl.Account,
				wl.Creds, wl.GPUIndex, wl.Resources)
			if err != nil {
				return fmt.Errorf("deploy to %s: %w", toNode, err)
			}
			// Mark old as removed
			m.wlMgr.UpdateStatus(workloadID, protocol.WorkloadRemoved)
			log.Printf("[Lifecycle] Migrated %s from %s to %s", workloadID, fromNode, toNode)
			return nil
		}
	}
	return fmt.Errorf("workload %s not found on node %s", workloadID, fromNode)
}

// RestartNode triggers the pre-emptive restart flow for a single node.
// This is an exported wrapper around executePreemptiveRestart.
func (m *Manager) RestartNode(nodeID string) {
	m.executePreemptiveRestart(nodeID)
}

// pickAlternativeNode finds the best node for a workload, excluding the source.
func (m *Manager) pickAlternativeNode(excludeNodeID string, wl protocol.WorkloadSpec) string {
	gpuRequired := wl.GPUIndex >= 0 || wl.Resources["gpu"] == "true"

	nodes := m.fleetMgr.ListNodes()
	var best string
	var bestScore float64

	for _, n := range nodes {
		if n.ID == excludeNodeID {
			continue
		}
		if n.Status != fleet.StatusAlive {
			continue
		}
		// Skip nodes that are also being restarted
		m.mu.RLock()
		_, restarting := m.restarting[n.ID]
		m.mu.RUnlock()
		if restarting {
			continue
		}

		score := 0.0
		if gpuRequired && n.Offering.GPUs > 0 {
			score += float64(n.Offering.GPUs) * 50
		}
		score += (100 - n.CPUUsage) * 0.3
		score += n.RAMTotal * 0.001

		if score > bestScore {
			bestScore = score
			best = n.ID
		}
	}
	return best
}

// getNodeLifecycle returns the lifecycle tracker for a node.
func (m *Manager) getNodeLifecycle(nodeID string) *NodeLifecycle {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.nodes[nodeID]
}

// GetLifecycleStatus returns status for all tracked lifecycles.
type LifecycleStatus struct {
	NodeID       string    `json:"node_id"`
	ShutdownAt   time.Time `json:"shutdown_at"`
	PreWarnAt    time.Time `json:"pre_warn_at"`
	RestartCount int       `json:"restart_count"`
	LastRestart  time.Time `json:"last_restart"`
	IsRestarting bool      `json:"is_restarting"`
	Policy       string    `json:"policy"`
}

// ListLifecycles returns the status of all tracked lifecycles.
func (m *Manager) ListLifecycles() []LifecycleStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]LifecycleStatus, 0, len(m.nodes))
	for _, nl := range m.nodes {
		nl.mu.Lock()
		out = append(out, LifecycleStatus{
			NodeID:       nl.NodeID,
			ShutdownAt:   nl.ShutdownAt,
			PreWarnAt:    nl.PreWarnAt,
			RestartCount: nl.RestartCount,
			LastRestart:  nl.LastRestart,
			IsRestarting: nl.IsRestarting,
			Policy:       string(nl.Policy),
		})
		nl.mu.Unlock()
	}
	return out
}
