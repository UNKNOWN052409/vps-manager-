package fleet

import (
	"database/sql"
	"log"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type NodeStatus string

const (
	StatusAlive        NodeStatus = "ALIVE"
	StatusCrashed      NodeStatus = "CRASHED"
	StatusUserShutdown NodeStatus = "USER_SHUTDOWN"
	StatusUnknown      NodeStatus = "UNKNOWN"
	StatusOverloaded   NodeStatus = "OVERLOADED"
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
	LastSeen   time.Time
	LastUpdate time.Time
	mu         sync.RWMutex
}

// TrafficSummary holds per-node traffic deltas.
type TrafficSummary struct {
	NodeID     string
	NetSent    uint64
	NetRecv    uint64
	SentRate   float64 // bytes/sec (over last interval)
	RecvRate   float64
	Timestamp  time.Time
}

type OverloadRule struct {
	CPUThreshold  float64 // >80%
	RAMThreshold  float64 // >85%
	NetThreshold  uint64  // >100MB delta per heartbeat
	Cooldown      time.Duration
}

var DefaultOverloadRule = OverloadRule{
	CPUThreshold: 80.0,
	RAMThreshold: 85.0,
	NetThreshold: 100 * 1024 * 1024, // 100 MB delta
	Cooldown:     5 * time.Minute,
}

type Manager struct {
	db            *sql.DB
	writeMu       sync.Mutex
	nodesMu       sync.RWMutex
	nodes         map[string]*Node
	stopCh        chan struct{}
	groupsMu      sync.RWMutex
	groups        map[string]map[string]bool // groupName → set of nodeIDs
	traffic       []TrafficSummary
	trafficMu     sync.RWMutex
	overloadRule  OverloadRule
	trafficIdx    int
}

func NewManager(dbPath string) *Manager {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		log.Fatalf("[Fleet] Failed to open DB: %v", err)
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
		log.Fatalf("[Fleet] Schema init: %v", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_nodes_group ON nodes(node_group)`); err != nil {
		log.Printf("[Fleet] Index warn: %v", err)
	}

	m := &Manager{
		db:           db,
		nodes:        make(map[string]*Node),
		groups:       make(map[string]map[string]bool),
		stopCh:       make(chan struct{}),
		overloadRule: DefaultOverloadRule,
		traffic:      make([]TrafficSummary, 0, 1000),
	}
	m.loadState()
	m.rebuildGroups()
	return m
}

func (m *Manager) Stop() {
	close(m.stopCh)
	m.db.Close()
}

// ── Heartbeat (extended with traffic, groups, platform) ──

func (m *Manager) UpdateHeartbeat(id, group, platform, distro, arch string,
	cpu, ram, ramTotal float64, diskFree, diskTotal uint64,
	netSent, netRecv uint64, load1, load5 float64, uptime uint64) {

	now := time.Now()

	m.writeMu.Lock()
	node, exists := m.nodes[id]
	if !exists {
		node = &Node{ID: id}
		m.nodes[id] = node
		log.Printf("[Fleet] New node: %s (group=%s, os=%s/%s)", id, group, platform, arch)
	}
	prevNetSent := node.NetSent
	prevNetRecv := node.NetRecv
	m.writeMu.Unlock()

	node.mu.Lock()
	// Detect overload
	oldStatus := node.Status
	node.LastSeen = now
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

	// Overload detection
	if cpu > m.overloadRule.CPUThreshold &&
		ram/ramTotal*100 > m.overloadRule.RAMThreshold &&
		ramTotal > 0 {
		node.Status = StatusOverloaded
	} else if cpu > m.overloadRule.CPUThreshold &&
		(netSent+netRecv) > m.overloadRule.NetThreshold {
		node.Status = StatusOverloaded
	}

	newStatus := node.Status
	node.mu.Unlock()

	// Track traffic
	m.trackTraffic(id, netSent, netRecv, prevNetSent, prevNetRecv, now)

	// Persist
	go m.persistNode(id, group, platform, distro, arch, string(newStatus),
		cpu, ram, ramTotal, diskFree, diskTotal, netSent, netRecv,
		load1, load5, uptime, now)

	if oldStatus == StatusCrashed || oldStatus == StatusUnknown {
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

func (m *Manager) rebuildGroups() {
	m.groupsMu.Lock()
	defer m.groupsMu.Unlock()
	m.groups = make(map[string]map[string]bool)
	for id, node := range m.nodes {
		node.mu.RLock()
		g := node.Group
		node.mu.RUnlock()
		if g == "" {
			g = "default"
		}
		if m.groups[g] == nil {
			m.groups[g] = make(map[string]bool)
		}
		m.groups[g][id] = true
	}
}

// GetGroups returns group names and their node counts.
func (m *Manager) GetGroups() map[string]int {
	m.groupsMu.RLock()
	defer m.groupsMu.RUnlock()
	out := make(map[string]int, len(m.groups))
	for name, ids := range m.groups {
		out[name] = len(ids)
	}
	return out
}

// GetGroupNodes returns all node IDs in a group.
func (m *Manager) GetGroupNodes(group string) []string {
	m.groupsMu.RLock()
	defer m.groupsMu.RUnlock()
	ids := m.groups[group]
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	return out
}

// ── Status / State ──

func (m *Manager) MarkUserShutdown(id string) {
	m.writeMu.Lock()
	node := m.nodes[id]
	m.writeMu.Unlock()
	if node == nil {
		return
	}
	node.mu.Lock()
	node.Status = StatusUserShutdown
	node.mu.Unlock()
	log.Printf("[Fleet] Node %s user-shutdown", id)
	go m.updateNodeStatus(id, string(StatusUserShutdown))
}

func (m *Manager) MarkCrashed(id string) bool {
	m.writeMu.Lock()
	node := m.nodes[id]
	m.writeMu.Unlock()
	if node == nil {
		return false
	}
	node.mu.Lock()
	if node.Status == StatusAlive || node.Status == StatusOverloaded {
		node.Status = StatusCrashed
		node.mu.Unlock()
		log.Printf("[Fleet] Node %s marked CRASHED", id)
		go m.updateNodeStatus(id, string(StatusCrashed))
		return true
	}
	node.mu.Unlock()
	return false
}

func (m *Manager) MonitorNodes(timeout time.Duration, onCrash func(string)) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		type candidate struct{ id string }
		var candidates []candidate

		m.nodesMu.RLock()
		now := time.Now()
		for _, node := range m.nodes {
			node.mu.RLock()
			if (node.Status == StatusAlive || node.Status == StatusOverloaded) &&
				now.Sub(node.LastSeen) > timeout {
				candidates = append(candidates, candidate{id: node.ID})
			}
			node.mu.RUnlock()
		}
		m.nodesMu.RUnlock()

		if len(candidates) == 0 {
			continue
		}

		var crashed []string
		m.writeMu.Lock()
		for _, c := range candidates {
			node := m.nodes[c.id]
			if node == nil {
				continue
			}
			node.mu.Lock()
			if (node.Status == StatusAlive || node.Status == StatusOverloaded) &&
				time.Since(node.LastSeen) > timeout {
				node.Status = StatusCrashed
				crashed = append(crashed, c.id)
				log.Printf("[Fleet] ALERT: Node %s CRASHED", c.id)
			}
			node.mu.Unlock()
		}
		m.writeMu.Unlock()

		for _, id := range crashed {
			go m.updateNodeStatus(id, string(StatusCrashed))
			onCrash(id)
		}
	}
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
		}
		node.mu.RUnlock()
		out = append(out, cp)
	}
	return out
}

// ── Persistence ──

func (m *Manager) persistNode(id, group, platform, distro, arch, status string,
	cpu, ram, ramTotal float64, diskFree, diskTotal uint64,
	netSent, netRecv uint64, load1, load5 float64, uptime uint64, seen time.Time) {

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
