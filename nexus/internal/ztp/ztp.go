// Package ztp implements Zero-Touch Operations — fully autonomous infrastructure
// management that ties together healing, autoscaling, prediction, security, and
// optimization into a single self-driving loop.
//
// Zero-Touch means:
//   - Self-healing: failures detected and repaired without human intervention
//   - Self-scaling: capacity adjusts to demand predictively
//   - Self-securing: anomalies detected and quarantined automatically
//   - Self-optimizing: resources allocated for max efficiency
//   - Self-updating: runtime upgrades with zero downtime
//
// The ZTP controller runs a continuous Observe→Analyze→Decide→Act→Validate loop
// across all subsystems.
package ztp

import (
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// ── Health Metrics ──

// HealthScore aggregates the overall health of the system (0-100).
type HealthScore struct {
	Overall float64 `json:"overall"` // 0-100, 100=perfect
	// Sub-scores
	Compute     float64 `json:"compute"`
	Network     float64 `json:"network"`
	Storage     float64 `json:"storage"`
	Security    float64 `json:"security"`
	Reliability float64 `json:"reliability"`
	Performance float64 `json:"performance"`
	// Details
	Message   string    `json:"message"`
	Timestamp time.Time `json:"timestamp"`
}

// ── ZTP Event ──

// Event records a zero-touch operation action taken by the system.
type Event struct {
	ID          string     `json:"id"`
	Type        string     `json:"type"` // "heal", "scale", "secure", "optimize", "update", "backup"
	Action      string     `json:"action"`
	Description string     `json:"description"`
	Status      string     `json:"status"`   // "initiated", "in_progress", "completed", "failed"
	Severity    string     `json:"severity"` // "info", "warning", "critical"
	NodeID      string     `json:"node_id,omitempty"`
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	DurationMs  int64      `json:"duration_ms,omitempty"`
	Result      string     `json:"result,omitempty"`
}

// ── Auto-Remediation Policy ──

// RemediationPolicy defines how the system should respond to issues.
type RemediationPolicy struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Enabled     bool    `json:"enabled"`
	Action      string  `json:"action"`       // "restart", "migrate", "scale", "quarantine", "notify", "backup"
	Trigger     string  `json:"trigger"`      // "node_failure", "high_cpu", "anomaly", "disk_full", "oom"
	Threshold   float64 `json:"threshold"`    // trigger threshold (0-100)
	Cooldown    string  `json:"cooldown"`     // minimum time between actions
	AutoApprove bool    `json:"auto_approve"` // execute without human approval
}

// DefaultRemediationPolicies returns a sensible set of remediation policies.
func DefaultRemediationPolicies() []RemediationPolicy {
	return []RemediationPolicy{
		{Name: "node-failure-restart", Description: "Restart failed nodes automatically", Enabled: true, Action: "restart", Trigger: "node_failure", Threshold: 80, Cooldown: "5m", AutoApprove: true},
		{Name: "high-cpu-migrate", Description: "Migrate workloads from overloaded nodes", Enabled: true, Action: "migrate", Trigger: "high_cpu", Threshold: 85, Cooldown: "2m", AutoApprove: true},
		{Name: "oom-migrate", Description: "Migrate before OOM kills the workload", Enabled: true, Action: "migrate", Trigger: "oom", Threshold: 75, Cooldown: "2m", AutoApprove: true},
		{Name: "disk-full-cleanup", Description: "Auto-cleanup disk when full", Enabled: true, Action: "cleanup", Trigger: "disk_full", Threshold: 85, Cooldown: "10m", AutoApprove: true},
		{Name: "anomaly-quarantine", Description: "Quarantine nodes with anomalous behavior", Enabled: true, Action: "quarantine", Trigger: "anomaly", Threshold: 70, Cooldown: "15m", AutoApprove: true},
		{Name: "auto-backup", Description: "Periodic backup of critical state", Enabled: true, Action: "backup", Trigger: "schedule", Threshold: 0, Cooldown: "1h", AutoApprove: true},
		{Name: "auto-update", Description: "Apply runtime updates in maintenance window", Enabled: false, Action: "update", Trigger: "schedule", Threshold: 0, Cooldown: "24h", AutoApprove: false},
	}
}

