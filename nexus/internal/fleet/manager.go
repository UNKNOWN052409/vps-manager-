package fleet

import (
	"database/sql"
	"fmt"
	"log"
	"math/rand"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/omega-vps/nexus/internal/optimizer"
	"github.com/omega-vps/protocol"
)

type NodeStatus string

const (
	StatusAlive        NodeStatus = "ALIVE"
	StatusRecovering   NodeStatus = "RECOVERING"
	StatusCrashed      NodeStatus = "CRASHED"
	StatusUserShutdown NodeStatus = "USER_SHUTDOWN"
	StatusUnknown      NodeStatus = "UNKNOWN"
	StatusOverloaded   NodeStatus = "OVERLOADED"
	StatusQuarantined  NodeStatus = "QUARANTINED"
)

// ── Circuit Breaker ──
// Prevents zombie loop: if a node crashes and gets revived N times in a window,
// the circuit opens and no further revive attempts are made automatically.
// The node enters "quarantine" and requires manual intervention or a cooldown.

// CircuitState represents the breaker state for a node.
type CircuitState int

const (
	CircuitClosed   CircuitState = iota // normal — revives allowed
	CircuitOpen                         // too many crashes — revives blocked
	CircuitHalfOpen                     // cooldown expired — one revive allowed as probe
)

// breakerEntry tracks crash history per node.
type breakerEntry struct {
	state       CircuitState
	crashes     []time.Time // timestamps of recent crash events
	consecutive int         // consecutive crash-revive cycles
	lastCrash   time.Time
	lastRevive  time.Time
	openedAt    time.Time // when circuit was opened
}

const (
	maxCrashWindow      = 3                // crashes within window → open
	crashWindowDuration = 30 * time.Minute // sliding window
	circuitCooldown     = 60 * time.Minute // how long circuit stays open before half-open
	halfOpenMaxRetry    = 1                // one revive attempt in half-open state
)

var _ = breakerThreshold
var _ = (*Manager).persistNode

// breakerThreshold returns whether the crash count exceeds the configured threshold.
func breakerThreshold(crashes []time.Time, window time.Duration, now time.Time) bool {
	cutoff := now.Add(-window)
	count := 0
	for _, t := range crashes {
		if t.After(cutoff) {
			count++
		}
	}
	return count >= maxCrashWindow
}

type Node struct {
	ID         string
	Group      string
	Platform   string // "linux", "windows"
	Distro     string // "ubuntu 22.04"
	Arch       string // "amd64"
	Status     NodeStatus
	CPUUsage   float64
	RAMUsage   float64
	RAMTotal   float64
	DiskFree   uint64
	DiskTotal  uint64
	NetSent    uint64 // bytes since last heartbeat (delta)
	NetRecv    uint64
	Load1      float64
	Load5      float64
	Uptime     uint64
	LastSeen   time.Time
	LastUpdate time.Time
	Offering   Offering // what this node contributes to the mesh Reservoir

	// Security & Storage
	QuarantinedAt    *time.Time `json:"quarantined_at,omitempty"` // when quarantined
	QuarantineReason string     `json:"quarantine_reason,omitempty"`
	IntegrityScore   float64    `json:"integrity_score"`        // 0-100, lower = more suspicious
	SyncTargets      []string   `json:"sync_targets,omitempty"` // nodes this node syncs files with

	// IP address (extracted from WebSocket connection)
	IP string `json:"ip,omitempty"`

	// ConfirmedDisconnectAt records when a disconnect was confirmed.
	ConfirmedDisconnectAt time.Time `json:"confirmed_disconnect_at,omitempty"`

	mu sync.RWMutex
}

// TrafficSummary holds per-node traffic deltas.
type TrafficSummary struct {
	NodeID    string
	NetSent   uint64
	NetRecv   uint64
	SentRate  float64 // bytes/sec (over last interval)
	RecvRate  float64
	Timestamp time.Time
}

type OverloadRule struct {
	CPUThreshold float64 // >80%
	RAMThreshold float64 // >85%
	NetThreshold uint64  // >100MB delta per heartbeat
	Cooldown     time.Duration
}

var DefaultOverloadRule = OverloadRule{
	CPUThreshold: 80.0,
	RAMThreshold: 85.0,
	NetThreshold: 100 * 1024 * 1024, // 100 MB delta
	Cooldown:     5 * time.Minute,
}

// ── Desired State (K8s-style ReplicaSet) ──

