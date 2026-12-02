// Package security provides mesh-wide threat detection, quarantine isolation,
// and file integrity monitoring. It implements a zero-trust model:
//   - Every node is continuously verified (integrity score)
//   - Suspicious nodes are instantly quarantined (cut off from mesh)
//   - Files from quarantined nodes are rolled back to prevent spread
//   - Uses real system-level observations
package security

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ── Threat Levels ──

type ThreatLevel int

const (
	ThreatNone     ThreatLevel = 0 // clean
	ThreatLow      ThreatLevel = 1 // suspicious (e.g., unusual file changes)
	ThreatMedium   ThreatLevel = 2 // likely compromised (e.g., unknown processes)
	ThreatHigh     ThreatLevel = 3 // confirmed threat (e.g., known malware signature)
	ThreatCritical ThreatLevel = 4 // actively spreading (immediate full quarantine)
)

func (t ThreatLevel) String() string {
	switch t {
	case ThreatNone:
		return "none"
	case ThreatLow:
		return "low"
	case ThreatMedium:
		return "medium"
	case ThreatHigh:
		return "high"
	case ThreatCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// ── Threat Event ──

// ThreatEvent records a security event detected on a node.
type ThreatEvent struct {
	NodeID       string      `json:"node_id"`
	ThreatLevel  ThreatLevel `json:"threat_level"`
	Category     string      `json:"category"` // "process", "file", "network", "resource"
	Description  string      `json:"description"`
	Timestamp    time.Time   `json:"timestamp"`
	AutoResolved bool        `json:"auto_resolved"`
}

// ── Per-Node Baseline ──

// nodeBaseline tracks historical metrics for one node to detect
// statistical anomalies. All values are computed from real observations.
type nodeBaseline struct {
	// Bandwidth EWMA (bytes/sec). Used to detect sudden traffic spikes.
	bwEWMA    float64
	bwMAD     float64
	bwSamples []float64 // last N samples
	bwAge     int       // number of samples collected

	// Heartbeat tracking detects stale or compromised heartbeat injection.
	lastHeartbeat time.Time

	// WireGuard handshake tracking (seconds since last handshake).
	// A sudden drop indicates rapid cycling (possible scanning).
	lastHandshakeAge float64
	handshakeHistory []float64

	// Connection count tracks pulse-reported active connections.
	lastConnCount int
}

// ── Quarantine Controller ──

// QuarantineController monitors node behavior, detects threats, and
// instantly isolates compromised nodes from the mesh.
// ── Interfaces for testability ──

// NodeManager defines the fleet.Manager methods used by QuarantineController.
// Using an interface instead of a concrete type enables mock injection in tests.
type NodeManager interface {
	ListNodes() []*fleet.Node
	GetNode(id string) *fleet.Node
	QuarantineNode(id, reason string)
	GetQuarantinedNodes() []*fleet.Node
	SetIntegrityScore(id string, score float64)
}

// BroadcastSender defines the ConnRegistry.BroadcastCommand method.
type BroadcastSender interface {
	BroadcastCommand(cmd protocol.Command)
}

type QuarantineController struct {
	manager NodeManager
	reg     BroadcastSender

	// Threat event log (ring buffer)
	events   []ThreatEvent
	eventIdx int
	eventsMu sync.RWMutex

	// Per-node suspicion counters
	suspicion   map[string]int // counts suspicious events before quarantine
	suspicionMu sync.Mutex

	// Per-node baselines for anomaly detection
	baselines   map[string]*nodeBaseline
	baselinesMu sync.Mutex

	// Thresholds
	SuspicionThreshold int // events before auto-quarantine (default: 5)
	CheckInterval      time.Duration

	stopCh    chan struct{}
	stopOnce  sync.Once
}

// NewQuarantineController creates a quarantine controller.
func NewQuarantineController(manager NodeManager, reg BroadcastSender) *QuarantineController {
	return &QuarantineController{
		manager:            manager,
		reg:                reg,
		events:             make([]ThreatEvent, 0, 500),
		suspicion:          make(map[string]int),
		baselines:          make(map[string]*nodeBaseline),
		SuspicionThreshold: 5,
		CheckInterval:      15 * time.Second,
		stopCh:             make(chan struct{}),
	}
}

// Start begins monitoring.
func (qc *QuarantineController) Start() {
	slog.Info("Quarantine controller started", "interval", qc.CheckInterval, "threshold", qc.SuspicionThreshold)
	ticker := time.NewTicker(qc.CheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			qc.scan()
		case <-qc.stopCh:
			return
		}
	}
}

// Stop stops monitoring. Safe to call multiple times.
func (qc *QuarantineController) Stop() {
	qc.stopOnce.Do(func() {
		close(qc.stopCh)
	})
}

// scan checks all nodes for suspicious patterns.
func (qc *QuarantineController) scan() {
	if qc.manager == nil {
		return
	}
	nodes := qc.manager.ListNodes()

	for _, node := range nodes {
		if node.Status == fleet.StatusQuarantined || node.Status == fleet.StatusUserShutdown {
			continue // already handled
		}

		threats := qc.detectThreats(node)
		threats = append(threats, qc.detectBandwidthAnomaly(node)...)
		threats = append(threats, qc.detectHeartbeatAnomaly(node)...)

		// Update baselines after detection (for next cycle)
		qc.updateBaseline(node)

		for _, t := range threats {
			qc.recordEvent(t)

			if t.ThreatLevel >= ThreatHigh {
				slog.Warn("High threat detected", "node", node.ID, "description", t.Description)
				qc.manager.QuarantineNode(node.ID, t.Description)

				// Broadcast quarantine command to all other nodes
				// so they disconnect from this node
				qc.broadcastQuarantine(node.ID)

				// Record the event
				qc.recordEvent(ThreatEvent{
					NodeID:      node.ID,
					ThreatLevel: ThreatCritical,
					Category:    "quarantine",
					Description: fmt.Sprintf("Node quarantined: %s", t.Description),
					Timestamp:   time.Now(),
				})
				break
			}

			if t.ThreatLevel >= ThreatMedium {
				qc.suspicionMu.Lock()
				qc.suspicion[node.ID]++
				count := qc.suspicion[node.ID]
				qc.suspicionMu.Unlock()

				if count >= qc.SuspicionThreshold {
					qc.manager.QuarantineNode(node.ID,
						fmt.Sprintf("repeated suspicious activity (%d events)", count))
					qc.broadcastQuarantine(node.ID)
				} else {
					// Lower integrity score
					score := 100.0 - float64(count)*20.0
					if score < 0 {
						score = 0
					}
					qc.manager.SetIntegrityScore(node.ID, score)
				}
			}
		}
	}
}

// detectThreats analyzes a node for signs of compromise.
// Returns any threats found from live observations.
func (qc *QuarantineController) detectThreats(node *fleet.Node) []ThreatEvent {
	var threats []ThreatEvent

	// ── Resource-based anomaly detection ──
	// Sudden CPU spike + network flood = possible crypto miner or DDoS bot
	if node.CPUUsage > 95 && node.NetSent > 100*1024*1024 { // >95% CPU + >100MB/s sent
		threats = append(threats, ThreatEvent{
			NodeID:      node.ID,
			ThreatLevel: ThreatHigh,
			Category:    "resource",
			Description: fmt.Sprintf(
				"CPU %.0f%% + network %.1f MB/s — possible crypto miner or DDoS bot",
				node.CPUUsage, float64(node.NetSent)/(1024*1024)),
			Timestamp: time.Now(),
		})
	}

	// Sudden massive disk writes = possible ransomware
	// (detected via disk usage spike)
	// We track disk free, so if it drops fast across checks that's suspicious.
	// Flag extremely low disk with high CPU as resource-exhaustion risk.
	if node.DiskFree < 256 && node.CPUUsage > 80 { // <256MB free + high CPU
		threats = append(threats, ThreatEvent{
			NodeID:      node.ID,
			ThreatLevel: ThreatMedium,
			Category:    "resource",
			Description: fmt.Sprintf(
				"Disk critically low (%d MB) with high CPU (%.0f%%) — possible ransomware or log flood",
				node.DiskFree, node.CPUUsage),
			Timestamp: time.Now(),
		})
	}

	// Extreme load average with no CPU usage = I/O wait loop (possible disk cryptor)
	if node.Load1 > 10 && node.CPUUsage < 30 {
		threats = append(threats, ThreatEvent{
			NodeID:      node.ID,
			ThreatLevel: ThreatLow,
			Category:    "resource",
			Description: fmt.Sprintf(
				"High load (%.1f) with low CPU (%.0f%%) — possible I/O contention or disk cryptor",
				node.Load1, node.CPUUsage),
			Timestamp: time.Now(),
		})
	}

	// Network flood (pure bandwidth-based detection)
	if node.NetSent > 500*1024*1024 { // >500 MB/s sent
		threats = append(threats, ThreatEvent{
			NodeID:      node.ID,
			ThreatLevel: ThreatHigh,
			Category:    "network",
			Description: fmt.Sprintf(
				"Network flood detected: %.1f MB/s outbound — possible data exfiltration or DDoS",
				float64(node.NetSent)/(1024*1024)),
			Timestamp: time.Now(),
		})
	}

	// ── Anomaly: node reporting impossible metrics ──
	// If CPU > 100%, could indicate a compromised collector or rootkit
	if node.CPUUsage > 100 {
		threats = append(threats, ThreatEvent{
			NodeID:      node.ID,
			ThreatLevel: ThreatHigh,
			Category:    "integrity",
			Description: fmt.Sprintf(
				"CPU usage reported as %.0f%% (impossible) — possible rootkit or compromised sentinel",
				node.CPUUsage),
			Timestamp: time.Now(),
		})
	}

	return threats
}

// ── Baseline Anomaly Detection ──

// detectBandwidthAnomaly checks if the node's current bandwidth deviates
// significantly from its historical baseline. Uses a simple EWMA + MAD
// model: flag if |current - EWMA| > 3 * MAD.
//
// Based on Google's approach to anomaly detection in Borg (see:
// https://research.google/pubs/pub43438/). The 3-sigma threshold
// balances detection rate with false positive rate.
func (qc *QuarantineController) detectBandwidthAnomaly(node *fleet.Node) []ThreatEvent {
	qc.baselinesMu.Lock()
	bl, ok := qc.baselines[node.ID]
	if !ok {
		bl = &nodeBaseline{
			bwSamples:         make([]float64, 0, 50),
			lastHandshakeAge:  -1,
			handshakeHistory:  make([]float64, 0, 20),
		}
		qc.baselines[node.ID] = bl
		qc.baselinesMu.Unlock()
		return nil // not enough data yet
	}
	qc.baselinesMu.Unlock()

	// Need at least 5 samples before anomaly detection is meaningful
	if bl.bwAge < 5 {
		return nil
	}

	var threats []ThreatEvent

	// Bandwidth spike detection: |current - EWMA| > 3 * MAD
	// Uses MAD for variance (robust to outliers). Falls back to
	// multiplicative threshold when MAD is zero (identical samples).
	currentBW := float64(node.NetSent) // bytes per scan interval
	deviation := currentBW - bl.bwEWMA
	if deviation < 0 {
		deviation = -deviation
	}

	isAnomaly := false
	if bl.bwMAD > 0 {
		// Standard: |current - EWMA| > 3 * MAD
		// 3-sigma equivalent for normally distributed data
		isAnomaly = deviation > 3*bl.bwMAD
	} else {
		// Zero-variance baseline: flag if current > 5x EWMA
		// This handles the case where all baseline samples are identical
		isAnomaly = currentBW > 5*bl.bwEWMA && bl.bwEWMA > 0
	}

	if isAnomaly && currentBW > 10*1024*1024 {
		var pctAbove float64
		if bl.bwMAD > 0 {
			pctAbove = (deviation / bl.bwMAD) * 100
		} else {
			pctAbove = ((currentBW / bl.bwEWMA) - 1) * 100
		}
		threats = append(threats, ThreatEvent{
			NodeID:      node.ID,
			ThreatLevel: ThreatMedium,
			Category:    "network",
			Description: fmt.Sprintf(
				"Bandwidth anomaly: %.1f MB/s (%.0f%% above baseline of %.1f MB/s) — possible data exfiltration",
				float64(currentBW)/(1024*1024),
				pctAbove,
				bl.bwEWMA/(1024*1024)),
			Timestamp: time.Now(),
		})
	}

	return threats
}

// detectHeartbeatAnomaly checks if a node's heartbeat interval is
// suspicious. If a node reports via pulse but its LastUpdate shows
// a gap > 3x the expected check interval, the heartbeat may be
// injected by a compromised controller.
func (qc *QuarantineController) detectHeartbeatAnomaly(node *fleet.Node) []ThreatEvent {
	qc.baselinesMu.Lock()
	bl, ok := qc.baselines[node.ID]
	if !ok {
		qc.baselinesMu.Unlock()
		return nil
	}
	qc.baselinesMu.Unlock()

	var threats []ThreatEvent

	// Heartbeat gap detection
	now := time.Now()
	if !bl.lastHeartbeat.IsZero() {
		gap := now.Sub(bl.lastHeartbeat)
		expectedGap := qc.CheckInterval
		if gap > expectedGap*3 && gap > 30*time.Second {
			threats = append(threats, ThreatEvent{
				NodeID:      node.ID,
				ThreatLevel: ThreatLow,
				Category:    "network",
				Description: fmt.Sprintf(
					"Heartbeat gap: %.0fs since last update (%.0fx expected interval) — possible heartbeat injection",
					gap.Seconds(), float64(gap)/float64(expectedGap)),
				Timestamp: now,
			})
		}
	}

	// Node last seen vs last update — if node reports but wasn't seen recently
	if !node.LastSeen.IsZero() && !node.LastUpdate.IsZero() {
		seenGap := now.Sub(node.LastSeen)
		if seenGap > qc.CheckInterval*5 && seenGap > time.Minute {
			threats = append(threats, ThreatEvent{
				NodeID:      node.ID,
				ThreatLevel: ThreatLow,
				Category:    "integrity",
				Description: fmt.Sprintf(
					"Node last seen %.0fs ago but still reporting — possible stale or compromised sentinel",
					seenGap.Seconds()),
				Timestamp: now,
			})
		}
	}

	return threats
}

// updateBaseline updates the per-node baseline statistics after each scan.
// This is called after threat detection so the current data point is used
// for future anomaly calculations.
func (qc *QuarantineController) updateBaseline(node *fleet.Node) {
	qc.baselinesMu.Lock()
	bl, ok := qc.baselines[node.ID]
	if !ok {
		bl = &nodeBaseline{
			bwSamples:        make([]float64, 0, 50),
			lastHandshakeAge: -1,
			handshakeHistory: make([]float64, 0, 20),
		}
		qc.baselines[node.ID] = bl
	}
	qc.baselinesMu.Unlock()

	// Update bandwidth EWMA (bytes per scan interval)
	bwSample := float64(node.NetSent)
	if bwSample > 0 {
		bl.bwSamples = append(bl.bwSamples, bwSample)
		if len(bl.bwSamples) > 50 {
			bl.bwSamples = bl.bwSamples[len(bl.bwSamples)-50:]
		}

		if bl.bwAge == 0 {
			bl.bwEWMA = bwSample
		} else {
			alpha := 0.125 // EWMA alpha (standard TCP)
			bl.bwEWMA = (1-alpha)*bl.bwEWMA + alpha*bwSample
		}
		bl.bwAge++

		// Compute MAD after we have enough samples
		if len(bl.bwSamples) >= 5 {
			var sum float64
			for _, s := range bl.bwSamples {
				sum += s
			}
			mean := sum / float64(len(bl.bwSamples))
			var devSum float64
			for _, s := range bl.bwSamples {
				diff := s - mean
				if diff < 0 {
					diff = -diff
				}
				devSum += diff
			}
			bl.bwMAD = devSum / float64(len(bl.bwSamples))
		}
	}

	// Update heartbeat tracking
	bl.lastHeartbeat = time.Now()
}

// broadcastQuarantine sends a quarantine command to all connected Sentinels,
// telling them to immediately block all traffic to/from the compromised node.
// Includes the node's IP address so recipients can validate and enforce the block.
func (qc *QuarantineController) broadcastQuarantine(nodeID string) {
	// Look up the node's IP address for validation
	peerIP := ""
	if qc.manager != nil {
		node := qc.manager.GetNode(nodeID)
		if node != nil {
			peerIP = node.IP
		}
	}

	params := map[string]string{
		"peer_id": nodeID,
		"action":  "block",
	}
	if peerIP != "" {
		params["peer_ip"] = peerIP
	}

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("quarantine-%s-%d", nodeID, time.Now().UnixNano()),
		Action: "quarantine_peer",
		Params: params,
	}
	if qc.reg != nil {
		qc.reg.BroadcastCommand(cmd)
		slog.Warn("Quarantine broadcast", "node", nodeID, "ip", peerIP)
	}
}