// ── Controller ──

// Controller runs the zero-touch operations loop.
type Controller struct {
	mu       sync.RWMutex
	policies []RemediationPolicy
	events   []Event
	health   *HealthScore

	// Callbacks for external system actions
	onRestart    func(nodeID string) error
	onMigrate    func(workloadID, fromNode, toNode string) error
	onScale      func(group string, delta int) error
	onQuarantine func(nodeID string) error
	onCleanup    func(nodeID string) error
	onBackup     func() error
	onUpdate     func() error
	onNotify     func(severity, message string)

	// targetResolver picks the real nodes a remediation acts on:
	// (source/affected node, destination node, whether eligible nodes exist).
	// Without it, node-targeted actions are skipped with an honest event
	// instead of firing against invented node IDs.
	targetResolver func() (source, dest string, ok bool)

	// Internal state
	lastActions  map[string]time.Time // policy name → last action time
	totalActions int
	loopRunning  bool
	loopInterval time.Duration
}

// NewController creates a zero-touch operations controller.
func NewController() *Controller {
	return &Controller{
		policies:     DefaultRemediationPolicies(),
		events:       make([]Event, 0, 1000),
		health:       &HealthScore{Overall: 100, Timestamp: time.Now(), Message: "initializing"},
		lastActions:  make(map[string]time.Time),
		loopInterval: 30 * time.Second,
	}
}

// ── Callback Registration ──

// OnRestart registers a handler for node restart.
// SetTargetResolver installs the real node selector used by node-targeted
// remediation actions (restart/migrate/quarantine/cleanup).
func (c *Controller) SetTargetResolver(fn func() (source, dest string, ok bool)) { c.targetResolver = fn }

func (c *Controller) OnRestart(fn func(nodeID string) error) { c.onRestart = fn }

// OnMigrate registers a handler for workload migration.
func (c *Controller) OnMigrate(fn func(workloadID, fromNode, toNode string) error) { c.onMigrate = fn }

// OnScale registers a handler for scaling.
func (c *Controller) OnScale(fn func(group string, delta int) error) { c.onScale = fn }

// OnQuarantine registers a handler for quarantining.
func (c *Controller) OnQuarantine(fn func(nodeID string) error) { c.onQuarantine = fn }

// OnCleanup registers a handler for disk cleanup.
func (c *Controller) OnCleanup(fn func(nodeID string) error) { c.onCleanup = fn }

// OnBackup registers a handler for backups.
func (c *Controller) OnBackup(fn func() error) { c.onBackup = fn }

// OnUpdate registers a handler for self-updates.
func (c *Controller) OnUpdate(fn func() error) { c.onUpdate = fn }

// OnNotify registers a handler for notifications.
func (c *Controller) OnNotify(fn func(severity, message string)) { c.onNotify = fn }

// ── Policy Management ──

// SetPolicies replaces the current remediation policies.
func (c *Controller) SetPolicies(policies []RemediationPolicy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.policies = policies
}

// GetPolicies returns current policies.
func (c *Controller) GetPolicies() []RemediationPolicy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]RemediationPolicy, len(c.policies))
	copy(out, c.policies)
	return out
}

// EnablePolicy enables or disables a policy by name.
func (c *Controller) EnablePolicy(name string, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.policies {
		if c.policies[i].Name == name {
			c.policies[i].Enabled = enabled
			return nil
		}
	}
	return fmt.Errorf("policy %q not found", name)
}

// ── Health Reporting ──