// GroupState holds the desired and actual state for a group of VPS nodes.
type GroupState struct {
	Group           string    `json:"group"`
	DesiredReplicas int       `json:"desired_replicas"`
	MinReplicas     int       `json:"min_replicas"`     // minimum for autoscaler
	MaxReplicas     int       `json:"max_replicas"`     // maximum for autoscaler
	Autoscale       bool      `json:"autoscale"`        // enable autoscaler
	TargetCPU       float64   `json:"target_cpu"`       // autoscale target CPU %
	TargetRAM       float64   `json:"target_ram"`       // autoscale target RAM %
	RolloutVersion  string    `json:"rollout_version"`  // current rollout version
	RolloutStatus   string    `json:"rollout_status"`   // "", "in_progress", "completed", "failed"
	RolloutBatch    int       `json:"rollout_batch"`    // batch size for rolling update
	ServiceTemplate string    `json:"service_template"` // JSON-encoded service spec
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// ServiceTemplate defines services on a VPS (analogous to container spec in K8s).
type ServiceTemplate struct {
	Name    string            `json:"name"`
	Port    int               `json:"port"`
	Env     map[string]string `json:"env,omitempty"`
	Command string            `json:"command,omitempty"`
}

// FleetSpec is the top-level declarative YAML/JSON spec.
type FleetSpec struct {
	APIVersion string `json:"apiVersion" yaml:"apiVersion"`
	Kind       string `json:"kind" yaml:"kind"`
	Metadata   struct {
		Name   string            `json:"name" yaml:"name"`
		Labels map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	} `json:"metadata" yaml:"metadata"`
	Spec FleetSpecSpec `json:"spec" yaml:"spec"`
}

type FleetSpecSpec struct {
	Replicas   int               `json:"replicas" yaml:"replicas"`
	Group      string            `json:"group" yaml:"group"`
	Provider   string            `json:"provider,omitempty" yaml:"provider,omitempty"`
	Region     string            `json:"region,omitempty" yaml:"region,omitempty"`
	Plan       string            `json:"plan,omitempty" yaml:"plan,omitempty"`
	Services   []ServiceTemplate `json:"services" yaml:"services"`
	Env        map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	AutoRevive bool              `json:"autoRevive" yaml:"autoRevive"`
	Autoscale  *struct {
		MinReplicas int     `json:"minReplicas" yaml:"minReplicas"`
		MaxReplicas int     `json:"maxReplicas" yaml:"maxReplicas"`
		TargetCPU   float64 `json:"targetCPU" yaml:"targetCPU"`
		TargetRAM   float64 `json:"targetRAM" yaml:"targetRAM"`
	} `json:"autoscale,omitempty" yaml:"autoscale,omitempty"`
	RollingUpdate *struct {
		BatchSize   int `json:"batchSize" yaml:"batchSize"`
		MinReadySec int `json:"minReadySec" yaml:"minReadySec"`
	} `json:"rollingUpdate,omitempty" yaml:"rollingUpdate,omitempty"`
}

type Manager struct {
	db                 *sql.DB
	writeMu            sync.Mutex
	nodesMu            sync.RWMutex
	nodes              map[string]*Node
	stopCh             chan struct{}
	groupsMu           sync.RWMutex
	groups             map[string]map[string]bool // groupName → set of nodeIDs
	traffic            []TrafficSummary
	trafficMu          sync.RWMutex
	overloadRule       OverloadRule
	trafficIdx         int
	stateMu            sync.RWMutex
	groupStates        map[string]*GroupState // groupName → desired state
	metricsLog         []MetricsSample
	metricsMu          sync.RWMutex
	metricsIdx         int
	groupsDirty        bool            // whether groups index needs rebuild
	persistCh          chan persistJob // buffered channel for throttled persistence
	closePersistChOnce sync.Once
	restartGracePeriod time.Duration // cells stale this long after restart are NOT marked crashed
	serverStartedAt    time.Time     // wall clock; cells with LastSeen before this get restart grace

	// Server-side connectivity awareness: records when WE lost connectivity
	// to prevent falsely marking cells as crashed during our own downtime.
	serverConnectivityMu   sync.RWMutex
	serverDisconnectedAt   time.Time // when server detected its own connectivity loss
	serverDisconnectReason string    // "wss_reconnect", "network_down", etc.

	onNodeJoin  []func(nodeID string) // callbacks when a node joins
	onNodeLeave []func(nodeID string) // callbacks when a node leaves

	// Circuit breakers per node — prevents zombie revive loops
	breakersMu sync.RWMutex
	breakers   map[string]*breakerEntry
}

// persistJob describes a single node persistence request.
type persistJob struct {
	id, group, platform, distro, arch, status string
	cpu, ram, ramTotal                        float64
	diskFree, diskTotal                       uint64
	netSent, netRecv                          uint64
	load1, load5                              float64
	uptime                                    uint64
	now                                       time.Time
}

// ── Reservoir (Resource Pool) ──
// The Reservoir tracks what every node contributes to the mesh.
// It's the aggregate ledger of all Offerings.

// OfferingType describes what resource a node primarily contributes.
type OfferingType string

const (
	OfferingFull      OfferingType = "full"      // CPU + RAM + optionally GPU + BW
	OfferingCPU       OfferingType = "cpu"       // compute only
	OfferingGPU       OfferingType = "gpu"       // GPU only
	OfferingBandwidth OfferingType = "bandwidth" // bandwidth only
	OfferingStorage   OfferingType = "storage"   // storage only
)

// Offering represents what a single node contributes to the mesh.
type Offering struct {
	Type     OfferingType `json:"type"`
	CPUCores int          `json:"cpu_cores,omitempty"`
	CPUGHz   float64      `json:"cpu_ghz,omitempty"`
	RAMGB    float64      `json:"ram_gb,omitempty"`
	GPUs     int          `json:"gpus,omitempty"`
	GPUModel string       `json:"gpu_model,omitempty"`
	VRAMGB   float64      `json:"vram_gb,omitempty"`
	DiskGB   uint64       `json:"disk_gb,omitempty"`
	BWGB     uint64       `json:"bw_gb,omitempty"`
}

// Reservoir is a live snapshot of the entire mesh's combined resources.
type Reservoir struct {
	TotalCPUCores float64  `json:"total_cpu_cores"`
	TotalRAMGB    float64  `json:"total_ram_gb"`
	TotalDiskGB   uint64   `json:"total_disk_gb"`
	TotalGPUs     int      `json:"total_gpus"`
	GPUModels     []string `json:"gpu_models,omitempty"`
	TotalBWGB     uint64   `json:"total_bw_gb"`
	FullNodes     int      `json:"full_nodes"`
	CPUNodes      int      `json:"cpu_nodes"`
	GPUNodes      int      `json:"gpu_nodes"`
	BWNodes       int      `json:"bw_nodes"`
	StorageNodes  int      `json:"storage_nodes"`
	TotalNodes    int      `json:"total_nodes"`
	AliveNodes    int      `json:"alive_nodes"`
	CrashedNodes  int      `json:"crashed_nodes"`
}

// MetricsSample stores a point-in-time metric summary for a group.
type MetricsSample struct {
	Group      string    `json:"group"`
	AvgCPU     float64   `json:"avg_cpu"`
	AvgRAM     float64   `json:"avg_ram"`
	AliveCount int       `json:"alive_count"`
	Timestamp  time.Time `json:"timestamp"`
}

func NewManager(dbPath string) (*Manager, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("[Fleet] open DB: %w", err)
	}

	// Schema v2 with groups + traffic + platform
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS nodes (
			id          TEXT PRIMARY KEY,
			node_group  TEXT DEFAULT 'default',
			status      TEXT NOT NULL DEFAULT 'UNKNOWN',
			platform    TEXT DEFAULT '',
			distro      TEXT DEFAULT '',
			arch        TEXT DEFAULT '',
			cpu_usage   REAL DEFAULT 0,
			ram_usage   REAL DEFAULT 0,
			ram_total   REAL DEFAULT 0,
			disk_free   INTEGER DEFAULT 0,
			disk_total  INTEGER DEFAULT 0,
			net_sent    INTEGER DEFAULT 0,
			net_recv    INTEGER DEFAULT 0,
			load_1      REAL DEFAULT 0,
			load_5      REAL DEFAULT 0,
			uptime      INTEGER DEFAULT 0,
			last_seen   TIMESTAMP,
			last_update TIMESTAMP,
			created_at  TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		return nil, fmt.Errorf("[Fleet] schema init: %w", err)
	}
	// Enable WAL mode + busy timeout to prevent SQLITE_BUSY under concurrent fleet access.
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		log.Printf("[Fleet] WAL mode not available: %v", err)
	}
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		log.Printf("[Fleet] busy_timeout not set: %v", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_nodes_group ON nodes(node_group)`); err != nil {
		log.Printf("[Fleet] Index warn: %v", err)
	}

	m := &Manager{
		db:                 db,
		nodes:              make(map[string]*Node),
		groups:             make(map[string]map[string]bool),
		stopCh:             make(chan struct{}),
		groupStates:        make(map[string]*GroupState),
		metricsLog:         make([]MetricsSample, 0, 500),
		overloadRule:       DefaultOverloadRule,
		traffic:            make([]TrafficSummary, 0, 1000),
		persistCh:          make(chan persistJob, 5000),
		restartGracePeriod: 5 * time.Minute,
		serverStartedAt:    time.Now(),
		breakers:           make(map[string]*breakerEntry),
	}

	// Start persist worker and group rebuild loop
	go m.persistWorker()
	go m.groupRebuildLoop()

	// Schema v3: desired state (K8s-style ReplicaSet)
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS desired_state (
			group_name      TEXT PRIMARY KEY,
			desired_replicas INTEGER DEFAULT 0,
			min_replicas    INTEGER DEFAULT 1,
			max_replicas    INTEGER DEFAULT 100,
			autoscale       INTEGER DEFAULT 0,
			target_cpu      REAL DEFAULT 80.0,
			target_ram      REAL DEFAULT 85.0,
			rollout_version TEXT DEFAULT '',
			rollout_status  TEXT DEFAULT '',
			rollout_batch   INTEGER DEFAULT 2,
			service_template TEXT DEFAULT '[]',
			created_at      TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at      TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		log.Printf("[Fleet] Desired state schema: %v", err)
	}

	// Schema v3: metrics history for autoscaler
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS metrics_history (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			group_name  TEXT NOT NULL,
			avg_cpu     REAL DEFAULT 0,
			avg_ram     REAL DEFAULT 0,
			alive_count INTEGER DEFAULT 0,
			timestamp   TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		log.Printf("[Fleet] Metrics schema: %v", err)
	}

	m.loadState()
	m.loadDesiredState()
	m.rebuildGroups()
	return m, nil
}

func (m *Manager) Stop() {
	close(m.stopCh)
	m.closePersistChOnce.Do(func() {
		close(m.persistCh)
	})
	m.db.Close()
}

// RegisterOnNodeJoin adds a callback fired when a node first appears.
func (m *Manager) RegisterOnNodeJoin(fn func(nodeID string)) {
	m.nodesMu.Lock()
	defer m.nodesMu.Unlock()
	m.onNodeJoin = append(m.onNodeJoin, fn)
}

// RegisterOnNodeLeave adds a callback fired when a node is removed.
func (m *Manager) RegisterOnNodeLeave(fn func(nodeID string)) {
	m.nodesMu.Lock()
	defer m.nodesMu.Unlock()
	m.onNodeLeave = append(m.onNodeLeave, fn)
}

// RemoveNode forcefully removes a node from the mesh and fires leave callbacks.
func (m *Manager) RemoveNode(id string) {
	m.nodesMu.Lock()
	_, exists := m.nodes[id]
	if exists {
		delete(m.nodes, id)
	}
	callbacks := make([]func(string), len(m.onNodeLeave))
	copy(callbacks, m.onNodeLeave)
	m.nodesMu.Unlock()

	if exists {
		// Rebuild groups index when a node leaves
		m.markGroupsDirty()
		for _, fn := range callbacks {
			fn(id)
		}
	}
}

// HandleDisconnect marks a node as RECOVERING instead of removing it entirely.
// This prevents the "bar bar crash" problem where every WSS blip immediately
// deletes the node. The node entry stays in the fleet manager with status
// RECOVERING, and MonitorNodes handles the eventual RECOVERING→CRASHED
// transition with proper timeouts. When the cell reconnects, UpdateHeartbeat
// finds the existing entry and restores it to ALIVE.
func (m *Manager) HandleDisconnect(id string) {
	m.nodesMu.Lock()
	node, exists := m.nodes[id]
	m.nodesMu.Unlock()
	if !exists {
		return
	}
	node.mu.Lock()
	if node.Status == StatusAlive || node.Status == StatusOverloaded {
		node.Status = StatusRecovering
		node.ConfirmedDisconnectAt = time.Now()
		log.Printf("[Fleet] Node %s disconnected → RECOVERING (entry preserved for reconnection)", id)
	}
	node.mu.Unlock()
	go m.updateNodeStatus(id, string(StatusRecovering))
}

// ── Heartbeat (extended with traffic, groups, platform) ──

func (m *Manager) UpdateHeartbeat(id, group, platform, distro, arch string,
	cpu, ram, ramTotal float64, diskFree, diskTotal uint64,
	netSent, netRecv uint64, load1, load5 float64, uptime uint64, ip string) {

	now := time.Now()

	m.nodesMu.Lock()
	node, exists := m.nodes[id]
	isNew := !exists
	prevGroup := ""
	if !exists {
		node = &Node{ID: id}
		m.nodes[id] = node
		log.Printf("[Fleet] New node: %s (group=%s, os=%s/%s)", id, group, platform, arch)
	} else {
		prevGroup = node.Group
	}
	// Copy join callbacks before releasing lock
	joinFns := make([]func(string), len(m.onNodeJoin))
	copy(joinFns, m.onNodeJoin)
	prevNetSent := node.NetSent
	prevNetRecv := node.NetRecv
	m.nodesMu.Unlock()

	// Fire join callbacks outside the lock
	if isNew {
		for _, fn := range joinFns {
			fn(id)
		}
	}

	node.mu.Lock()
	// Detect overload
	oldStatus := node.Status
	node.LastSeen = now
	node.ConfirmedDisconnectAt = time.Time{} // clear confirmed disconnect
	node.Status = StatusAlive
	node.Group = group
	node.Platform = platform
	node.Distro = distro
	node.Arch = arch
	node.CPUUsage = cpu
	node.RAMUsage = ram
	node.RAMTotal = ramTotal
	node.DiskFree = diskFree
	node.DiskTotal = diskTotal
	node.NetSent = netSent
	node.NetRecv = netRecv
	node.Load1 = load1
	node.Load5 = load5
	node.Uptime = uptime
	node.LastUpdate = now

	// Store IP from connection (inside mutex to prevent data race)
	node.IP = ip

	// Overload detection — check ramTotal BEFORE division to avoid +Inf
	if cpu > m.overloadRule.CPUThreshold &&
		ramTotal > 0 &&
		ram/ramTotal*100 > m.overloadRule.RAMThreshold {
		node.Status = StatusOverloaded
	} else if cpu > m.overloadRule.CPUThreshold &&
		(netSent+netRecv) > m.overloadRule.NetThreshold {
		node.Status = StatusOverloaded
	}

	newStatus := node.Status
	node.mu.Unlock()

	// Track traffic
	m.trackTraffic(id, netSent, netRecv, prevNetSent, prevNetRecv, now)

	// Persist — use a throttled goroutine to prevent storm under high node counts
	// If the persist channel is full, skip persistence (node will be refreshed next heartbeat)
	select {
	case m.persistCh <- persistJob{
		id: id, group: group, platform: platform, distro: distro, arch: arch,
		status: string(newStatus),
		cpu:    cpu, ram: ram, ramTotal: ramTotal,
		diskFree: diskFree, diskTotal: diskTotal,
		netSent: netSent, netRecv: netRecv,
		load1: load1, load5: load5, uptime: uptime, now: now,
	}:
		// Queued for persistence
	default:
		// Persist channel full — skip this heartbeat to avoid blocking
		log.Printf("[Fleet] Persist queue full, skipping for %s", id)
	}

	// Rebuild groups index if group changed
	if prevGroup != "" && prevGroup != group {
		m.markGroupsDirty()
	}

	if oldStatus == StatusCrashed || oldStatus == StatusUnknown || oldStatus == StatusRecovering {
		log.Printf("[Fleet] Node %s recovered from %s", id, oldStatus)
	}
}

func (m *Manager) OverloadRule() OverloadRule {
	return m.overloadRule
}

// ── Traffic ──

func (m *Manager) trackTraffic(id string, sent, recv, prevSent, prevRecv uint64, now time.Time) {
	var sentDelta, recvDelta uint64
	if sent >= prevSent {
		sentDelta = sent - prevSent
	}
	if recv >= prevRecv {
		recvDelta = recv - prevRecv
	}

	ts := TrafficSummary{
		NodeID:    id,
		NetSent:   sentDelta,
		NetRecv:   recvDelta,
		SentRate:  float64(sentDelta) / 10.0, // 10s interval
		RecvRate:  float64(recvDelta) / 10.0,
		Timestamp: now,
	}

	m.trafficMu.Lock()
	if len(m.traffic) < cap(m.traffic) {
		m.traffic = append(m.traffic, ts)
	} else {
		m.traffic[m.trafficIdx] = ts
		m.trafficIdx = (m.trafficIdx + 1) % cap(m.traffic)
	}
	m.trafficMu.Unlock()
}

// GetTraffic returns recent traffic samples for all nodes.
func (m *Manager) GetTraffic() []TrafficSummary {
	m.trafficMu.RLock()
	defer m.trafficMu.RUnlock()
	out := make([]TrafficSummary, len(m.traffic))
	copy(out, m.traffic)
	return out
}

// GetTrafficByNode returns the latest traffic summary for a node.
func (m *Manager) GetTrafficByNode(nodeID string) *TrafficSummary {
	m.trafficMu.RLock()
	defer m.trafficMu.RUnlock()
	for i := len(m.traffic) - 1; i >= 0; i-- {
		if m.traffic[i].NodeID == nodeID {
			return &m.traffic[i]
		}
	}
	return nil
}

// ── Groups ──

// markGroupsDirty signals that the groups index needs to be rebuilt.
func (m *Manager) markGroupsDirty() {
	m.groupsMu.Lock()
	m.groupsDirty = true
	m.groupsMu.Unlock()
}

func (m *Manager) rebuildGroups() {
	m.nodesMu.RLock()
	groupMap := make(map[string]map[string]bool)
	for id, node := range m.nodes {
		node.mu.RLock()
		g := node.Group
		node.mu.RUnlock()
		if g == "" {
			g = "default"
		}
		if groupMap[g] == nil {
			groupMap[g] = make(map[string]bool)
		}
		groupMap[g][id] = true
	}
	m.nodesMu.RUnlock()

	m.groupsMu.Lock()
	m.groups = groupMap
	m.groupsDirty = false
	m.groupsMu.Unlock()
}

// GetGroups returns group names and their node counts.
func (m *Manager) GetGroups() map[string]int {
	m.groupsMu.RLock()
	defer m.groupsMu.RUnlock()
	// If index is dirty, rebuild before returning
	if m.groupsDirty {
		m.groupsMu.RUnlock()
		m.rebuildGroups()
		m.groupsMu.RLock()
	}
	out := make(map[string]int, len(m.groups))
	for name, ids := range m.groups {
		out[name] = len(ids)
	}
	return out
}

// GetGroupNodes returns all node IDs in a group.
// Reads from the actual node list (same source as ListNodesInGroup) to ensure
// consistency between the two methods. Falls back to the node list if the index
// is stale (marked dirty).
func (m *Manager) GetGroupNodes(group string) []string {
	// Try groups index first (faster)
	m.groupsMu.RLock()
	if m.groups[group] != nil && !m.groupsDirty {
		ids := make([]string, 0, len(m.groups[group]))
		for id := range m.groups[group] {
			ids = append(ids, id)
		}
		m.groupsMu.RUnlock()
		return ids
	}
	m.groupsMu.RUnlock()

	// Fall back to full scan if index is dirty
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	var out []string
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Group == group {
			out = append(out, node.ID)
		}
		node.mu.RUnlock()
	}
	return out
}

// ── Status / State ──

func (m *Manager) MarkUserShutdown(id string) {
	m.nodesMu.Lock()
	node := m.nodes[id]
	m.nodesMu.Unlock()
	if node == nil {
		return
	}
	node.mu.Lock()
	node.Status = StatusUserShutdown
	node.mu.Unlock()
	log.Printf("[Fleet] Node %s user-shutdown", id)
	go m.updateNodeStatus(id, string(StatusUserShutdown))
}

// HandleStateEvent processes a push-based state event from a sentry agent.
// This enables sub-second crash/overload detection without waiting for the
// next heartbeat poll. Events are processed immediately.
func (m *Manager) HandleStateEvent(evt protocol.StateEvent) {
	switch evt.Type {
	case protocol.StateCPUHigh:
		log.Printf("[Fleet] CPU HIGH on %s: %s", evt.NodeID, evt.Message)
		m.nodesMu.Lock()
		node := m.nodes[evt.NodeID]
		m.nodesMu.Unlock()
		if node != nil {
			node.mu.Lock()
			node.Status = StatusOverloaded
			node.mu.Unlock()
		}

	case protocol.StateOOM:
		log.Printf("[Fleet] OOM on %s: %s", evt.NodeID, evt.Message)
		m.MarkCrashed(evt.NodeID)

	case protocol.StateProcessCrash:
		log.Printf("[Fleet] Process crash on %s: %s", evt.NodeID, evt.Message)

	case protocol.StateDiskFull:
		log.Printf("[Fleet] Disk FULL on %s: %s", evt.NodeID, evt.Message)

	case protocol.StateGPUError:
		log.Printf("[Fleet] GPU error on %s: %s", evt.NodeID, evt.Message)

	case protocol.StateNetStall:
		log.Printf("[Fleet] Network stall on %s: %s", evt.NodeID, evt.Message)

	case protocol.StateWorkloadDone:
		log.Printf("[Fleet] Workload completed on %s: %s", evt.NodeID, evt.Message)

	case protocol.StateWorkloadError:
		log.Printf("[Fleet] Workload error on %s: %s", evt.NodeID, evt.Message)

	case protocol.StateNodeStartup:
		log.Printf("[Fleet] Node %s came online: %s", evt.NodeID, evt.Message)

	case protocol.StateNodeShutdown:
		log.Printf("[Fleet] Node %s shutting down: %s", evt.NodeID, evt.Message)
		m.MarkUserShutdown(evt.NodeID)

	default:
		log.Printf("[Fleet] Unknown state event from %s: %s", evt.NodeID, string(evt.Type))
	}
}

func (m *Manager) MarkCrashed(id string) bool {
	// Record crash in circuit breaker before mutating node state
	m.RecordCrash(id)

	m.nodesMu.Lock()
	node := m.nodes[id]
	m.nodesMu.Unlock()
	if node == nil {
		return false
	}
	node.mu.Lock()
	if node.Status == StatusAlive || node.Status == StatusOverloaded || node.Status == StatusRecovering {
		node.Status = StatusCrashed
		node.mu.Unlock()
		log.Printf("[Fleet] Node %s marked CRASHED (circuit: %v)", id, m.CircuitStatus(id))
		go m.updateNodeStatus(id, string(StatusCrashed))
		return true
	}
	node.mu.Unlock()
	return false
}

func (m *Manager) MonitorNodes(timeout time.Duration, onCrash func(string)) {
	// Two-stage failure classification:
	//   ALIVE/OVERLOADED -> RECOVERING after the soft timeout.
	//   RECOVERING       -> CRASHED only after a longer hard timeout.
	//
	// Outbound WebSocket Cells often survive transient Cloudflare/Wi-Fi/provider
	// stalls by reconnecting. Calling those stalls CRASHED creates noisy UX and
	// triggers unnecessary repair loops. Fabric treats the first missed window as
	// connection healing, then escalates only when recovery did not happen.
	hardTimeout := timeout * 4
	if hardTimeout < timeout+30*time.Second {
		hardTimeout = timeout + 30*time.Second
	}
	// The online optimizer can override the recovery window for ceiling-level tuning.
	if optRecovery := optimizer.Get("recovery_window_seconds"); optRecovery > 0 {
		recoveryDur := time.Duration(optRecovery) * time.Second
		if recoveryDur > timeout+5*time.Second {
			hardTimeout = recoveryDur
		}
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		// ── Heartbeat Jitter ──
		// At each poll cycle, the effective timeout gets ±10% jitter.
		// This prevents thundering-herd reconnection when many cells
		// reconnect simultaneously after a network blip. Without jitter,
		// all N cells would reconnect in lockstep, creating a SYN flood.
		jitterFactor := 0.9 + 0.2*rand.Float64()
		jitteredTimeout := time.Duration(float64(timeout) * jitterFactor)
		type candidate struct {
			id     string
			status NodeStatus
			stale  time.Duration
		}
		var candidates []candidate

		m.nodesMu.RLock()
		now := time.Now()
		// Check if the server itself recently had a connectivity interruption.
		// If so, all cells get grace period — don't falsely blame them.
		m.serverConnectivityMu.RLock()
		serverHadIssues := !m.serverDisconnectedAt.IsZero() && now.Sub(m.serverDisconnectedAt) < m.restartGracePeriod
		m.serverConnectivityMu.RUnlock()

		for _, node := range m.nodes {
			node.mu.RLock()
			stale := now.Sub(node.LastSeen)
			// Restart-aware grace period: nodes with LastSeen before server start
			// get the full restartGracePeriod before we even consider them stale.
			// This prevents a server restart from immediately flooding the system
			// with RECOVERING/CRASHED events for all previously-alive cells.
			effectiveTimeout := jitteredTimeout
			if node.LastSeen.Before(m.serverStartedAt) {
				effectiveTimeout = m.restartGracePeriod
			}
			// Server-side connectivity interruption: all cells get grace period.
			// The server itself was disconnected, so cells' heartbeat loss is
			// OUR fault, not theirs.
			if serverHadIssues && m.restartGracePeriod > effectiveTimeout {
				effectiveTimeout = m.restartGracePeriod
			}
			if (node.Status == StatusAlive || node.Status == StatusOverloaded || node.Status == StatusRecovering) && stale > effectiveTimeout {
				candidates = append(candidates, candidate{id: node.ID, status: node.Status, stale: stale})
			}
			node.mu.RUnlock()
		}
		m.nodesMu.RUnlock()

		if len(candidates) == 0 {
			continue
		}

		var recovering []string
		var crashed []string
		m.nodesMu.Lock()
		for _, c := range candidates {
			node := m.nodes[c.id]
			if node == nil {
				continue
			}
			node.mu.Lock()
			stale := time.Since(node.LastSeen)
			// Compute effective timeout again inside the write lock for consistency.
			useGrace := node.LastSeen.Before(m.serverStartedAt) && time.Since(m.serverStartedAt) < m.restartGracePeriod
			effectiveTimeout := jitteredTimeout
			if useGrace {
				effectiveTimeout = m.restartGracePeriod
			}
			// Server-side connectivity check
			now := time.Now()
			m.serverConnectivityMu.RLock()
			serverHadIssues := !m.serverDisconnectedAt.IsZero() && now.Sub(m.serverDisconnectedAt) < m.restartGracePeriod
			m.serverConnectivityMu.RUnlock()
			if serverHadIssues && m.restartGracePeriod > effectiveTimeout {
				effectiveTimeout = m.restartGracePeriod
			}
			switch {
			case (node.Status == StatusAlive || node.Status == StatusOverloaded) && stale > effectiveTimeout:
				// Silent transition during grace period: no log, no event, no callback.
				// This prevents noisy crash reporting after server restart or connectivity blip.
				node.Status = StatusRecovering
				if !useGrace && !serverHadIssues {
					// Only log when NOT in grace — real stale detection
					recovering = append(recovering, c.id)
					log.Printf("[Fleet] Node %s RECOVERING: heartbeat stale for %s; waiting before crash escalation", c.id, stale.Round(time.Second))
				}
			case node.Status == StatusRecovering && stale > hardTimeout:
				// Only escalate to CRASHED if we're outside grace period
				if !useGrace && !serverHadIssues {
					node.Status = StatusCrashed
					crashed = append(crashed, c.id)
					log.Printf("[Fleet] ALERT: Node %s CRASHED after %s without recovery", c.id, stale.Round(time.Second))
				}
			}
			node.mu.Unlock()
		}
		m.nodesMu.Unlock()

		for _, id := range recovering {
			go m.updateNodeStatus(id, string(StatusRecovering))
		}
		for _, id := range crashed {
			go m.updateNodeStatus(id, string(StatusCrashed))
			onCrash(id)
		}
	}
}

// RecordServerDisconnect tells the fleet manager that the server itself
// experienced a connectivity interruption. This prevents cells from being
// falsely marked as crashed during the server's own downtime.
// After the server reconnects, cells that haven't been seen since before
// the disconnect get the restartGracePeriod grace before RECOVERING.
func (m *Manager) RecordServerDisconnect(reason string) {
	m.serverConnectivityMu.Lock()
	m.serverDisconnectedAt = time.Now()
	m.serverDisconnectReason = reason
	m.serverConnectivityMu.Unlock()
	log.Printf("[Fleet] Server disconnect recorded: %s (cells get grace period)", reason)
}

// ClearServerDisconnect clears the server disconnect record after reconnection.
func (m *Manager) ClearServerDisconnect() {
	m.serverConnectivityMu.Lock()
	m.serverDisconnectedAt = time.Time{}
	m.serverDisconnectReason = ""
	m.serverConnectivityMu.Unlock()
	log.Printf("[Fleet] Server disconnect cleared — normal monitoring resumed")
}

func (m *Manager) GetNode(id string) *Node {
	m.nodesMu.RLock()
	node := m.nodes[id]
	m.nodesMu.RUnlock()
	return node
}

func (m *Manager) GetFleetStatus() map[string]NodeStatus {
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	status := make(map[string]NodeStatus, len(m.nodes))
	for id, node := range m.nodes {
		node.mu.RLock()
		status[id] = node.Status
		node.mu.RUnlock()
	}
	return status
}

func (m *Manager) ListNodes() []*Node {
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	out := make([]*Node, 0, len(m.nodes))
	for _, node := range m.nodes {
		node.mu.RLock()
		cp := &Node{
			ID:         node.ID,
			Group:      node.Group,
			Platform:   node.Platform,
			Distro:     node.Distro,
			Arch:       node.Arch,
			Status:     node.Status,
			CPUUsage:   node.CPUUsage,
			RAMUsage:   node.RAMUsage,
			RAMTotal:   node.RAMTotal,
			DiskFree:   node.DiskFree,
			DiskTotal:  node.DiskTotal,
			NetSent:    node.NetSent,
			NetRecv:    node.NetRecv,
			Load1:      node.Load1,
			Load5:      node.Load5,
			Uptime:     node.Uptime,
			LastSeen:   node.LastSeen,
			LastUpdate: node.LastUpdate,
			IP:         node.IP,
			Offering:   node.Offering,
		}
		node.mu.RUnlock()
		out = append(out, cp)
	}
	return out
}

// PruneHistoricalCrashed removes bounded old CRASHED node records from memory and DB.
// It never removes alive/recovering/user-shutdown nodes. This keeps ephemeral provider
// churn from looking like an active outage while preserving recent failure visibility.
func (m *Manager) PruneHistoricalCrashed(maxAge time.Duration, maxDelete int) int {
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	if maxDelete <= 0 {
		maxDelete = 100
	}
	now := time.Now()
	ids := make([]string, 0, maxDelete)

	m.nodesMu.Lock()
	for id, node := range m.nodes {
		if len(ids) >= maxDelete {
			break
		}
		node.mu.RLock()
		stale := node.Status == StatusCrashed && (node.LastSeen.IsZero() || now.Sub(node.LastSeen) > maxAge)
		node.mu.RUnlock()
		if stale {
			delete(m.nodes, id)
			ids = append(ids, id)
		}
	}
	m.nodesMu.Unlock()

	if len(ids) == 0 {
		return 0
	}
	m.markGroupsDirty()
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	for _, id := range ids {
		if _, err := m.db.Exec(`DELETE FROM nodes WHERE id=?`, id); err != nil {
			log.Printf("[Fleet] stale crash prune DB error for %s: %v", id, err)
		}
	}
	log.Printf("[Fleet] Pruned %d historical crashed node records older than %s", len(ids), maxAge)
	return len(ids)
}

// ── Circuit Breaker Methods ──

// RecordCrash records a crash event for circuit breaker tracking.
// Returns true if the circuit is now open (block further revives).
func (m *Manager) RecordCrash(nodeID string) bool {
	m.breakersMu.Lock()
	defer m.breakersMu.Unlock()

	entry, ok := m.breakers[nodeID]
	if !ok {
		entry = &breakerEntry{}
		m.breakers[nodeID] = entry
	}

	now := time.Now()
	entry.crashes = append(entry.crashes, now)
	entry.lastCrash = now
	entry.consecutive++

	// Prune old crash timestamps outside the sliding window
	cutoff := now.Add(-crashWindowDuration)
	filtered := make([]time.Time, 0, len(entry.crashes))
	for _, t := range entry.crashes {
		if t.After(cutoff) {
			filtered = append(filtered, t)
		}
	}
	entry.crashes = filtered

	// Check threshold: N crashes in sliding window → open circuit
	if len(filtered) >= maxCrashWindow {
		if entry.state == CircuitClosed || entry.state == CircuitHalfOpen {
			entry.state = CircuitOpen
			entry.openedAt = now
			log.Printf("[CircuitBreaker] ⛔ Node %s circuit OPEN: %d crashes in %v (consecutive=%d)",
				nodeID, len(filtered), crashWindowDuration, entry.consecutive)
			return true
		}
	}

	return entry.state == CircuitOpen
}

// RecordRevive records a successful revive for circuit breaker tracking.
// If in half-open state, a successful revive resets to closed.
func (m *Manager) RecordRevive(nodeID string) {
	m.breakersMu.Lock()
	defer m.breakersMu.Unlock()

	entry, ok := m.breakers[nodeID]
	if !ok {
		return
	}

	entry.lastRevive = time.Now()
	entry.consecutive = 0

	if entry.state == CircuitHalfOpen {
		entry.state = CircuitClosed
		log.Printf("[CircuitBreaker] ✅ Node %s circuit CLOSED (half-open probe succeeded)", nodeID)
	}
}

// IsCircuitTripped checks whether the circuit breaker is open for a node.
// If the cooldown has expired, transitions to half-open (allows one revive probe).
func (m *Manager) IsCircuitTripped(nodeID string) bool {
	m.breakersMu.Lock()
	defer m.breakersMu.Unlock()

	entry, ok := m.breakers[nodeID]
	if !ok {
		return false
	}

	switch entry.state {
	case CircuitClosed:
		return false
	case CircuitOpen:
		// Check if cooldown has expired → move to half-open
		if time.Since(entry.openedAt) > circuitCooldown {
			entry.state = CircuitHalfOpen
			log.Printf("[CircuitBreaker] 🔓 Node %s circuit HALF-OPEN (cooldown expired), allowing probe revive", nodeID)
			return false // permit one revive attempt
		}
		return true
	case CircuitHalfOpen:
		// Half-open: check if we recently attempted a revive
		if time.Since(entry.lastRevive) < crashWindowDuration {
			return true // already tried in half-open, wait
		}
		return false // allow one more probe
	}
	return false
}

// ResetBreaker clears the circuit breaker state for a node (node has fully recovered).
func (m *Manager) ResetBreaker(nodeID string) {
	m.breakersMu.Lock()
	defer m.breakersMu.Unlock()
	delete(m.breakers, nodeID)
}

// BreakStatus returns the circuit breaker status for a node.
type BreakStatus struct {
	State       string    `json:"state"`       // "closed", "open", "half_open"
	Crashes     int       `json:"crashes"`     // crashes in sliding window
	Consecutive int       `json:"consecutive"` // consecutive crash-revive cycles
	OpenedAt    time.Time `json:"opened_at,omitempty"`
}

// CircuitStatus reports the circuit breaker status for a node.
func (m *Manager) CircuitStatus(nodeID string) *BreakStatus {
	m.breakersMu.RLock()
	defer m.breakersMu.RUnlock()

	entry, ok := m.breakers[nodeID]
	if !ok {
		return &BreakStatus{State: "closed", Crashes: 0, Consecutive: 0}
	}

	var stateStr string
	switch entry.state {
	case CircuitClosed:
		stateStr = "closed"
	case CircuitOpen:
		stateStr = "open"
	case CircuitHalfOpen:
		stateStr = "half_open"
	}

	// Count crashes in current window
	cutoff := time.Now().Add(-crashWindowDuration)
	activeCrashes := 0
	for _, t := range entry.crashes {
		if t.After(cutoff) {
			activeCrashes++
		}
	}

	return &BreakStatus{
		State:       stateStr,
		Crashes:     activeCrashes,
		Consecutive: entry.consecutive,
		OpenedAt:    entry.openedAt,
	}
}

// ── Desired State (K8s ReplicaSet) ──

// SetDesiredReplicas sets the desired replica count for a group.
func (m *Manager) SetDesiredReplicas(group string, replicas int) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()

	if replicas < 0 {
		replicas = 0
	}

	gs, exists := m.groupStates[group]
	if !exists {
		gs = &GroupState{
			Group:       group,
			MinReplicas: 1,
			MaxReplicas: 100,
			CreatedAt:   time.Now(),
		}
		m.groupStates[group] = gs
	}
	gs.DesiredReplicas = replicas
	gs.UpdatedAt = time.Now()

	// Persist
	_, err := m.db.Exec(`
		INSERT INTO desired_state (group_name, desired_replicas, updated_at)
		VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(group_name) DO UPDATE SET
			desired_replicas = excluded.desired_replicas,
			updated_at = CURRENT_TIMESTAMP`,
		group, replicas)
	if err != nil {
		log.Printf("[Fleet] Save desired state: %v", err)
	}
	return err
}

// GetDesiredReplicas returns the desired replica count for a group.
func (m *Manager) GetDesiredReplicas(group string) int {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	if gs, ok := m.groupStates[group]; ok {
		return gs.DesiredReplicas
	}
	return 0
}

// GetGroupState returns full desired state info for a group.
func (m *Manager) GetGroupState(group string) *GroupState {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	if gs, ok := m.groupStates[group]; ok {
		cp := *gs
		return &cp
	}
	return nil
}

// GetAllGroupStates returns all group states.
func (m *Manager) GetAllGroupStates() map[string]*GroupState {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	out := make(map[string]*GroupState, len(m.groupStates))
	for k, v := range m.groupStates {
		cp := *v
		out[k] = &cp
	}
	return out
}

// ConfigureAutoscale enables/disables autoscaling for a group.
func (m *Manager) ConfigureAutoscale(group string, enabled bool, min, max int, targetCPU, targetRAM float64) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()

	gs, exists := m.groupStates[group]
	if !exists {
		gs = &GroupState{Group: group, CreatedAt: time.Now()}
		m.groupStates[group] = gs
	}
	gs.Autoscale = enabled
	gs.MinReplicas = min
	gs.MaxReplicas = max
	gs.TargetCPU = targetCPU
	gs.TargetRAM = targetRAM
	gs.UpdatedAt = time.Now()

	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	_, err := m.db.Exec(`
		INSERT INTO desired_state (group_name, min_replicas, max_replicas, autoscale, target_cpu, target_ram, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(group_name) DO UPDATE SET
			min_replicas = excluded.min_replicas,
			max_replicas = excluded.max_replicas,
			autoscale = excluded.autoscale,
			target_cpu = excluded.target_cpu,
			target_ram = excluded.target_ram,
			updated_at = CURRENT_TIMESTAMP`,
		group, min, max, enabledInt, targetCPU, targetRAM)
	return err
}

// SetRolloutVersion sets the rollout version and status for a group.
func (m *Manager) SetRolloutVersion(group, version, status string) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()

	gs, exists := m.groupStates[group]
	if !exists {
		gs = &GroupState{Group: group, CreatedAt: time.Now()}
		m.groupStates[group] = gs
	}
	gs.RolloutVersion = version
	gs.RolloutStatus = status
	gs.UpdatedAt = time.Now()

	_, err := m.db.Exec(`
		INSERT INTO desired_state (group_name, rollout_version, rollout_status, updated_at)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(group_name) DO UPDATE SET
			rollout_version = excluded.rollout_version,
			rollout_status = excluded.rollout_status,
			updated_at = CURRENT_TIMESTAMP`,
		group, version, status)
	return err
}

// SetServiceTemplate stores the service template JSON for a group.
func (m *Manager) SetServiceTemplate(group, templateJSON string) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()

	gs, exists := m.groupStates[group]
	if !exists {
		gs = &GroupState{Group: group, CreatedAt: time.Now()}
		m.groupStates[group] = gs
	}
	gs.ServiceTemplate = templateJSON
	gs.UpdatedAt = time.Now()

	_, err := m.db.Exec(`
		INSERT INTO desired_state (group_name, service_template, updated_at)
		VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(group_name) DO UPDATE SET
			service_template = excluded.service_template,
			updated_at = CURRENT_TIMESTAMP`,
		group, templateJSON)
	return err
}

// LoadDesiredState loads group states from SQLite.
func (m *Manager) loadDesiredState() {
	rows, err := m.db.Query(`
		SELECT group_name, desired_replicas, min_replicas, max_replicas,
			autoscale, target_cpu, target_ram,
			rollout_version, rollout_status, rollout_batch,
			service_template, created_at, updated_at
		FROM desired_state`)
	if err != nil {
		log.Printf("[Fleet] Load desired state: %v", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var gs GroupState
		var autoscaleInt int
		var createdAt, updatedAt string
		if err := rows.Scan(
			&gs.Group, &gs.DesiredReplicas, &gs.MinReplicas, &gs.MaxReplicas,
			&autoscaleInt, &gs.TargetCPU, &gs.TargetRAM,
			&gs.RolloutVersion, &gs.RolloutStatus, &gs.RolloutBatch,
			&gs.ServiceTemplate, &createdAt, &updatedAt); err != nil {
			log.Printf("[Fleet] Desired state scan: %v", err)
			continue
		}
		gs.Autoscale = autoscaleInt != 0
		m.groupStates[gs.Group] = &gs
	}
	if err := rows.Err(); err != nil {
		log.Printf("[Fleet] Desired state iteration error: %v", err)
	}

	if len(m.groupStates) == 0 {
		log.Println("[Fleet] WARNING: No desired states loaded — reconciler will not auto-revive any nodes. Create groups via /api/groups or the dashboard.")
	} else {
		log.Printf("[Fleet] Loaded %d group desired states", len(m.groupStates))
	}
}

// CountAliveInGroup returns the number of ALIVE nodes in a group.
func (m *Manager) CountAliveInGroup(group string) int {
	count := 0
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Group == group && node.Status == StatusAlive {
			count++
		}
		node.mu.RUnlock()
	}
	return count
}

// CountCrashedInGroup returns the number of CRASHED nodes in a group.
func (m *Manager) CountCrashedInGroup(group string) int {
	count := 0
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Group == group && node.Status == StatusCrashed {
			count++
		}
		node.mu.RUnlock()
	}
	return count
}

// ── Offering / Reservoir ──

// SetOffering records what resources a node contributes to the mesh.
func (m *Manager) SetOffering(id string, o Offering) {
	m.writeMu.Lock()
	node := m.nodes[id]
	m.writeMu.Unlock()
	if node == nil {
		return
	}
	node.mu.Lock()
	node.Offering = o
	node.mu.Unlock()
}

// GetOffering returns a node's resource offering.
func (m *Manager) GetOffering(id string) *Offering {
	m.nodesMu.RLock()
	node := m.nodes[id]
	m.nodesMu.RUnlock()
	if node == nil {
		return nil
	}
	node.mu.RLock()
	defer node.mu.RUnlock()
	cp := node.Offering
	return &cp
}

// GetReservoir computes the aggregate resource pool across all alive nodes.
func (m *Manager) GetReservoir() Reservoir {
	var r Reservoir
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()

	for _, node := range m.nodes {
		node.mu.RLock()
		r.TotalNodes++
		if node.Status == StatusAlive {
			r.AliveNodes++
		}
		if node.Status == StatusCrashed {
			r.CrashedNodes++
		}

		o := node.Offering
		r.TotalCPUCores += float64(o.CPUCores)
		r.TotalRAMGB += o.RAMGB
		r.TotalDiskGB += o.DiskGB
		r.TotalGPUs += o.GPUs
		r.TotalBWGB += o.BWGB
		if o.GPUModel != "" {
			r.GPUModels = append(r.GPUModels, o.GPUModel)
		}

		switch o.Type {
		case OfferingFull:
			r.FullNodes++
		case OfferingCPU:
			r.CPUNodes++
		case OfferingGPU:
			r.GPUNodes++
		case OfferingBandwidth:
			r.BWNodes++
		case OfferingStorage:
			r.StorageNodes++
		default:
			// nodes with no offering still count as full
			if o.Type == "" {
				r.FullNodes++
			}
		}
		node.mu.RUnlock()
	}
	return r
}

// ListNodesInGroup returns all nodes in a group.
func (m *Manager) ListNodesInGroup(group string) []*Node {
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	var out []*Node
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Group == group {
			out = append(out, &Node{
				ID: node.ID, Group: node.Group, Status: node.Status,
				Platform: node.Platform, Distro: node.Distro, Arch: node.Arch,
				CPUUsage: node.CPUUsage, RAMUsage: node.RAMUsage, RAMTotal: node.RAMTotal,
				DiskFree: node.DiskFree, DiskTotal: node.DiskTotal,
				NetSent: node.NetSent, NetRecv: node.NetRecv,
				Load1: node.Load1, Load5: node.Load5, Uptime: node.Uptime,
				LastSeen: node.LastSeen, LastUpdate: node.LastUpdate,
			})
			node.mu.RUnlock()
		} else {
			node.mu.RUnlock()
		}
	}
	return out
}

// GetGroupMetrics returns the average CPU and RAM for alive nodes in a group.
func (m *Manager) GetGroupMetrics(group string) (avgCPU, avgRAM float64, aliveCount int) {
	var cpuSum, ramSum float64
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Group == group && node.Status == StatusAlive {
			cpuSum += node.CPUUsage
			ramSum += node.RAMUsage
			aliveCount++
		}
		node.mu.RUnlock()
	}
	if aliveCount > 0 {
		avgCPU = cpuSum / float64(aliveCount)
		avgRAM = ramSum / float64(aliveCount)
	}
	return
}

// RecordMetrics saves a metrics sample for autoscaler analysis.
func (m *Manager) RecordMetrics(group string, avgCPU, avgRAM float64, aliveCount int) {
	m.metricsMu.Lock()
	sample := MetricsSample{
		Group: group, AvgCPU: avgCPU, AvgRAM: avgRAM,
		AliveCount: aliveCount, Timestamp: time.Now(),
	}
	if len(m.metricsLog) < cap(m.metricsLog) {
		m.metricsLog = append(m.metricsLog, sample)
	} else {
		m.metricsLog[m.metricsIdx] = sample
		m.metricsIdx = (m.metricsIdx + 1) % cap(m.metricsLog)
	}
	m.metricsMu.Unlock()

	// Also persist to DB (keep last 1000 samples per group)
	_, err := m.db.Exec(`
		INSERT INTO metrics_history (group_name, avg_cpu, avg_ram, alive_count)
		VALUES (?, ?, ?, ?)`,
		group, avgCPU, avgRAM, aliveCount)
	if err != nil {
		log.Printf("[Fleet] Metrics persist: %v", err)
	}
	// Prune old entries (keep last 2000 total)
	// Use rowid-based pruning instead of NOT IN subquery for performance.
	// SQLite's NOT IN with a large subquery is O(n²) — this is O(n).
	_, _ = m.db.Exec(`DELETE FROM metrics_history WHERE rowid <= (
		SELECT MAX(rowid) - 2000 FROM metrics_history
	)`)
}

// GetRecentMetrics returns recent metrics samples for a group in chronological order.
// Correctly handles the ring buffer wrap-around.
func (m *Manager) GetRecentMetrics(group string, count int) []MetricsSample {
	m.metricsMu.RLock()
	defer m.metricsMu.RUnlock()

	total := len(m.metricsLog)
	if total == 0 {
		return nil
	}

	metricsCap := cap(m.metricsLog)
	// When the ring buffer hasn't wrapped yet, the newest entry is at total-1.
	// After wrapping, the newest entry is at (metricsIdx-1+metricsCap)%metricsCap.
	newest := m.metricsIdx - 1
	if total < metricsCap {
		newest = total - 1
	}

	// Build the logical view: walk backwards from the most recent entry.
	var out []MetricsSample
	for i := 0; i < total && len(out) < count; i++ {
		idx := (newest - i + metricsCap) % metricsCap
		if m.metricsLog[idx].Group == group {
			out = append(out, m.metricsLog[idx])
		}
	}

	// Reverse to get chronological order (oldest first)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// ── Quarantine ──

// QuarantineNode isolates a compromised node from the mesh.
// All other nodes are instructed to drop connections to it.
// Files synced from this node are flagged for rollback.
func (m *Manager) QuarantineNode(id, reason string) {
	now := time.Now()
	m.writeMu.Lock()
	node := m.nodes[id]
	if node != nil {
		node.mu.Lock()
		node.Status = StatusQuarantined
		node.QuarantinedAt = &now
		node.QuarantineReason = reason
		node.IntegrityScore = 0
		node.mu.Unlock()
		log.Printf("[SECURITY] Node %s QUARANTINED: %s", id, reason)
		go m.updateNodeStatus(id, string(StatusQuarantined))
	}
	m.writeMu.Unlock()
}

// UnquarantineNode restores a quarantined node.
func (m *Manager) UnquarantineNode(id string) {
	m.nodesMu.Lock()
	node := m.nodes[id]
	if node != nil && node.Status == StatusQuarantined {
		node.mu.Lock()
		node.Status = StatusAlive
		node.QuarantinedAt = nil
		node.QuarantineReason = ""
		node.mu.Unlock()
		log.Printf("[SECURITY] Node %s UNQUARANTINED", id)
		go m.updateNodeStatus(id, string(StatusAlive))
	}
	m.nodesMu.Unlock()
}

// GetQuarantinedNodes returns all currently quarantined nodes.
func (m *Manager) GetQuarantinedNodes() []*Node {
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	out := make([]*Node, 0)
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Status == StatusQuarantined {
			out = append(out, &Node{
				ID: node.ID, Group: node.Group, Status: node.Status,
				QuarantineReason: node.QuarantineReason,
				QuarantinedAt:    node.QuarantinedAt,
			})
		}
		node.mu.RUnlock()
	}
	return out
}

// AddSyncTarget registers that node A syncs files with node B.
func (m *Manager) AddSyncTarget(nodeID, targetID string) {
	m.writeMu.Lock()
	node := m.nodes[nodeID]
	if node != nil {
		node.mu.Lock()
		for _, t := range node.SyncTargets {
			if t == targetID {
				node.mu.Unlock()
				m.writeMu.Unlock()
				return // already registered
			}
		}
		node.SyncTargets = append(node.SyncTargets, targetID)
		node.mu.Unlock()
	}
	m.writeMu.Unlock()
}

// GetSyncTargets returns all nodes that sync with the given node.
func (m *Manager) GetSyncTargets(nodeID string) []string {
	m.nodesMu.RLock()
	node := m.nodes[nodeID]
	m.nodesMu.RUnlock()
	if node == nil {
		return nil
	}
	node.mu.RLock()
	defer node.mu.RUnlock()
	out := make([]string, len(node.SyncTargets))
	copy(out, node.SyncTargets)
	return out
}

// SetIntegrityScore updates a node's integrity score (0-100).
func (m *Manager) SetIntegrityScore(id string, score float64) {
	m.writeMu.Lock()
	node := m.nodes[id]
	if node != nil {
		node.mu.Lock()
		node.IntegrityScore = score
		if score < 30 {
			node.mu.Unlock()
			m.writeMu.Unlock()
			log.Printf("[SECURITY] Node %s integrity critical (%.0f), auto-quarantine triggered", id, score)
			m.QuarantineNode(id, fmt.Sprintf("integrity score %.0f — possible compromise", score))
			return
		}
		node.mu.Unlock()
	}
	m.writeMu.Unlock()
}

// ── Persistence ──

// persistWorker runs in a single goroutine, draining persist jobs from the channel
// and flushing them in batches to reduce SQLite write contention.
func (m *Manager) persistWorker() {
	batch := make([]persistJob, 0, 500)
	ticker := time.NewTicker(500 * time.Millisecond) // flush every 500ms max
	defer ticker.Stop()

	flushBatch := func() {
		if len(batch) == 0 {
			return
		}
		err := m.persistBatch(batch)
		if err != nil {
			log.Printf("[Fleet] Batch persist error: %v (lost %d writes)", err, len(batch))
		}
		batch = batch[:0]
	}

	for {
		select {
		case job, ok := <-m.persistCh:
			if !ok {
				flushBatch()
				return
			}
			batch = append(batch, job)
			if len(batch) >= 250 { // flush every 250 jobs
				flushBatch()
			}
		case <-ticker.C:
			flushBatch()
		}
	}
}

// persistBatch writes a batch of node records in a single SQLite transaction.
func (m *Manager) persistBatch(jobs []persistJob) error {
	tx, err := m.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`
		INSERT INTO nodes (id,node_group,status,platform,distro,arch,cpu_usage,ram_usage,ram_total,
			disk_free,disk_total,net_sent,net_recv,load_1,load_5,uptime,last_seen,last_update)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			node_group=excluded.node_group, status=excluded.status, platform=excluded.platform,
			distro=excluded.distro, arch=excluded.arch,
			cpu_usage=excluded.cpu_usage, ram_usage=excluded.ram_usage, ram_total=excluded.ram_total,
			disk_free=excluded.disk_free, disk_total=excluded.disk_total,
			net_sent=excluded.net_sent, net_recv=excluded.net_recv,
			load_1=excluded.load_1, load_5=excluded.load_5, uptime=excluded.uptime,
			last_seen=excluded.last_seen`)
	if err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	defer stmt.Close()

	for _, job := range jobs {
		_, err := stmt.Exec(
			job.id, job.group, job.status,
			job.platform, job.distro, job.arch,
			job.cpu, job.ram, job.ramTotal,
			job.diskFree, job.diskTotal,
			job.netSent, job.netRecv,
			job.load1, job.load5, job.uptime,
			job.now, job.now,
		)
		if err != nil {
			log.Printf("[Fleet] Persist error for %s: %v", job.id, err)
		}
	}

	return tx.Commit()
}

// groupRebuildLoop periodically checks if the groups index needs rebuilding.
func (m *Manager) groupRebuildLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.groupsMu.RLock()
			dirty := m.groupsDirty
			m.groupsMu.RUnlock()
			if dirty {
				m.rebuildGroups()
			}
		case <-m.stopCh:
			return
		}
	}
}

func (m *Manager) persistNode(id, group, platform, distro, arch, status string, cpu, ram, ramTotal float64, diskFree, diskTotal uint64, netSent, netRecv uint64, load1, load5 float64, uptime uint64, seen time.Time) {

	_, err := m.db.Exec(`
		INSERT INTO nodes (id,node_group,status,platform,distro,arch,cpu_usage,ram_usage,ram_total,
			disk_free,disk_total,net_sent,net_recv,load_1,load_5,uptime,last_seen,last_update)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
			node_group=excluded.node_group, status=excluded.status, platform=excluded.platform,
			distro=excluded.distro, arch=excluded.arch,
			cpu_usage=excluded.cpu_usage, ram_usage=excluded.ram_usage, ram_total=excluded.ram_total,
			disk_free=excluded.disk_free, disk_total=excluded.disk_total,
			net_sent=excluded.net_sent, net_recv=excluded.net_recv,
			load_1=excluded.load_1, load_5=excluded.load_5, uptime=excluded.uptime,
			last_seen=excluded.last_seen, last_update=excluded.last_update`,
		id, group, status, platform, distro, arch,
		cpu, ram, ramTotal, diskFree, diskTotal,
		netSent, netRecv, load1, load5, uptime, seen, seen)
	if err != nil {
		log.Printf("[Fleet] DB persist error: %v", err)
	}
}

// EscalateConfirmedDisconnects processes all nodes whose ConfirmedDisconnectAt
// exceeds the grace period. Each such node is escalated via onCrash.
func (m *Manager) EscalateConfirmedDisconnects(gracePeriod time.Duration, onCrash func(id string)) []string {
	now := time.Now()
	var escalated []string
	m.nodesMu.RLock()
	nodes := make([]*Node, 0, len(m.nodes))
	for _, n := range m.nodes {
		nodes = append(nodes, n)
	}
	m.nodesMu.RUnlock()

	for _, n := range nodes {
		n.mu.Lock()
		if !n.ConfirmedDisconnectAt.IsZero() && now.Sub(n.ConfirmedDisconnectAt) > gracePeriod {
			n.ConfirmedDisconnectAt = time.Time{} // clear to avoid double-escalation
			n.mu.Unlock()
			if onCrash != nil {
				onCrash(n.ID)
			}
			escalated = append(escalated, n.ID)
		} else {
			n.mu.Unlock()
		}
	}
	return escalated
}

func (m *Manager) updateNodeStatus(id, status string) {
	_, err := m.db.Exec(`UPDATE nodes SET status=?, last_update=CURRENT_TIMESTAMP WHERE id=?`, status, id)
	if err != nil {
		log.Printf("[Fleet] DB status error: %v", err)
	}
}

func (m *Manager) loadState() {
	rows, err := m.db.Query(`
		SELECT id,node_group,status,platform,distro,arch,
			cpu_usage,ram_usage,ram_total,disk_free,disk_total,
			net_sent,net_recv,load_1,load_5,uptime,last_seen,last_update
		FROM nodes`)
	if err != nil {
		log.Printf("[Fleet] DB load error: %v", err)
		return
	}
	defer rows.Close()

	var count int
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	for rows.Next() {
		var id, group, statusStr, platform, distro, arch string
		var cpu, ram, ramTotal, load1, load5 float64
		var diskFree, diskTotal, netSent, netRecv, uptime uint64
		var lastSeen, lastUpdate sql.NullTime

		if err := rows.Scan(&id, &group, &statusStr, &platform, &distro, &arch,
			&cpu, &ram, &ramTotal, &diskFree, &diskTotal,
			&netSent, &netRecv, &load1, &load5, &uptime, &lastSeen, &lastUpdate); err != nil {
			log.Printf("[Fleet] Row scan: %v", err)
			continue
		}
		node := &Node{
			ID: id, Group: group, Status: NodeStatus(statusStr),
			Platform: platform, Distro: distro, Arch: arch,
			CPUUsage: cpu, RAMUsage: ram, RAMTotal: ramTotal,
			DiskFree: diskFree, DiskTotal: diskTotal,
			NetSent: netSent, NetRecv: netRecv,
			Load1: load1, Load5: load5, Uptime: uptime,
			LastUpdate: lastUpdate.Time,
		}
		if lastSeen.Valid {
			node.LastSeen = lastSeen.Time
		}
		m.nodes[id] = node
		count++
	}
	log.Printf("[Fleet] Restored %d nodes from DB", count)
}
