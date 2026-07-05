// Package events implements event sourcing for the Nexus control plane.
//
// Every state transition is recorded as an immutable event:
//
//	NodeJoined
//	NodeLeft
//	NodeFailed
//	NodeRecovered
//	NodeOverloaded
//	NodeQuarantined
//	TaskScheduled
//	TaskStarted
//	TaskMigrated
//	TaskCompleted
//	TaskFailed
//	OOMDetected
//	DiskExhaustion
//	NetworkDegraded
//	PermissionChanged
//	UserCreated
//	UserDeleted
//
// Benefits over current state-only storage:
//   - Full replay capability for recovery after crash
//   - Deterministic state reconstruction from event log
//   - Audit trail for every action (who did what, when)
//   - Debugging: you can see exactly what led to a failure
//   - Trend analysis: track crash rates, migration patterns, etc.
package events

import (
	"fmt"
	"time"

	"github.com/omega-vps/nexus/internal/audit"
)

// ── Event Types ──

// Type uniquely identifies an event kind.
type Type string

const (
	// Node lifecycle
	NodeJoined      Type = "node.joined"
	NodeLeft        Type = "node.left"
	NodeFailed      Type = "node.failed"
	NodeRecovered   Type = "node.recovered"
	NodeOverloaded  Type = "node.overloaded"
	NodeQuarantined Type = "node.quarantined"
	NodeDegraded    Type = "node.degraded"

	// Task lifecycle
	TaskScheduled Type = "task.scheduled"
	TaskStarted   Type = "task.started"
	TaskMigrated  Type = "task.migrated"
	TaskCompleted Type = "task.completed"
	TaskFailed    Type = "task.failed"

	// Predictive events (proactive warnings)
	OOMPredicted       Type = "oom.predicted"
	DiskExhaustion     Type = "disk.exhaustion"
	NetworkDegradation Type = "network.degradation"

	// Security / auth
	PermissionChanged Type = "permission.changed"
	UserCreated       Type = "user.created"
	UserDeleted       Type = "user.deleted"
	LoginSuccess      Type = "login.success"
	LoginFailure      Type = "login.failure"

	// Scheduler decisions
	PlacementDecision Type = "placement.decision"
	MigrationDecision Type = "migration.decision"
	ScaledUp          Type = "scaled.up"
	ScaledDown        Type = "scaled.down"

	// Gossip cluster events
	GossipNodeJoin  Type = "gossip.node_join"
	GossipNodeLeave Type = "gossip.node_leave"
	GossipSuspect   Type = "gossip.suspect"
)

// String returns the event type as a display string.
func (t Type) String() string { return string(t) }

// ── Event Recorder ──

// Recorder wraps an audit.Logger with typed event sourcing methods.
type Recorder struct {
	log *audit.Logger
}

// NewRecorder creates an event recorder backed by the audit logger.
func NewRecorder(log *audit.Logger) *Recorder {
	return &Recorder{log: log}
}

// ── Node Lifecycle Events ──

// NodeJoined records that a node has connected and registered.
func (r *Recorder) NodeJoined(nodeID, group, ip, platform, arch string) {
	r.log.Info("events", "node.joined", ip, nodeID,
		fmt.Sprintf("Node %s joined group %s", nodeID, group),
		map[string]interface{}{
			"node_id":  nodeID,
			"group":    group,
			"ip":       ip,
			"platform": platform,
			"arch":     arch,
			"event":    string(NodeJoined),
			"ts":       time.Now().UnixMilli(),
		},
	)
}

// NodeLeft records a graceful node shutdown.
func (r *Recorder) NodeLeft(nodeID, group string, uptimeSeconds uint64) {
	r.log.Info("events", "node.left", "system", nodeID,
		fmt.Sprintf("Node %s left gracefully", nodeID),
		map[string]interface{}{
			"node_id":  nodeID,
			"group":    group,
			"uptime_s": uptimeSeconds,
			"event":    string(NodeLeft),
			"ts":       time.Now().UnixMilli(),
		},
	)
}

// NodeFailed records that a node was detected as crashed/unreachable.
func (r *Recorder) NodeFailed(nodeID, group string, reason string) {
	r.log.Warn("events", "node.failed", "system", nodeID,
		fmt.Sprintf("Node %s failed: %s", nodeID, reason),
		map[string]interface{}{
			"node_id": nodeID,
			"group":   group,
			"reason":  reason,
			"event":   string(NodeFailed),
			"ts":      time.Now().UnixMilli(),
		},
	)
}

