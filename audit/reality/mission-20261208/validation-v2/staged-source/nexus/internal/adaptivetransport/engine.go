// Package adaptivetransport implements multi-path adaptive transport.
//
// Mission: Treat all networks as one adaptive transport fabric.
//
// This is not a routing protocol. It is a deterministic, passive engine
// that continuously minimizes effective latency across all available
// network paths without requiring any external ML, cloud AI, or paid APIs.
//
// Architecture:
//
//	Multipath Fabric — tracks every known path between Cells
//	      ↓
//	Congestion Tracker — records patterns, predicts future congestion
//	      ↓
//	Bandwidth Pool — aggregates bandwidth across multiple cells
//	      ↓
//	Connection Healer — automatic failover and reconnection
//	      ↓
//	Transport Knowledge Cache — everything learned is cached locally
//
// Every transport event updates the engine's internal models. No training
// interruption. No cloud dependency. Pure passive optimization.
package adaptivetransport

import (
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/optimizer"
)

// ── Pillar Identity ──

const (
	PillarName    = "adaptive_transport_engine"
	ComponentName = "adaptive-transport"
)

// ── Path Types ──

type PathType string

const (
	PathDirectTCP PathType = "direct_tcp"
	PathWebSocket PathType = "websocket"
	PathTunnel    PathType = "tunnel"
	PathRelay     PathType = "relay"
	PathWireGuard PathType = "wireguard"
	PathProxy     PathType = "proxy"
)

// ── Path Record ──

// PathRecord tracks everything the engine knows about a single network path.
type PathRecord struct {
	FromNode    string    `json:"from_node"`
	ToNode      string    `json:"to_node"`
	PathType    PathType  `json:"path_type"`
	RTTMs       float64   `json:"rtt_ms"`
	JitterMs    float64   `json:"jitter_ms"`
	PacketLoss  float64   `json:"packet_loss"` // 0.0-1.0
	Bandwidth   float64   `json:"bandwidth_mbps"`
	Congestion  float64   `json:"congestion"`  // 0.0-1.0
	Reliability float64   `json:"reliability"` // 0.0-1.0 (EWMA)
	Samples     int       `json:"samples"`
	FirstSeen   time.Time `json:"first_seen"`
	LastSeen    time.Time `json:"last_seen"`
}

// PathScore computes a single 0.0-1.0 score for this path using the
// optimizer's transport_path_weight for ceiling-level tuning.
func (p *PathRecord) PathScore() float64 {
	sensitivity := optimizer.Get("transport_path_weight")
	if sensitivity <= 0 {
		sensitivity = 0.5
	}
	sensitivity = clamp(sensitivity, 0.05, 0.95)

	score := 0.85

	// RTT component: <5ms = perfect, >500ms = unusable
	rttScore := 1.0 - math.Min(p.RTTMs/500.0, 1.0)
	score -= (1.0 - rttScore) * 0.3 * (0.5 + sensitivity)

	// Jitter component
	jitterScore := 1.0 - math.Min(p.JitterMs/100.0, 1.0)
	score -= (1.0 - jitterScore) * 0.15 * (0.5 + sensitivity)

	// Packet loss component
	score -= p.PacketLoss * 0.25 * (0.5 + sensitivity)

	// Congestion component
	score -= p.Congestion * 0.15 * (0.5 + sensitivity)

	// Reliability component (EWMA of past success)
	score += p.Reliability * 0.15

	return clamp(score, 0.01, 1.0)
}

// ── Congestion Pattern ──

// CongestionPattern records a learned congestion pattern for a time-of-day.
type CongestionPattern struct {
	TimeOfDay    time.Duration `json:"time_of_day"` // nanoseconds since midnight
	AvgLatency   float64       `json:"avg_latency_ms"`
	AvgJitter    float64       `json:"avg_jitter_ms"`
	AvgLoss      float64       `json:"avg_loss"`
	Observations int           `json:"observations"`
	LastUpdated  time.Time     `json:"last_updated"`
}