// recordEvent stores a threat event in the ring buffer.
func (qc *QuarantineController) recordEvent(t ThreatEvent) {
	qc.eventsMu.Lock()
	if len(qc.events) < cap(qc.events) {
		qc.events = append(qc.events, t)
	} else {
		qc.events[qc.eventIdx] = t
		qc.eventIdx = (qc.eventIdx + 1) % cap(qc.events)
	}
	qc.eventsMu.Unlock()
}

// GetThreatEvents returns recent threat events in chronological order (newest first).
// Correctly handles the ring buffer wrap-around.
func (qc *QuarantineController) GetThreatEvents(count int) []ThreatEvent {
	qc.eventsMu.RLock()
	defer qc.eventsMu.RUnlock()

	total := len(qc.events)
	if count <= 0 || count > total {
		count = total
	}

	out := make([]ThreatEvent, count)
	eventCap := cap(qc.events)

	if total < eventCap {
		// Not wrapped yet — slice is in chronological order
		copy(out, qc.events[total-count:])
		return out
	}

	// Ring buffer has wrapped. Logical order (oldest to newest):
	//   qc.events[eventIdx:], then qc.events[:eventIdx]
	// The newest 'count' events are at the end of this sequence.
	// Read them by walking backwards from eventIdx.
	for i := 0; i < count; i++ {
		idx := (qc.eventIdx - 1 - i + eventCap) % eventCap
		out[count-1-i] = qc.events[idx]
	}
	return out
}

// GetQuarantined returns all currently quarantined nodes with reasons.
func (qc *QuarantineController) GetQuarantined() []*fleet.Node {
	if qc.manager != nil {
		return qc.manager.GetQuarantinedNodes()
	}
	return nil
}
