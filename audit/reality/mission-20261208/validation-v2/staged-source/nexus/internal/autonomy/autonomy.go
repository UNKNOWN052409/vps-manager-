// Package autonomy implements Fabric's self-management decision loop.
//
// It turns live Cell signals into explainable recovery/prevention decisions using
// the offline inference layer. It does not require cloud AI and it does not take
// destructive action by itself; actuators in the Core decide which safe actions
// may be applied automatically.
package autonomy

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/inference"
)

// Stage follows Fabric's reliability law.
type Stage string

const (
	StageObserve  Stage = "observe"
	StagePredict  Stage = "predict"
	StagePrevent  Stage = "prevent"
	StageMigrate  Stage = "migrate"
	StageRepair   Stage = "repair"
	StageValidate Stage = "validate"
	StageLearn    Stage = "learn"
)

// NodeSignal is the autonomy engine's view of one Cell.
type NodeSignal struct {
	NodeID         string    `json:"node_id"`
	Status         string    `json:"status"`
	Platform       string    `json:"platform"`
	Distro         string    `json:"distro"`
	CPUPercent     float64   `json:"cpu_percent"`
	RAMPercent     float64   `json:"ram_percent"`
	DiskPercent    float64   `json:"disk_percent"`
	LastSeen       time.Time `json:"last_seen"`
	RecentFailures float64   `json:"recent_failures"`
}

// Decision is an explainable autonomy decision.
type Decision struct {
	ID         string                 `json:"id"`
	NodeID     string                 `json:"node_id"`
	Stage      Stage                  `json:"stage"`
	Action     string                 `json:"action"`
	Severity   string                 `json:"severity"`
	Risk       float64                `json:"risk"`
	Confidence float64                `json:"confidence"`
	Reason     string                 `json:"reason"`
	Evidence   map[string]interface{} `json:"evidence,omitempty"`
	AutoSafe   bool                   `json:"auto_safe"`
	CreatedAt  time.Time              `json:"created_at"`
}

// Snapshot is the latest autonomy state.
type Snapshot struct {
	UpdatedAt       time.Time  `json:"updated_at"`
	NodesObserved   int        `json:"nodes_observed"`
	Decisions       []Decision `json:"decisions"`
	Critical        int        `json:"critical"`
	Warnings        int        `json:"warnings"`
	AutoSafeActions int        `json:"auto_safe_actions"`
}

// Predictor is the subset of inference.Manager used by autonomy.
type Predictor interface {
	Predict(context.Context, inference.Task, inference.Input) (inference.Prediction, error)
}

// Engine stores bounded autonomy decisions.
type Engine struct {
	mu            sync.RWMutex
	predictor     Predictor
	decisions     []Decision
	current       map[string]Decision
	max           int
	updatedAt     time.Time
	nodesObserved int
}

// New creates an autonomy engine.
func New(p Predictor) *Engine {
	return &Engine{predictor: p, max: 500, decisions: make([]Decision, 0, 128), current: make(map[string]Decision)}
}

// Observe evaluates node signals and updates the decision log.
func (e *Engine) Observe(ctx context.Context, signals []NodeSignal) []Decision {
	now := time.Now()
	out := make([]Decision, 0, len(signals))
	seen := make(map[string]struct{}, len(signals))
	nextCurrent := make(map[string]Decision)
	for _, sig := range signals {
		if sig.NodeID == "" {
			continue
		}
		seen[sig.NodeID] = struct{}{}
		decisions := e.decide(ctx, sig, now)
		out = append(out, decisions...)
		if len(decisions) > 0 {
			nextCurrent[sig.NodeID] = decisions[0]
		}
	}
	e.mu.Lock()
	e.updatedAt = now
	e.nodesObserved = len(signals)
	for nodeID, decision := range nextCurrent {
		e.current[nodeID] = decision
	}
	for nodeID := range e.current {
		if _, ok := seen[nodeID]; ok {
			if _, hasDecision := nextCurrent[nodeID]; !hasDecision {
				delete(e.current, nodeID)
			}
		}
	}
	e.decisions = append(e.decisions, out...)
	if len(e.decisions) > e.max {
		e.decisions = e.decisions[len(e.decisions)-e.max:]
	}
	e.mu.Unlock()
	return out
}