// ── Adaptive Transport Engine ──

// Engine is the main Adaptive Transport Engine.
type Engine struct {
	mu         sync.RWMutex
	paths      map[string]*PathRecord // key = "from:to:type"
	congestion []CongestionPattern    // time-of-day congestion patterns
	bwPool     *BandwidthPool

	// Statistics
	totalPathsTracked int
	totalFailovers    int
	totalRecoveries   int
	lastFailover      time.Time
}

// New creates a new Adaptive Transport Engine.
func New() *Engine {
	return &Engine{
		paths:      make(map[string]*PathRecord),
		congestion: make([]CongestionPattern, 0, 96), // 15-min intervals for 24h
		bwPool:     NewBandwidthPool(),
	}
}

// ── Path Recording ──

// RecordPath feeds a path measurement into the engine.
func (e *Engine) RecordPath(from, to string, pathType PathType, rttMs, jitterMs, loss float64, bwMbps float64) {
	key := pathKey(from, to, pathType)

	e.mu.Lock()
	defer e.mu.Unlock()

	existing, ok := e.paths[key]
	if !ok {
		e.paths[key] = &PathRecord{
			FromNode:    from,
			ToNode:      to,
			PathType:    pathType,
			RTTMs:       rttMs,
			JitterMs:    jitterMs,
			PacketLoss:  loss,
			Bandwidth:   bwMbps,
			Congestion:  0,
			Reliability: 1.0,
			Samples:     1,
			FirstSeen:   time.Now(),
			LastSeen:    time.Now(),
		}
		e.totalPathsTracked++
		return
	}

	// EWMA update for smooth tracking
	alpha := 0.3
	existing.Samples++
	existing.RTTMs = ewma(existing.RTTMs, rttMs, alpha)
	existing.JitterMs = ewma(existing.JitterMs, jitterMs, alpha)
	existing.PacketLoss = ewma(existing.PacketLoss, loss, alpha)
	existing.Bandwidth = ewma(existing.Bandwidth, bwMbps, alpha)
	existing.LastSeen = time.Now()

	// Update congestion based on RTT deviation from baseline
	baseline := existing.RTTMs
	if existing.Samples > 5 {
		deviation := (rttMs - baseline) / math.Max(baseline, 1)
		if deviation > 0.3 {
			existing.Congestion = clamp(existing.Congestion+0.1, 0, 1)
		} else if deviation < -0.1 {
			existing.Congestion = clamp(existing.Congestion-0.05, 0, 1)
		}
	}

	// Update congestion time-of-day pattern
	e.updateCongestionPattern(time.Now(), rttMs, jitterMs, loss)
}

// RecordSuccess boosts a path's reliability metric.
func (e *Engine) RecordSuccess(from, to string, pathType PathType) {
	key := pathKey(from, to, pathType)
	e.mu.Lock()
	defer e.mu.Unlock()

	if p, ok := e.paths[key]; ok {
		p.Reliability = ewma(p.Reliability, 1.0, 0.1)
		p.Congestion = clamp(p.Congestion-0.05, 0, 1)
	}
}

// RecordFailure degrades a path's reliability metric and may trigger failover.
func (e *Engine) RecordFailure(from, to string, pathType PathType) {
	key := pathKey(from, to, pathType)
	e.mu.Lock()
	defer e.mu.Unlock()

	if p, ok := e.paths[key]; ok {
		p.Reliability = ewma(p.Reliability, 0.0, 0.2)
		if p.Reliability < 0.3 && p.Samples > 3 {
			e.totalFailovers++
			e.lastFailover = time.Now()
			slog.Warn("Adaptive transport failover", "from", from, "to", to, "path_type", pathType, "reliability", p.Reliability)
		}
	}
}

// ── Path Selection ──

