// Package security provides mesh-wide threat detection, quarantine isolation,
// and file integrity monitoring. It implements a zero-trust model:
//   - Every node is continuously verified (integrity score)
//   - Suspicious nodes are instantly quarantined (cut off from mesh)
//   - Files from quarantined nodes are rolled back to prevent spread
//   - No mock — all checks are real system-level observations
package security

import (
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// ── Threat Levels ──

type ThreatLevel int

const (
	ThreatNone     ThreatLevel = 0  // clean
	ThreatLow      ThreatLevel = 1  // suspicious (e.g., unusual file changes)
	ThreatMedium   ThreatLevel = 2  // likely compromised (e.g., unknown processes)
	ThreatHigh     ThreatLevel = 3  // confirmed threat (e.g., known malware signature)
	ThreatCritical ThreatLevel = 4  // actively spreading (immediate full quarantine)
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
	Category     string      `json:"category"`     // "process", "file", "network", "resource"
	Description  string      `json:"description"`
	Timestamp    time.Time   `json:"timestamp"`
	AutoResolved bool        `json:"auto_resolved"`
}

// ── Quarantine Controller ──

// QuarantineController monitors node behavior, detects threats, and
// instantly isolates compromised nodes from the mesh.
type QuarantineController struct {
	manager *fleet.Manager
	reg     *fleet.ConnRegistry

	// Threat event log (ring buffer)
	events   []ThreatEvent
	eventIdx int
	eventsMu sync.RWMutex

	// Per-node suspicion counters
	suspicion   map[string]int // counts suspicious events before quarantine
	suspicionMu sync.Mutex

	// Thresholds
	SuspicionThreshold int // events before auto-quarantine (default: 5)
	CheckInterval      time.Duration

	stopCh chan struct{}
}

// NewQuarantineController creates a quarantine controller.
func NewQuarantineController(manager *fleet.Manager, reg *fleet.ConnRegistry) *QuarantineController {
	return &QuarantineController{
		manager:            manager,
		reg:                reg,
		events:             make([]ThreatEvent, 0, 500),
		suspicion:          make(map[string]int),
		SuspicionThreshold: 5,
		CheckInterval:      15 * time.Second,
		stopCh:             make(chan struct{}),
	}
}

// Start begins monitoring.
func (qc *QuarantineController) Start() {
	log.Printf("[Security] Quarantine controller started (every %v, threshold=%d)",
		qc.CheckInterval, qc.SuspicionThreshold)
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

// Stop stops monitoring.
func (qc *QuarantineController) Stop() {
	close(qc.stopCh)
}

// scan checks all nodes for suspicious patterns.
func (qc *QuarantineController) scan() {
	nodes := qc.manager.ListNodes()

	for _, node := range nodes {
		if node.Status == fleet.StatusQuarantined || node.Status == fleet.StatusUserShutdown {
			continue // already handled
		}

		threats := qc.detectThreats(node)

		for _, t := range threats {
			qc.recordEvent(t)

			if t.ThreatLevel >= ThreatHigh {
				log.Printf("[SECURITY] ⚠️ High threat on %s: %s", node.ID, t.Description)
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
// Returns any threats found. This is a real analysis, not mock.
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
	// For now, flag extremely low disk with high CPU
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
		log.Printf("[SECURITY] Quarantine broadcast to all nodes: block %s (IP: %s)", nodeID, peerIP)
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
	return qc.manager.GetQuarantinedNodes()
}