func (e *Engine) decide(ctx context.Context, sig NodeSignal, now time.Time) []Decision {
	staleSeconds := 0.0
	if !sig.LastSeen.IsZero() {
		staleSeconds = now.Sub(sig.LastSeen).Seconds()
	}
	input := inference.Input{
		"cpu_percent":             sig.CPUPercent,
		"ram_percent":             sig.RAMPercent,
		"disk_percent":            sig.DiskPercent,
		"heartbeat_stale_seconds": staleSeconds,
		"recent_failures":         sig.RecentFailures,
	}
	pred := inference.Prediction{Score: 0, Confidence: 0.4, Reason: "no predictor available"}
	if e.predictor != nil {
		if p, err := e.predictor.Predict(ctx, inference.TaskFailureRisk, input); err == nil {
			pred = p
		}
	}

	mk := func(stage Stage, action, severity, reason string, autoSafe bool) Decision {
		return Decision{
			ID:         fmt.Sprintf("auto-%s-%x", sig.NodeID, now.UnixNano()),
			NodeID:     sig.NodeID,
			Stage:      stage,
			Action:     action,
			Severity:   severity,
			Risk:       pred.Score,
			Confidence: pred.Confidence,
			Reason:     reason,
			AutoSafe:   autoSafe,
			CreatedAt:  now,
			Evidence: map[string]interface{}{
				"status":           sig.Status,
				"cpu_percent":      sig.CPUPercent,
				"ram_percent":      sig.RAMPercent,
				"disk_percent":     sig.DiskPercent,
				"stale_seconds":    staleSeconds,
				"inference_reason": pred.Reason,
			},
		}
	}

	status := sig.Status
	switch status {
	case "RECOVERING":
		return []Decision{mk(StageValidate, "connection_healing_wait", "warning", "Cell is in RECOVERING; allow reconnect window before restart", true)}
	case "CRASHED":
		if staleSeconds > 3600 {
			return []Decision{mk(StageLearn, "archive_historical_crash", "info", "Historical crashed Cell is stale; keep out of active outage path", true)}
		}
		return []Decision{mk(StageRepair, "restart_or_reprovision", "critical", "Cell exceeded hard recovery window", false)}
	case "USER_SHUTDOWN":
		return []Decision{mk(StageLearn, "respect_user_shutdown", "info", "Cell was intentionally stopped; no autonomous restart", true)}
	}

	if sig.DiskPercent >= 90 {
		return []Decision{mk(StagePrevent, "cleanup_disk", "warning", "Disk pressure high; cleanup before workload failure", true)}
	}
	if sig.RAMPercent >= 90 {
		return []Decision{mk(StageMigrate, "migrate_memory_pressure", "warning", "Memory pressure high; migrate or reduce workload before OOM", false)}
	}
	if sig.CPUPercent >= 95 {
		return []Decision{mk(StageMigrate, "rebalance_cpu_pressure", "warning", "CPU saturation high; rebalance workload", false)}
	}
	if pred.Score >= 0.75 {
		return []Decision{mk(StagePrevent, "preemptive_health_check", "warning", "Offline inference predicts elevated failure risk", true)}
	}
	return nil
}

// Snapshot returns the latest bounded decision state.
func (e *Engine) Snapshot() Snapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()
	decisions := make([]Decision, 0, len(e.current))
	for _, decision := range e.current {
		decisions = append(decisions, decision)
	}
	sort.Slice(decisions, func(i, j int) bool { return decisions[i].CreatedAt.After(decisions[j].CreatedAt) })
	s := Snapshot{UpdatedAt: e.updatedAt, NodesObserved: e.nodesObserved, Decisions: decisions}
	for _, d := range decisions {
		switch d.Severity {
		case "critical":
			s.Critical++
		case "warning":
			s.Warnings++
		}
		if d.AutoSafe {
			s.AutoSafeActions++
		}
	}
	return s
}
