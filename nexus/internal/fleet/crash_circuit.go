package fleet

import (
	"log"
	"time"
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

// RecordCrash records a crash for the circuit breaker. Returns true if the circuit
// was opened as a result of this crash.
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
