// Package secegn implements the Autonomous Security Engine — behavioral anomaly
// detection, quarantine, trust scoring, and adaptive security policies.
//
// Security concepts:
//   - Trust Score: each node/user gets a dynamic trust score (0.0-1.0)
//   - Anomaly Detection: behavioral baselines + deviation scoring
//   - Quarantine: isolate suspicious nodes without manual intervention
//   - Adaptive Policies: security posture tightens when under attack
package secegn

import (
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"
)

// ── Security Events ──

// EventType categorizes security-relevant events.
type EventType string

const (
	EventLoginFailure        EventType = "login_failure"
	EventSuspiciousTraffic   EventType = "suspicious_traffic"
	EventAnomalousCommand    EventType = "anomalous_command"
	EventResourceExhaust     EventType = "resource_exhaustion"
	EventPrivilegeEscalation EventType = "privilege_escalation"
	EventDataExfil           EventType = "data_exfiltration"
	EventPortScan            EventType = "port_scan"
	EventQuarantine          EventType = "quarantine"
	EventUnquarantine        EventType = "unquarantine"
)

// SecurityEvent is a single security-relevant observation.
type SecurityEvent struct {
	ID         string    `json:"id"`
	Type       EventType `json:"type"`
	NodeID     string    `json:"node_id,omitempty"`
	UserLabel  string    `json:"user_label,omitempty"`
	Severity   int       `json:"severity"` // 1-5
	Detail     string    `json:"detail"`
	TrustDelta float64   `json:"trust_delta"` // how much trust changed
	Timestamp  time.Time `json:"timestamp"`
}

// ── Trust Scoring ──

// TrustStore manages dynamic trust scores for nodes and users.
type TrustStore struct {
	mu     sync.RWMutex
	scores map[string]float64         // entity ID → trust score (0.0-1.0)
	events map[string][]SecurityEvent // entity ID → recent events
}

// NewTrustStore creates a trust store with default scores of 0.9.
func NewTrustStore() *TrustStore {
	return &TrustStore{
		scores: make(map[string]float64),
		events: make(map[string][]SecurityEvent),
	}
}

// GetScore returns the trust score for an entity (default 0.9 if unknown).
func (ts *TrustStore) GetScore(entityID string) float64 {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	score, ok := ts.scores[entityID]
	if !ok {
		return 0.9 // trust by default
	}
	return score
}

// RecordEvent logs a security event and adjusts the entity's trust score.
func (ts *TrustStore) RecordEvent(entityID string, event SecurityEvent) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	// Record event
	ts.events[entityID] = append(ts.events[entityID], event)
	if len(ts.events[entityID]) > 100 {
		ts.events[entityID] = ts.events[entityID][len(ts.events[entityID])-100:]
	}

	// Adjust trust score
	currentScore, ok := ts.scores[entityID]
	if !ok {
		currentScore = 0.9
	}

	// Apply trust delta based on event severity
	delta := event.TrustDelta
	if delta == 0 {
		delta = -0.05 * float64(event.Severity) // default penalty
	}

	newScore := math.Max(0, math.Min(1, currentScore+delta))
	ts.scores[entityID] = newScore

	slog.Info("Trust score updated", "entity", entityID, "score_old", currentScore, "score_new", newScore, "event_type", event.Type)
}

// GetHistory returns recent security events for an entity.
func (ts *TrustStore) GetHistory(entityID string, n int) []SecurityEvent {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	events := ts.events[entityID]
	if n > len(events) {
		n = len(events)
	}
	if n <= 0 {
		return nil
	}
	out := make([]SecurityEvent, n)
	copy(out, events[len(events)-n:])
	return out
}

// IsQuarantined checks if an entity has dropped below the quarantine threshold.
func (ts *TrustStore) IsQuarantined(entityID string, threshold float64) bool {
	return ts.GetScore(entityID) < threshold
}

// ── Anomaly Detection ──

// Baseline represents normal behavioral patterns for an entity.
type Baseline struct {
	mu          sync.Mutex
	entityID    string
	commands    map[string]int // command → count
	connections map[string]int // target IP → count
	hours       map[int]int    // hour of day → activity count
	totalEvents int
	lastUpdated time.Time
}

// NewBaseline creates a behavioral baseline.
func NewBaseline(entityID string) *Baseline {
	return &Baseline{
		entityID:    entityID,
		commands:    make(map[string]int),
		connections: make(map[string]int),
		hours:       make(map[int]int),
	}
}

// Observe records a behavior for baseline learning.
func (b *Baseline) Observe(command string, destIP string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if command != "" {
		b.commands[command]++
	}
	if destIP != "" {
		b.connections[destIP]++
	}
	b.hours[time.Now().Hour()]++
	b.totalEvents++
	b.lastUpdated = time.Now()
}