// NodeRecovered records that a previously failed node has reconnected.
func (r *Recorder) NodeRecovered(nodeID, group string, downtime time.Duration) {
	r.log.Info("events", "node.recovered", "system", nodeID,
		fmt.Sprintf("Node %s recovered after %v", nodeID, downtime),
		map[string]interface{}{
			"node_id":       nodeID,
			"group":         group,
			"downtime_ms":   downtime.Milliseconds(),
			"downtime_human": downtime.String(),
			"event":         string(NodeRecovered),
			"ts":            time.Now().UnixMilli(),
		},
	)
}

// NodeOverloaded records that a node triggered overload protection.
func (r *Recorder) NodeOverloaded(nodeID string, cpu, ram float64) {
	r.log.Warn("events", "node.overloaded", "system", nodeID,
		fmt.Sprintf("Node %s overloaded (cpu=%.1f%%, ram=%.1f%%)", nodeID, cpu, ram),
		map[string]interface{}{
			"node_id": nodeID,
			"cpu_pct": cpu,
			"ram_pct": ram,
			"event":   string(NodeOverloaded),
			"ts":      time.Now().UnixMilli(),
		},
	)
}

// NodeQuarantined records that a node was quarantined for security reasons.
func (r *Recorder) NodeQuarantined(nodeID, reason string) {
	r.log.Warn("events", "node.quarantined", "system", nodeID,
		fmt.Sprintf("Node %s quarantined: %s", nodeID, reason),
		map[string]interface{}{
			"node_id": nodeID,
			"reason":  reason,
			"event":   string(NodeQuarantined),
			"ts":      time.Now().UnixMilli(),
		},
	)
}

// ── Predictive Events ──

// OOMPredicted logs a predicted OOM event before it happens.
func (r *Recorder) OOMPredicted(nodeID string, ramUsage, ramTotal float64, eta time.Duration) {
	r.log.Warn("events", "oom.predicted", "system", nodeID,
		fmt.Sprintf("OOM predicted on %s in ~%v (ram=%.0f/%.0f MB)", nodeID, eta, ramUsage, ramTotal),
		map[string]interface{}{
			"node_id":   nodeID,
			"ram_mb":    ramUsage,
			"ram_total": ramTotal,
			"eta_s":     eta.Seconds(),
			"event":     string(OOMPredicted),
			"ts":        time.Now().UnixMilli(),
		},
	)
}

// DiskExhaustionPredicted logs a predicted disk-full event.
func (r *Recorder) DiskExhaustionPredicted(nodeID string, diskFreeMB uint64, eta time.Duration) {
	r.log.Warn("events", "disk.exhaustion", "system", nodeID,
		fmt.Sprintf("Disk exhaustion predicted on %s in ~%v (%d MB free)", nodeID, eta, diskFreeMB),
		map[string]interface{}{
			"node_id":       nodeID,
			"disk_free_mb":  diskFreeMB,
			"eta_s":         eta.Seconds(),
			"event":         string(DiskExhaustion),
			"ts":            time.Now().UnixMilli(),
		},
	)
}

// NetworkDegradationPredicted logs a predicted network issue.
func (r *Recorder) NetworkDegradationPredicted(nodeID string, packetLoss float64, avgLatency float64) {
	r.log.Warn("events", "network.degradation", "system", nodeID,
		fmt.Sprintf("Network degradation predicted on %s (loss=%.1f%%, latency=%.0fms)", nodeID, packetLoss, avgLatency),
		map[string]interface{}{
			"node_id":      nodeID,
			"packet_loss":  packetLoss,
			"avg_latency":  avgLatency,
			"event":        string(NetworkDegradation),
			"ts":           time.Now().UnixMilli(),
		},
	)
}

// ── Scheduler / Placement Events ──

// PlacementDecision records why a task was placed on a particular node.
func (r *Recorder) PlacementDecision(taskID, nodeID string, score float64, breakdown map[string]float64) {
	r.log.Info("events", "placement.decision", "system", nodeID,
		fmt.Sprintf("Task %s placed on %s (score=%.3f)", taskID, nodeID, score),
		map[string]interface{}{
			"task_id":      taskID,
			"node_id":      nodeID,
			"score":        score,
			"breakdown":    breakdown,
			"event":        string(PlacementDecision),
			"ts":           time.Now().UnixMilli(),
		},
	)
}