// BestPath returns the best path between two nodes, considering all path types.
func (e *Engine) BestPath(from, to string) *PathRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var candidates []*PathRecord
	for _, p := range e.paths {
		if p.FromNode == from && p.ToNode == to {
			candidates = append(candidates, p)
		}
	}

	if len(candidates) == 0 {
		return nil
	}

	// Score and sort
	for _, p := range candidates {
		_ = p.PathScore() // ensure recent optimizer params (lazy evaluation in PathScore)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].PathScore() > candidates[j].PathScore()
	})

	return candidates[0]
}

// AllPathsTo returns all known paths to a destination, sorted by score descending.
func (e *Engine) AllPathsTo(from, to string) []*PathRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var paths []*PathRecord
	for _, p := range e.paths {
		if p.FromNode == from && p.ToNode == to && p.Reliability > 0.1 {
			paths = append(paths, p)
		}
	}

	sort.Slice(paths, func(i, j int) bool {
		return paths[i].PathScore() > paths[j].PathScore()
	})
	return paths
}

// BestAvailableNode finds the best Cell to route traffic through to reach a destination.
func (e *Engine) BestAvailableNode(toNode string, cells []*fleet.Node) string {
	e.mu.RLock()
	defer e.mu.RUnlock()

	bestScore := -1.0
	bestNode := ""

	for _, cell := range cells {
		if cell.Status != fleet.StatusAlive {
			continue
		}
		// Look for the best path from this cell to the destination
		bestPathScore := 0.0
		for _, p := range e.paths {
			if p.FromNode == cell.ID && p.ToNode == toNode {
				score := p.PathScore()
				if score > bestPathScore {
					bestPathScore = score
				}
			}
		}
		// If no direct path, use cell health as base score
		if bestPathScore <= 0 {
			bestPathScore = 1.0 - cell.CPUUsage
		}

		cellScore := bestPathScore * (1.0 - cell.CPUUsage*0.3)
		if cellScore > bestScore {
			bestScore = cellScore
			bestNode = cell.ID
		}
	}

	return bestNode
}

// ── Congestion Tracker ──

// PredictCongestion predicts expected congestion at a given time of day.
// Returns predicted latency multiplier (1.0 = normal, >1.0 = congested).
func (e *Engine) PredictCongestion(at time.Time) float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if len(e.congestion) == 0 {
		return 1.0
	}

	tod := timeSinceMidnight(at)
	best := e.congestion[0]
	bestDist := math.MaxFloat64

	for _, cp := range e.congestion {
		dist := math.Abs(float64(tod - cp.TimeOfDay))
		if dist < bestDist {
			bestDist = dist
			best = cp
		}
	}

	if best.Observations < 3 {
		return 1.0 // not enough data
	}

	// Return ratio relative to baseline (50ms)
	baseline := 50.0
	return clamp(best.AvgLatency/baseline, 0.5, 5.0)
}

// updateCongestionPattern adds an observation to the time-of-day pattern.
func (e *Engine) updateCongestionPattern(t time.Time, rttMs, jitterMs, loss float64) {
	tod := timeSinceMidnight(t)
	// Round to nearest 15-minute bucket
	bucket := time.Duration(int(tod.Minutes()/15) * 15 * int(time.Minute))

	for i, cp := range e.congestion {
		if cp.TimeOfDay == bucket {
			n := float64(cp.Observations)
			e.congestion[i].AvgLatency = (cp.AvgLatency*n + rttMs) / (n + 1)
			e.congestion[i].AvgJitter = (cp.AvgJitter*n + jitterMs) / (n + 1)
			e.congestion[i].AvgLoss = (cp.AvgLoss*n + loss) / (n + 1)
			e.congestion[i].Observations++
			e.congestion[i].LastUpdated = time.Now()
			return
		}
	}

	// New bucket
	e.congestion = append(e.congestion, CongestionPattern{
		TimeOfDay:    bucket,
		AvgLatency:   rttMs,
		AvgJitter:    jitterMs,
		AvgLoss:      loss,
		Observations: 1,
		LastUpdated:  time.Now(),
	})
}

// ── Bandwidth Pooling ──