// IsAnomalous checks if a behavior deviates from the baseline.
func (b *Baseline) IsAnomalous(command string, destIP string) (bool, float64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.totalEvents < 5 {
		return false, 0 // not enough data
	}

	anomalyScore := 0.0

	// Check command frequency
	if command != "" {
		count := b.commands[command]
		expected := float64(b.totalEvents) / math.Max(1, float64(len(b.commands)))
		if count > 0 && float64(count) < expected*0.1 {
			anomalyScore += 0.5 // rare command
		}
		if count == 0 && b.totalEvents > 10 {
			anomalyScore += 0.7 // never seen before
		}
	}

	// Check connection target
	if destIP != "" {
		count := b.connections[destIP]
		if count == 0 && b.totalEvents > 5 {
			anomalyScore += 0.5 // new destination
		}
	}

	// Check hour
	hour := time.Now().Hour()
	activityAtHour := b.hours[hour]
	avgActivity := float64(b.totalEvents) / 24.0
	if activityAtHour > 0 && float64(activityAtHour) < avgActivity*0.3 {
		anomalyScore += 0.3 // unusual hour
	}

	return anomalyScore > 0.6, anomalyScore
}

// ── Security Engine ──

// Engine is the autonomous security system.
type Engine struct {
	mu                  sync.RWMutex
	trust               *TrustStore
	baselines           map[string]*Baseline
	quarantineThreshold float64
	onQuarantine        func(entityID string)
	onAlert             func(event SecurityEvent)
}

// NewEngine creates the security engine.
func NewEngine() *Engine {
	return &Engine{
		trust:               NewTrustStore(),
		baselines:           make(map[string]*Baseline),
		quarantineThreshold: 0.3, // below 0.3 trust → quarantined
	}
}

// ObserveBehavior records a behavioral observation for anomaly detection.
func (e *Engine) ObserveBehavior(entityID, command, destIP string) {
	e.mu.Lock()
	bl, ok := e.baselines[entityID]
	if !ok {
		bl = NewBaseline(entityID)
		e.baselines[entityID] = bl
	}
	e.mu.Unlock()

	bl.Observe(command, destIP)

	// Check for anomaly
	isAnomalous, score := bl.IsAnomalous(command, destIP)
	if isAnomalous {
		e.ReportEvent(SecurityEvent{
			ID:         fmt.Sprintf("sec-%x", time.Now().UnixNano()),
			Type:       EventAnomalousCommand,
			NodeID:     entityID,
			Severity:   3,
			Detail:     fmt.Sprintf("Anomalous behavior detected: cmd=%s, dest=%s (score=%.2f)", command, destIP, score),
			TrustDelta: -0.1 * score,
			Timestamp:  time.Now(),
		})
	}
}

// ReportEvent logs a security event and updates trust scores.
func (e *Engine) ReportEvent(event SecurityEvent) {
	entityID := event.NodeID
	if entityID == "" {
		entityID = event.UserLabel
	}
	if entityID == "" {
		return
	}

	e.trust.RecordEvent(entityID, event)

	// Check quarantine
	if e.trust.IsQuarantined(entityID, e.quarantineThreshold) {
		slog.Warn("Entity quarantined", "entity", entityID, "trust_score", e.trust.GetScore(entityID))

		if e.onQuarantine != nil {
			e.onQuarantine(entityID)
		}

		e.trust.RecordEvent(entityID, SecurityEvent{
			ID:         fmt.Sprintf("sec-%x", time.Now().UnixNano()+1),
			Type:       EventQuarantine,
			NodeID:     entityID,
			Severity:   5,
			Detail:     "Automatically quarantined due to low trust score",
			TrustDelta: 0,
			Timestamp:  time.Now(),
		})
	}

	if e.onAlert != nil {
		e.onAlert(event)
	}
}

// GetTrustScore returns the trust score for a node or user.
func (e *Engine) GetTrustScore(entityID string) float64 {
	return e.trust.GetScore(entityID)
}

// GetSecurityHistory returns recent security events.
func (e *Engine) GetSecurityHistory(entityID string, n int) []SecurityEvent {
	return e.trust.GetHistory(entityID, n)
}

// IsQuarantined checks if an entity is under quarantine.
func (e *Engine) IsQuarantined(entityID string) bool {
	return e.trust.IsQuarantined(entityID, e.quarantineThreshold)
}

// OnQuarantine registers a callback when a node is quarantined.
func (e *Engine) OnQuarantine(fn func(entityID string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onQuarantine = fn
}

// OnAlert registers a callback for security events.
func (e *Engine) OnAlert(fn func(event SecurityEvent)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onAlert = fn
}

// SetQuarantineThreshold adjusts sensitivity (default 0.3).
func (e *Engine) SetQuarantineThreshold(t float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.quarantineThreshold = t
}

// Stats returns security engine statistics.
func (e *Engine) Stats() map[string]interface{} {
	e.mu.RLock()
	defer e.mu.RUnlock()

	totalEntities := 0
	quarantinedCount := 0

	// Count from trust store
	if e.trust != nil {
		e.trust.mu.RLock()
		totalEntities = len(e.trust.scores)
		for _, score := range e.trust.scores {
			if score < e.quarantineThreshold {
				quarantinedCount++
			}
		}
		e.trust.mu.RUnlock()
	}

	return map[string]interface{}{
		"trusted_entities":     totalEntities,
		"quarantined":          quarantinedCount,
		"quarantine_threshold": e.quarantineThreshold,
	}
}
