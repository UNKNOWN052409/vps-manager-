package fleet

import (
	"database/sql"
	"fmt"
	"log/slog"
	"math"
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
	Sample     *protocol.HeartbeatSample `json:"sample,omitempty"`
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

// TelemetryMaxAge is a consumer observation policy, independent of liveness.
const TelemetryMaxAge = 2 * time.Minute
const TelemetryFutureSkew = 5 * time.Second

// SampleMetricAvailable never infers measurements from a recent receipt or zero.
// Callers must own the maps; manager snapshots provide independent copies.
func SampleMetricAvailable(sample *protocol.HeartbeatSample, key string, now time.Time) bool {
	if sample == nil || sample.Source != protocol.HeartbeatSourceHostOS || sample.AtUnixMS <= 0 || !sample.Valid[key] || sample.Errors[key] != "" {
		return false
	}
	switch key {
	case "cpu", "ram", "disk", "network", "load", "uptime":
	default:
		return false
	}
	age := now.Sub(time.UnixMilli(sample.AtUnixMS))
	if age < -TelemetryFutureSkew || age > TelemetryMaxAge {
		return false
	}
	return key != "network" || (sample.NetworkWindowMS > 0 && sample.NetworkWindowMS <= protocol.MaxHeartbeatNetworkWindowMS)
}

func finiteMetric(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func (n *Node) metricAvailableLocked(key string, now time.Time) bool {
	if !SampleMetricAvailable(n.Sample, key, now) {
		return false
	}
	switch key {
	case "cpu":
		return finiteMetric(n.CPUUsage) && n.CPUUsage <= 100
	case "ram":
		return finiteMetric(n.RAMUsage) && finiteMetric(n.RAMTotal) && n.RAMTotal > 0 && n.RAMUsage <= n.RAMTotal
	case "disk":
		return n.DiskTotal > 0 && n.DiskFree <= n.DiskTotal
	case "load":
		return finiteMetric(n.Load1) && finiteMetric(n.Load5)
	default:
		return true
	}
}

// MetricAvailable checks provenance, original sample age and numeric validity.
func (n *Node) MetricAvailable(key string, now time.Time) bool {
	if n == nil {
		return false
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.metricAvailableLocked(key, now)
}

// NetworkRates divides already-differenced bytes by their actual measured window.
func (n *Node) NetworkRates(now time.Time) (sent, recv float64, available bool) {
	if n == nil {
		return 0, 0, false
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	if !n.metricAvailableLocked("network", now) {
		return 0, 0, false
	}
	seconds := float64(n.Sample.NetworkWindowMS) / 1000
	return float64(n.NetSent) / seconds, float64(n.NetRecv) / seconds, true
}

func cloneOffering(o Offering) Offering {
	o.Capacity = protocol.CloneCapacityEnvelope(o.Capacity)
	return o
}

// cloneNodeLocked copies data fields without copying the mutex.
func cloneNodeLocked(n *Node) *Node {
	cp := &Node{
		ID: n.ID, Group: n.Group, Platform: n.Platform, Distro: n.Distro, Arch: n.Arch, Status: n.Status,
		CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal, DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
		NetSent: n.NetSent, NetRecv: n.NetRecv, Load1: n.Load1, Load5: n.Load5, Uptime: n.Uptime,
		Sample: protocol.CloneHeartbeatSample(n.Sample), LastSeen: n.LastSeen, LastUpdate: n.LastUpdate,
		Offering: cloneOffering(n.Offering), IP: n.IP, QuarantineReason: n.QuarantineReason, IntegrityScore: n.IntegrityScore,
		SyncTargets: append([]string(nil), n.SyncTargets...), ConfirmedDisconnectAt: n.ConfirmedDisconnectAt,
	}
	if n.QuarantinedAt != nil {
		at := *n.QuarantinedAt
		cp.QuarantinedAt = &at
	}
	return cp
}

// TrafficSummary holds per-node traffic deltas.
type TrafficSummary struct {
	NodeID    string
	NetSent   uint64
	NetRecv   uint64
	SentRate  float64 // bytes/sec (over last interval)
	RecvRate  float64
	Timestamp time.Time // original collection endpoint
	WindowMS  int64
	Available bool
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
	Type     OfferingType               `json:"type"`
	CPUCores int                        `json:"cpu_cores,omitempty"`
	CPUGHz   float64                    `json:"cpu_ghz,omitempty"`
	RAMGB    float64                    `json:"ram_gb,omitempty"`
	GPUs     int                        `json:"gpus,omitempty"`
	GPUModel string                     `json:"gpu_model,omitempty"`
	VRAMGB   float64                    `json:"vram_gb,omitempty"`
	DiskGB   uint64                     `json:"disk_gb,omitempty"`
	BWGB     uint64                     `json:"bw_gb,omitempty"`
	Capacity *protocol.CapacityEnvelope `json:"capacity,omitempty"`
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
		slog.Warn("WAL mode not available", "err", err)
	}
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		slog.Warn("busy_timeout not set", "err", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_nodes_group ON nodes(node_group)`); err != nil {
		slog.Warn("Index creation warning", "err", err)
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
		slog.Warn("Desired state schema creation warning", "err", err)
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
		slog.Warn("Metrics schema creation warning", "err", err)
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
		slog.Info("Node disconnected, RECOVERING", "id", id)
	}
	node.mu.Unlock()
	go m.updateNodeStatus(id, string(StatusRecovering))
}

// ── Heartbeat (extended with traffic, groups, platform) ──

func (m *Manager) UpdateHeartbeat(id, group, platform, distro, arch string,
	cpu, ram, ramTotal float64, diskFree, diskTotal uint64,
	netSent, netRecv uint64, load1, load5 float64, uptime uint64, ip string, samples ...*protocol.HeartbeatSample) {

	now := time.Now()
	var sample *protocol.HeartbeatSample
	if len(samples) == 1 {
		sample = protocol.CloneHeartbeatSample(samples[0])
	}

	m.nodesMu.Lock()
	node, exists := m.nodes[id]
	isNew := !exists
	prevGroup := ""
	if !exists {
		node = &Node{ID: id}
		m.nodes[id] = node
		slog.Info("New node registered", "id", id, "group", group, "os", platform, "arch", arch)
	} else {
		node.mu.RLock()
		prevGroup = node.Group
		node.mu.RUnlock()
	}
	// Copy join callbacks before releasing lock
	joinFns := make([]func(string), len(m.onNodeJoin))
	copy(joinFns, m.onNodeJoin)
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
	node.Sample = sample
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

	// Pressure requires fresh, explicitly valid measurements. Unknown is not idle.
	cpuOK := node.metricAvailableLocked("cpu", now)
	ramOK := node.metricAvailableLocked("ram", now)
	netOK := node.metricAvailableLocked("network", now)
	netHigh := netOK && (netSent > m.overloadRule.NetThreshold || netRecv > m.overloadRule.NetThreshold || (netSent <= m.overloadRule.NetThreshold && netRecv > m.overloadRule.NetThreshold-netSent))
	if cpuOK && cpu > m.overloadRule.CPUThreshold && ((ramOK && ram/ramTotal*100 > m.overloadRule.RAMThreshold) || netHigh) {
		node.Status = StatusOverloaded
	}

	newStatus := node.Status
	node.mu.Unlock()

	// Track traffic
	m.trackTraffic(id, netSent, netRecv, sample, now)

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
		slog.Warn("Persist queue full, skipping", "id", id)
	}

	// Rebuild groups index if group changed
	if isNew || prevGroup != group {
		m.markGroupsDirty()
	}

	if oldStatus == StatusCrashed || oldStatus == StatusUnknown || oldStatus == StatusRecovering {
		slog.Info("Node recovered", "id", id, "previous_status", oldStatus)
	}
}

func (m *Manager) OverloadRule() OverloadRule {
	return m.overloadRule
}

// ── Traffic ──

func (m *Manager) trackTraffic(id string, sent, recv uint64, sample *protocol.HeartbeatSample, now time.Time) {
	ts := TrafficSummary{NodeID: id, NetSent: sent, NetRecv: recv}
	if sample != nil {
		ts.Timestamp = time.UnixMilli(sample.AtUnixMS)
		ts.WindowMS = sample.NetworkWindowMS
	}
	ts.Available = SampleMetricAvailable(sample, "network", now)
	if ts.Available {
		seconds := float64(ts.WindowMS) / 1000
		ts.SentRate, ts.RecvRate = float64(sent)/seconds, float64(recv)/seconds
	}
	m.trafficMu.Lock()
	defer m.trafficMu.Unlock()
	if cap(m.traffic) == 0 {
		m.traffic = make([]TrafficSummary, 0, 500)
	}
	if len(m.traffic) < cap(m.traffic) {
		m.traffic = append(m.traffic, ts)
	} else {
		m.traffic[m.trafficIdx] = ts
		m.trafficIdx = (m.trafficIdx + 1) % cap(m.traffic)
	}
}

func trafficAt(ts TrafficSummary, now time.Time) TrafficSummary {
	age := now.Sub(ts.Timestamp)
	if age < -TelemetryFutureSkew || age > TelemetryMaxAge {
		ts.Available = false
		ts.SentRate, ts.RecvRate = 0, 0
	}
	return ts
}

// GetTraffic returns recent traffic samples for all nodes.
func (m *Manager) GetTraffic() []TrafficSummary {
	m.trafficMu.RLock()
	defer m.trafficMu.RUnlock()
	out := make([]TrafficSummary, len(m.traffic))
	for i, ts := range m.traffic {
		out[i] = trafficAt(ts, time.Now())
	}
	return out
}

// GetTrafficByNode returns the latest traffic summary for a node.
func (m *Manager) GetTrafficByNode(nodeID string) *TrafficSummary {
	m.trafficMu.RLock()
	defer m.trafficMu.RUnlock()
	total := len(m.traffic)
	if total == 0 {
		return nil
	}
	newest := total - 1
	if total == cap(m.traffic) {
		newest = (m.trafficIdx - 1 + total) % total
	}
	for i := 0; i < total; i++ {
		idx := (newest - i + total) % total
		if m.traffic[idx].NodeID == nodeID {
			cp := trafficAt(m.traffic[idx], time.Now())
			return &cp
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
	slog.Info("Node user-shutdown", "id", id)
	go m.updateNodeStatus(id, string(StatusUserShutdown))
}

// HandleStateEvent processes a push-based state event from a sentry agent.
// This enables sub-second crash/overload detection without waiting for the
// next heartbeat poll. Events are processed immediately.
func (m *Manager) HandleStateEvent(evt protocol.StateEvent) {
	switch evt.Type {
	case protocol.StateCPUHigh:
		slog.Warn("CPU HIGH on node", "id", evt.NodeID, "message", evt.Message)
		m.nodesMu.Lock()
		node := m.nodes[evt.NodeID]
		m.nodesMu.Unlock()
		if node != nil {
			node.mu.Lock()
			node.Status = StatusOverloaded
			node.mu.Unlock()
		}

	case protocol.StateOOM:
		slog.Error("OOM on node", "id", evt.NodeID, "message", evt.Message)
		m.MarkCrashed(evt.NodeID)

	case protocol.StateProcessCrash:
		slog.Error("Process crash on node", "id", evt.NodeID, "message", evt.Message)

	case protocol.StateDiskFull:
		slog.Error("Disk FULL on node", "id", evt.NodeID, "message", evt.Message)

	case protocol.StateGPUError:
		slog.Error("GPU error on node", "id", evt.NodeID, "message", evt.Message)

	case protocol.StateNetStall:
		slog.Warn("Network stall on node", "id", evt.NodeID, "message", evt.Message)

	case protocol.StateWorkloadDone:
		slog.Info("Workload completed on node", "id", evt.NodeID, "message", evt.Message)

	case protocol.StateWorkloadError:
		slog.Error("Workload error on node", "id", evt.NodeID, "message", evt.Message)

	case protocol.StateNodeStartup:
		slog.Info("Node came online", "id", evt.NodeID, "message", evt.Message)

	case protocol.StateNodeShutdown:
		slog.Info("Node shutting down", "id", evt.NodeID, "message", evt.Message)
		m.MarkUserShutdown(evt.NodeID)

	default:
		slog.Warn("Unknown state event", "id", evt.NodeID, "type", string(evt.Type))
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
		slog.Warn("Node marked CRASHED", "id", id, "circuit_status", m.CircuitStatus(id))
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
					slog.Warn("Node RECOVERING, heartbeat stale", "id", c.id, "stale_for", stale.Round(time.Second))
				}
			case node.Status == StatusRecovering && stale > hardTimeout:
				// Only escalate to CRASHED if we're outside grace period
				if !useGrace && !serverHadIssues {
					node.Status = StatusCrashed
					crashed = append(crashed, c.id)
					slog.Error("Node CRASHED after stale heartbeat", "id", c.id, "stale_for", stale.Round(time.Second))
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
	slog.Warn("Server disconnect recorded", "reason", reason)
}

// ClearServerDisconnect clears the server disconnect record after reconnection.
func (m *Manager) ClearServerDisconnect() {
	m.serverConnectivityMu.Lock()
	m.serverDisconnectedAt = time.Time{}
	m.serverDisconnectReason = ""
	m.serverConnectivityMu.Unlock()
	slog.Info("Server disconnect cleared, normal monitoring resumed")
}

// GetNode returns an independent snapshot. Use Manager methods for mutations.
func (m *Manager) GetNode(id string) *Node {
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	node := m.nodes[id]
	if node == nil {
		return nil
	}
	node.mu.RLock()
	defer node.mu.RUnlock()
	return cloneNodeLocked(node)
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
		out = append(out, cloneNodeLocked(node))
		node.mu.RUnlock()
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
			slog.Error("Stale crash prune DB error", "id", id, "err", err)
		}
	}
	slog.Info("Pruned historical crashed node records", "count", len(ids), "max_age", maxAge)
	return len(ids)
}

// ── Desired State (K8s ReplicaSet) ──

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
		slog.Error("Save desired state error", "err", err)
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
		slog.Error("Load desired state error", "err", err)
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
			slog.Error("Desired state scan error", "err", err)
			continue
		}
		gs.Autoscale = autoscaleInt != 0
		m.groupStates[gs.Group] = &gs
	}
	if err := rows.Err(); err != nil {
		slog.Error("Desired state iteration error", "err", err)
	}

	if len(m.groupStates) == 0 {
		slog.Warn("No desired states loaded, reconciler will not auto-revive nodes")
	} else {
		slog.Info("Loaded group desired states", "count", len(m.groupStates))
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
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	node := m.nodes[id]
	if node == nil {
		return
	}
	node.mu.Lock()
	node.Offering = cloneOffering(o)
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
	cp := cloneOffering(node.Offering)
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
	out := make([]*Node, 0)
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Group == group {
			out = append(out, cloneNodeLocked(node))
		}
		node.mu.RUnlock()
	}
	return out
}

// GroupMetricSnapshot keeps measurement denominators separate from liveness.
type GroupMetricSnapshot struct {
	AliveCount int
	CPUSamples int
	RAMSamples int
	CPUAvg     *float64
	RAMAvg     *float64 // MiB used, matching the heartbeat field
}

func (m *Manager) GroupMetricsSnapshot(group string, now time.Time) GroupMetricSnapshot {
	var out GroupMetricSnapshot
	var cpuSum, ramSum float64
	m.nodesMu.RLock()
	defer m.nodesMu.RUnlock()
	for _, node := range m.nodes {
		node.mu.RLock()
		if node.Group == group && node.Status == StatusAlive {
			out.AliveCount++
			if node.metricAvailableLocked("cpu", now) {
				out.CPUSamples++
				cpuSum += node.CPUUsage
			}
			if node.metricAvailableLocked("ram", now) {
				out.RAMSamples++
				ramSum += node.RAMUsage
			}
		}
		node.mu.RUnlock()
	}
	if out.CPUSamples > 0 && finiteMetric(cpuSum) {
		v := cpuSum / float64(out.CPUSamples)
		out.CPUAvg = &v
	}
	if out.RAMSamples > 0 && finiteMetric(ramSum) {
		v := ramSum / float64(out.RAMSamples)
		out.RAMAvg = &v
	}
	return out
}

// GetGroupMetrics preserves its signature. Incomplete coverage returns NaN so
// comparison-based autoscaling cannot treat unknown nodes as zero load.
// JSON callers use GroupMetricsSnapshot's nullable values instead.
func (m *Manager) GetGroupMetrics(group string) (avgCPU, avgRAM float64, aliveCount int) {
	s := m.GroupMetricsSnapshot(group, time.Now())
	avgCPU, avgRAM, aliveCount = math.NaN(), math.NaN(), s.AliveCount
	if aliveCount > 0 && s.CPUSamples == aliveCount && s.RAMSamples == aliveCount && s.CPUAvg != nil && s.RAMAvg != nil {
		avgCPU, avgRAM = *s.CPUAvg, *s.RAMAvg
	}
	return
}

// RecordMetrics saves a metrics sample for autoscaler analysis.
func (m *Manager) RecordMetrics(group string, avgCPU, avgRAM float64, aliveCount int) {
	if aliveCount <= 0 || !finiteMetric(avgCPU) || !finiteMetric(avgRAM) {
		return
	}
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
		slog.Error("Metrics persist error", "err", err)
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
		slog.Warn("Node QUARANTINED", "id", id, "reason", reason)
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
		slog.Info("Node UNQUARANTINED", "id", id)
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
			out = append(out, cloneNodeLocked(node))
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
			slog.Warn("Node integrity critical, auto-quarantine triggered", "id", id, "integrity_score", score)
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
			slog.Error("Batch persist error", "err", err, "lost_writes", len(batch))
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
			slog.Error("Persist error for job", "job_id", job.id, "err", err)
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
		slog.Error("DB status error", "err", err)
	}
}

func (m *Manager) loadState() {
	rows, err := m.db.Query(`
		SELECT id,node_group,status,platform,distro,arch,
			cpu_usage,ram_usage,ram_total,disk_free,disk_total,
			net_sent,net_recv,load_1,load_5,uptime,last_seen,last_update
		FROM nodes`)
	if err != nil {
		slog.Error("DB load error", "err", err)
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
			slog.Error("Row scan error", "err", err)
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
	slog.Info("Restored nodes from DB", "count", count)
}