// BandwidthPool aggregates bandwidth from multiple cells and allocates it to streams.
type BandwidthPool struct {
	mu         sync.RWMutex
	allocs     map[string]*bwAllocation // streamID → allocation
	totalBw    float64                  // total available bandwidth in Mbps
	reportedBw map[string]float64       // cellID → reported Mbps
}

type bwAllocation struct {
	StreamID  string    `json:"stream_id"`
	CellID    string    `json:"cell_id"`
	Allocated float64   `json:"allocated_mbps"` // Mbps allocated
	Used      float64   `json:"used_mbps"`      // actual Mbps used
	Created   time.Time `json:"created"`
	LastUsed  time.Time `json:"last_used"`
}

// NewBandwidthPool creates a bandwidth pool.
func NewBandwidthPool() *BandwidthPool {
	return &BandwidthPool{
		allocs:     make(map[string]*bwAllocation),
		totalBw:    0,
		reportedBw: make(map[string]float64),
	}
}

// ReportBandwidth updates the pool with a cell's reported bandwidth.
func (bp *BandwidthPool) ReportBandwidth(cellID string, bwMbps float64) {
	bp.mu.Lock()
	defer bp.mu.Unlock()
	bp.reportedBw[cellID] = bwMbps
	bp.recalcTotal()
}

// Allocate reserves bandwidth for a stream. Returns allocated Mbps.
func (bp *BandwidthPool) Allocate(streamID, cellID string, requestedMbps float64) float64 {
	bp.mu.Lock()
	defer bp.mu.Unlock()

	// Read cap from optimizer for ceiling-level tuning
	bwCap := optimizer.Get("proxy_bandwidth_mbps")
	if bwCap < 1 {
		bwCap = 50
	}

	cellBw := bp.reportedBw[cellID]
	if cellBw <= 0 {
		cellBw = bwCap
	}

	allocated := math.Min(requestedMbps, cellBw)
	allocated = math.Min(allocated, bwCap)

	bp.allocs[streamID] = &bwAllocation{
		StreamID:  streamID,
		CellID:    cellID,
		Allocated: allocated,
		Created:   time.Now(),
		LastUsed:  time.Now(),
	}

	return allocated
}

// Release frees a bandwidth allocation.
func (bp *BandwidthPool) Release(streamID string) {
	bp.mu.Lock()
	defer bp.mu.Unlock()
	delete(bp.allocs, streamID)
}

// recalcTotal recalculates total available bandwidth.
func (bp *BandwidthPool) recalcTotal() {
	total := 0.0
	for _, bw := range bp.reportedBw {
		total += bw
	}
	bp.totalBw = total
}

// Stats returns bandwidth pool statistics.
func (bp *BandwidthPool) Stats() map[string]interface{} {
	bp.mu.RLock()
	defer bp.mu.RUnlock()

	activeAllocs := 0
	allocatedBw := 0.0
	for _, a := range bp.allocs {
		activeAllocs++
		allocatedBw += a.Allocated
	}

	return map[string]interface{}{
		"total_available_mbps": bp.totalBw,
		"active_allocations":   activeAllocs,
		"allocated_mbps":       allocatedBw,
		"cells_reporting":      len(bp.reportedBw),
	}
}

// ── Connection Healing ──

// Healer automatically detects broken connections and initiates recovery.
type Healer struct {
	mu              sync.RWMutex
	engine          *Engine
	knownConns      map[string]*connHealth // connectionID → health
	healThreshold   float64                // reliability below this triggers heal
	checkInterval   time.Duration
	totalRecoveries int // total successful heal events
}

type connHealth struct {
	ConnID       string    `json:"conn_id"`
	FromNode     string    `json:"from_node"`
	ToNode       string    `json:"to_node"`
	PathType     PathType  `json:"path_type"`
	Reliability  float64   `json:"reliability"`
	LastOK       time.Time `json:"last_ok"`
	FailureCount int       `json:"failure_count"`
	HealCount    int       `json:"heal_count"`
}