// UpdateHealth sets the current health assessment.
func (c *Controller) UpdateHealth(compute, network, storage, security, reliability, performance float64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.health = &HealthScore{
		Overall:     (compute + network + storage + security + reliability + performance) / 6,
		Compute:     compute,
		Network:     network,
		Storage:     storage,
		Security:    security,
		Reliability: reliability,
		Performance: performance,
		Timestamp:   time.Now(),
	}
}

// GetHealth returns the latest health score.
func (c *Controller) GetHealth() *HealthScore {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.health
}

// ── Event Logging ──

// recordEvent logs a zero-touch operation event.
func (c *Controller) recordEvent(eventType, action, description, status, severity, nodeID string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	e := Event{
		ID:          fmt.Sprintf("ztp-%d-%d", time.Now().UnixNano(), len(c.events)),
		Type:        eventType,
		Action:      action,
		Description: description,
		Status:      status,
		Severity:    severity,
		NodeID:      nodeID,
		StartedAt:   time.Now(),
	}
	c.events = append(c.events, e)
	c.totalActions++

	// Keep last 1000 events
	if len(c.events) > 1000 {
		c.events = c.events[len(c.events)-1000:]
	}

	slog.Info("ZTP event", "type", eventType, "action", action, "description", description, "status", status)

	// Notify if callback registered
	if c.onNotify != nil && severity == "critical" {
		go c.onNotify(severity, fmt.Sprintf("[ZTP] %s: %s", action, description))
	}
}

// completeEvent marks the most recent matching event as completed.
func (c *Controller) completeEvent(eventType, action string, result string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.events) - 1; i >= 0; i-- {
		if c.events[i].Type == eventType && c.events[i].Action == action && c.events[i].Status == "initiated" {
			now := time.Now()
			c.events[i].Status = "completed"
			c.events[i].CompletedAt = &now
			c.events[i].DurationMs = now.Sub(c.events[i].StartedAt).Milliseconds()
			c.events[i].Result = result
			return
		}
	}
}

// GetEvents returns recent events.
func (c *Controller) GetEvents(limit int) []Event {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if limit <= 0 || limit > len(c.events) {
		limit = len(c.events)
	}
	out := make([]Event, limit)
	copy(out, c.events[len(c.events)-limit:])
	return out
}

// ── Main Loop ──

// Start begins the autonomous operations loop.
func (c *Controller) Start() {
	c.mu.Lock()
	if c.loopRunning {
		c.mu.Unlock()
		return
	}
	c.loopRunning = true
	c.mu.Unlock()

	go func() {
		slog.Info("ZTP loop started", "interval", c.loopInterval)
		ticker := time.NewTicker(c.loopInterval)
		defer ticker.Stop()
		for range ticker.C {
			c.runTick()
		}
	}()
}

// runTick executes one iteration of the Observe→Decide→Act loop.
func (c *Controller) runTick() {
	c.mu.RLock()
	policies := make([]RemediationPolicy, len(c.policies))
	copy(policies, c.policies)
	health := *c.health
	c.mu.RUnlock()

	// Observe: evaluate all policies against current health
	for _, policy := range policies {
		if !policy.Enabled {
			continue
		}

		// Check cooldown
		if last, ok := c.lastActions[policy.Name]; ok {
			cooldown, _ := time.ParseDuration(policy.Cooldown)
			if time.Since(last) < cooldown {
				continue
			}
		}

		// Decide: does this policy need to act?
		shouldAct := false
		switch policy.Trigger {
		case "node_failure":
			shouldAct = health.Reliability < policy.Threshold
		case "high_cpu", "oom":
			shouldAct = health.Compute < policy.Threshold
		case "disk_full":
			shouldAct = health.Storage < policy.Threshold
		case "anomaly":
			shouldAct = health.Security < policy.Threshold
		case "schedule":
			// Scheduled actions run based on time, not health
			continue // handled separately
		}

		if !shouldAct {
			continue
		}

		// Act
		c.lastActions[policy.Name] = time.Now()

		if policy.AutoApprove {
			c.executeAction(policy)
		} else {
			c.recordEvent(policy.Action, policy.Name,
				fmt.Sprintf("%s triggered but requires approval (threshold=%.0f, health=%.0f)", policy.Description, policy.Threshold, c.health.Overall),
				"pending", "warning", "")
		}
	}
}