// MigrationDecision records a proactive migration.
func (r *Recorder) MigrationDecision(taskID, fromNode, toNode string, reason string) {
	r.log.Info("events", "migration.decision", "system", fromNode,
		fmt.Sprintf("Migrating task %s from %s → %s: %s", taskID, fromNode, toNode, reason),
		map[string]interface{}{
			"task_id":     taskID,
			"from_node":   fromNode,
			"to_node":     toNode,
			"reason":      reason,
			"event":       string(MigrationDecision),
			"ts":          time.Now().UnixMilli(),
		},
	)
}

// ── Scaling Events ──

// ScaledUp records a scale-up event.
func (r *Recorder) ScaledUp(group string, oldCount, newCount int, reason string) {
	r.log.Info("events", "scaled.up", "autoscaler", group,
		fmt.Sprintf("Scaled up %s: %d → %d (%s)", group, oldCount, newCount, reason),
		map[string]interface{}{
			"group":      group,
			"old_count":  oldCount,
			"new_count":  newCount,
			"reason":     reason,
			"event":      string(ScaledUp),
			"ts":         time.Now().UnixMilli(),
		},
	)
}

// ScaledDown records a scale-down event.
func (r *Recorder) ScaledDown(group string, oldCount, newCount int, reason string) {
	r.log.Info("events", "scaled.down", "autoscaler", group,
		fmt.Sprintf("Scaled down %s: %d → %d (%s)", group, oldCount, newCount, reason),
		map[string]interface{}{
			"group":      group,
			"old_count":  oldCount,
			"new_count":  newCount,
			"reason":     reason,
			"event":      string(ScaledDown),
			"ts":         time.Now().UnixMilli(),
		},
	)
}

// ── Auth / Security Events ──

// PermissionChanged records a permission modification.
func (r *Recorder) PermissionChanged(adminID, targetUser, deviceID string, permissions map[string]bool) {
	r.log.Info("events", "permission.changed", adminID, targetUser,
		fmt.Sprintf("Permissions changed for %s on %s", targetUser, deviceID),
		map[string]interface{}{
			"by":          adminID,
			"target_user": targetUser,
			"device_id":   deviceID,
			"permissions": permissions,
			"event":       string(PermissionChanged),
			"ts":          time.Now().UnixMilli(),
		},
	)
}

// UserCreated records a new user.
func (r *Recorder) UserCreated(by, userID, label, role string) {
	r.log.Info("events", "user.created", by, userID,
		fmt.Sprintf("User %s (%s) created with role %s", label, userID, role),
		map[string]interface{}{
			"user_id": userID,
			"label":   label,
			"role":    role,
			"event":   string(UserCreated),
			"ts":      time.Now().UnixMilli(),
		},
	)
}

// UserDeleted records user deletion.
func (r *Recorder) UserDeleted(by, userID, label string) {
	r.log.Info("events", "user.deleted", by, userID,
		fmt.Sprintf("User %s (%s) deleted", label, userID),
		map[string]interface{}{
			"user_id": userID,
			"label":   label,
			"event":   string(UserDeleted),
			"ts":      time.Now().UnixMilli(),
		},
	)
}

// LoginSuccess records a successful login.
func (r *Recorder) LoginSuccess(userLabel, ip string) {
	r.log.Info("events", "login.success", ip, userLabel,
		fmt.Sprintf("Login from %s as %s", ip, userLabel),
		map[string]interface{}{
			"user": userLabel,
			"ip":   ip,
			"event": string(LoginSuccess),
			"ts":   time.Now().UnixMilli(),
		},
	)
}

// LoginFailure records a failed login attempt.
func (r *Recorder) LoginFailure(ip, reason string) {
	r.log.Warn("events", "login.failure", ip, "",
		fmt.Sprintf("Failed login from %s: %s", ip, reason),
		map[string]interface{}{
			"ip":     ip,
			"reason": reason,
			"event":  string(LoginFailure),
			"ts":     time.Now().UnixMilli(),
		},
	)
}