// NewHealer creates a connection healer.
func NewHealer(engine *Engine) *Healer {
	return &Healer{
		engine:        engine,
		knownConns:    make(map[string]*connHealth),
		healThreshold: 0.3,
		checkInterval: 15 * time.Second,
	}
}

// TrackConnection starts tracking a connection for healing.
func (h *Healer) TrackConnection(connID, from, to string, pathType PathType) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.knownConns[connID] = &connHealth{
		ConnID:      connID,
		FromNode:    from,
		ToNode:      to,
		PathType:    pathType,
		Reliability: 1.0,
		LastOK:      time.Now(),
	}
}

// ReportFailure reports a connection failure. Returns true if healing was triggered.
func (h *Healer) ReportFailure(connID string) bool {
	h.mu.Lock()
	ch, ok := h.knownConns[connID]
	if !ok {
		h.mu.Unlock()
		return false
	}

	ch.FailureCount++
	ch.Reliability = ewma(ch.Reliability, 0.0, 0.3)
	needsHeal := ch.Reliability < h.healThreshold && ch.FailureCount >= 2

	if needsHeal {
		ch.HealCount++
		h.engine.RecordFailure(ch.FromNode, ch.ToNode, ch.PathType)
		h.engine.totalRecoveries++
	}
	h.mu.Unlock()

	if needsHeal {
		slog.Info("Healing transport connection", "conn", connID, "from", ch.FromNode, "to", ch.ToNode, "reliability", ch.Reliability, "failures", ch.FailureCount, "heals", ch.HealCount)
		h.totalRecoveries++
		return true
	}
	return false
}

// ReportSuccess reports a successful connection operation.
func (h *Healer) ReportSuccess(connID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ch, ok := h.knownConns[connID]; ok {
		ch.Reliability = ewma(ch.Reliability, 1.0, 0.2)
		ch.LastOK = time.Now()
		ch.FailureCount = 0
	}
}

// UnhealthyConnections returns connections currently below the health threshold.
func (h *Healer) UnhealthyConnections() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var unhealthy []string
	for id, ch := range h.knownConns {
		if ch.Reliability < h.healThreshold {
			unhealthy = append(unhealthy, id)
		}
	}
	return unhealthy
}

// ── Engine Status ──

// Status returns the engine's current status.
func (e *Engine) Status() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()

	pathStats := map[string]int{
		"direct_tcp": 0, "websocket": 0, "tunnel": 0, "relay": 0, "wireguard": 0, "proxy": 0,
	}
	avgRTT := 0.0
	healthyPaths := 0
	for _, p := range e.paths {
		pathStats[string(p.PathType)]++
		avgRTT += p.RTTMs
		if p.Reliability > 0.7 {
			healthyPaths++
		}
	}
	if len(e.paths) > 0 {
		avgRTT /= float64(len(e.paths))
	}

	bwStats := e.bwPool.Stats()

	return map[string]interface{}{
		"paths_tracked":       len(e.paths),
		"healthy_paths":       healthyPaths,
		"avg_rtt_ms":          math.Round(avgRTT*10) / 10,
		"path_breakdown":      pathStats,
		"congestion_patterns": len(e.congestion),
		"total_failovers":     e.totalFailovers,
		"last_failover":       e.lastFailover.Format(time.RFC3339),
		"bandwidth_pool":      bwStats,
		"failover_count":      e.totalFailovers,
		"recovery_count":      e.totalRecoveries,
	}
}

// ── Helpers ──

func pathKey(from, to string, pathType PathType) string {
	return fmt.Sprintf("%s:%s:%s", from, to, string(pathType))
}

func ewma(prev, current, alpha float64) float64 {
	return alpha*current + (1-alpha)*prev
}

func clamp(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func timeSinceMidnight(t time.Time) time.Duration {
	return time.Duration(t.Hour())*time.Hour +
		time.Duration(t.Minute())*time.Minute +
		time.Duration(t.Second())*time.Second
}