// executeAction carries out a remediation action.
func (c *Controller) executeAction(policy RemediationPolicy) {
	desc := fmt.Sprintf("%s (trigger: %s, threshold: %.0f)", policy.Description, policy.Trigger, policy.Threshold)

	severity := "info"
	switch policy.Action {
	case "restart", "migrate":
		severity = "warning"
	case "quarantine":
		severity = "critical"
	case "backup", "cleanup", "update":
		severity = "info"
	}
	c.recordEvent(policy.Action, policy.Name, desc, "initiated", severity, "")

	var result string
	var err error

	// Resolve real node targets. Node-targeted actions without a resolver
	// or with no eligible nodes are recorded and skipped — never fired
	// against invented node IDs.
	nodeActions := map[string]bool{"restart": true, "migrate": true, "quarantine": true, "cleanup": true}
	var source, dest string
	if nodeActions[policy.Action] {
		if c.targetResolver == nil {
			c.completeEvent(policy.Action, policy.Name,
				"skipped: no target resolver configured — cannot select a real node")
			slog.Warn("ZTP action skipped: no target resolver", "policy", policy.Name)
			return
		}
		var ok bool
		source, dest, ok = c.targetResolver()
		if !ok || source == "" {
			c.completeEvent(policy.Action, policy.Name,
				"skipped: no eligible node found for remediation")
			slog.Info("ZTP action skipped: no eligible node", "policy", policy.Name)
			return
		}
	}

	switch policy.Action {
	case "restart":
		if c.onRestart != nil {
			err = c.onRestart(source)
			result = "Node restart initiated"
		}
	case "migrate":
		if c.onMigrate != nil {
			if dest == "" {
				c.completeEvent(policy.Action, policy.Name,
					fmt.Sprintf("skipped: no destination node available for migration from %s", source))
				return
			}
			err = c.onMigrate("auto-detected", source, dest)
			result = fmt.Sprintf("Migration initiated %s -> %s", source, dest)
		}
	case "quarantine":
		if c.onQuarantine != nil {
			err = c.onQuarantine(source)
			result = fmt.Sprintf("Node %s quarantined", source)
		}
	case "cleanup":
		if c.onCleanup != nil {
			err = c.onCleanup(source)
			result = "Cleanup initiated"
		}
	case "backup":
		if c.onBackup != nil {
			err = c.onBackup()
			result = "Backup completed"
		}
	case "update":
		if c.onUpdate != nil {
			err = c.onUpdate()
			result = "Update initiated"
		}
	default:
		result = "Unknown action"
	}

	if err != nil {
		result = fmt.Sprintf("Action failed: %v", err)
		c.completeEvent(policy.Action, policy.Name, result)
		slog.Error("ZTP action failed", "policy", policy.Name, "error", err)
	} else {
		c.completeEvent(policy.Action, policy.Name, result)
	}
}

// ── Stats ──

// Stats returns controller statistics.
func (c *Controller) Stats() map[string]interface{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	enabledPolicies := 0
	for _, p := range c.policies {
		if p.Enabled {
			enabledPolicies++
		}
	}
	return map[string]interface{}{
		"policies_total":   len(c.policies),
		"policies_enabled": enabledPolicies,
		"total_actions":    c.totalActions,
		"recent_events":    len(c.events),
		"loop_interval":    c.loopInterval.String(),
		"loop_running":     c.loopRunning,
		"health": map[string]interface{}{
			"overall":     c.health.Overall,
			"compute":     c.health.Compute,
			"network":     c.health.Network,
			"storage":     c.health.Storage,
			"security":    c.health.Security,
			"reliability": c.health.Reliability,
			"performance": c.health.Performance,
		},
	}
}
