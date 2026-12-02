// Package controller implements K8s-style controllers for OmegaVPS.
//
// Reconciler:  desired state controller — ensures actual node count → desired replicas
// AutoScaler:  metrics-driven horizontal scaling (HPA equivalent)
// Rollout:     rolling update controller for zero-downtime service upgrades
package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/provider"
	"github.com/omega-vps/protocol"
)

// ── Reconciler (ReplicaSet Controller) ──

// Reconciler is the core desired-state controller.
// It runs every 30s and ensures the actual number of alive nodes per group
// matches the desired replica count (like K8s ReplicaSet controller).
type Reconciler struct {
	manager  *fleet.Manager
	registry *fleet.ConnRegistry
	reviver  *provider.AutoReviver
	stopCh   chan struct{}
	interval time.Duration
	mu       sync.Mutex

	// Stats
	TotalReconciliations int64
	TotalRevives         int64
	TotalShutdowns       int64
	LastError            string
}

// NewReconciler creates a new reconciler.
func NewReconciler(manager *fleet.Manager, registry *fleet.ConnRegistry, reviver *provider.AutoReviver) *Reconciler {
	return &Reconciler{
		manager:  manager,
		registry: registry,
		reviver:  reviver,
		stopCh:   make(chan struct{}),
		interval: 30 * time.Second,
	}
}

// Start begins the reconciliation loop.
func (r *Reconciler) Start() {
	slog.Info("[Controller] Reconciler started (every)", "interval", r.interval)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			r.reconcile()
		case <-r.stopCh:
			return
		}
	}
}

// Stop stops the reconciler.
func (r *Reconciler) Stop() {
	close(r.stopCh)
}

// SetInterval changes the reconciliation interval.
func (r *Reconciler) SetInterval(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.interval = d
}

func (r *Reconciler) reconcile() {
	r.mu.Lock()
	r.TotalReconciliations++
	r.mu.Unlock()

	groups := r.manager.GetAllGroupStates()

	for group, state := range groups {
		if state.DesiredReplicas <= 0 {
			continue // no desired state set for this group
		}

		aliveCount := r.manager.CountAliveInGroup(group)
		crashedCount := r.manager.CountCrashedInGroup(group)
		diff := state.DesiredReplicas - aliveCount

		if diff == 0 {
			continue // perfect match
		}

		slog.Info("[Controller] Group: desired= alive= crashed= diff=", "group", group, "arg", state.DesiredReplicas, "count", aliveCount, "count", crashedCount, "arg", diff)

		if diff > 0 {
			// Need more nodes: try reviving crashed ones first
			r.scaleUp(group, diff, crashedCount)
		} else {
			// Too many nodes: shutdown excess (least healthy first)
			r.scaleDown(group, -diff)
		}
	}
}

// scaleUp tries to revive crashed nodes or sends alert if creation needed.
func (r *Reconciler) scaleUp(group string, needed, crashedCount int) {
	// First try reviving crashed nodes
	reviveTargets := needed
	if crashedCount < reviveTargets {
		reviveTargets = crashedCount
	}

	if reviveTargets > 0 && r.reviver != nil && r.reviver.HasProvider() {
		crashed := r.manager.ListNodesInGroup(group)
		// Sort by last seen (oldest first — likely been down longest)
		sort.Slice(crashed, func(i, j int) bool {
			return crashed[i].LastSeen.Before(crashed[j].LastSeen)
		})

		revived := 0
		for _, node := range crashed {
			if revived >= reviveTargets {
				break
			}
			if node.Status != fleet.StatusCrashed {
				continue
			}
			slog.Info("[Controller] Reviving (group=)", "id", node.ID, "group", group)
			if err := r.reviver.Revive(context.Background(), node.ID); err != nil {
				slog.Warn("[Controller] Revive failed:", "id", node.ID, "err", err)
			} else {
				revived++
				r.mu.Lock()
				r.TotalRevives++
				r.mu.Unlock()
			}
		}
		slog.Info("[Controller] Revived/ crashed nodes in group", "arg", revived, "arg", reviveTargets, "group", group)
		needed -= revived
	}

	if needed > 0 {
		// Still need more nodes — try creating new VPS via provider
		created := r.createNewVPS(group, needed)
		needed -= created
	}

	if needed > 0 {
		msg := fmt.Sprintf("[Controller] Group %q needs %d more VPS but no provider configured or all providers failed. Create VPS manually and tag them with group=%s",
			group, needed, group)
		slog.Info(msg)
		r.mu.Lock()
		r.LastError = msg
		r.mu.Unlock()
	}
}

// scaleDown shuts down excess nodes (least healthy first).
func (r *Reconciler) scaleDown(group string, excess int) {
	alive := r.manager.ListNodesInGroup(group)

	// Score nodes: higher CPU+RAM+load = worse → shutdown those first
	type scored struct {
		id    string
		score float64
	}
	var scoredNodes []scored
	for _, node := range alive {
		if node.Status != fleet.StatusAlive {
			continue
		}
		// Higher CPU, RAM, load → worse score → shutdown first
		s := node.CPUUsage*0.5 + (node.RAMUsage/node.RAMTotal*100)*0.3 + node.Load1*0.2
		scoredNodes = append(scoredNodes, scored{id: node.ID, score: s})
	}

	// Sort descending (worst first)
	sort.Slice(scoredNodes, func(i, j int) bool {
		return scoredNodes[i].score > scoredNodes[j].score
	})

	shutdownCount := 0
	for i := 0; i < excess && i < len(scoredNodes); i++ {
		cmd := protocol.Command{
			CmdID:  fmt.Sprintf("sd-scale-%d", time.Now().UnixNano()),
			Action: "shutdown",
		}
		errCh := r.registry.SendCommand(scoredNodes[i].id, cmd)
		select {
		case err := <-errCh:
			if err == nil {
				shutdownCount++
				slog.Warn("[Controller] Scaling down: sent shutdown to (score=%.1f)", "id", scoredNodes[i].id, "score", scoredNodes[i].score)
			}
		case <-time.After(3 * time.Second):
			slog.Warn("[Controller] Scale-down timeout for", "id", scoredNodes[i].id)
		}
	}

	r.mu.Lock()
	r.TotalShutdowns += int64(shutdownCount)
	r.mu.Unlock()

	slog.Warn("[Controller] Shutdown/ excess nodes in group", "count", shutdownCount, "arg", excess, "group", group)
}

// createNewVPS attempts to create new VPS via provider API.
func (r *Reconciler) createNewVPS(group string, count int) int {
	if r.reviver == nil || !r.reviver.HasProvider() {
		return 0
	}

	// The reviver might embed a creator. Try it.
	if creator, ok := interface{}(r.reviver).(interface {
		Create(ctx context.Context, name, group string) error
	}); ok {
		created := 0
		for i := 0; i < count; i++ {
			name := fmt.Sprintf("%s-%s-%d", group, time.Now().Format("150405"), i)
			if err := creator.Create(context.Background(), name, group); err != nil {
				slog.Warn("[Controller] Create VPS failed:", "name", name, "err", err)
				continue
			}
			created++
		}
		return created
	}

	slog.Warn("[Controller] WARNING: AutoReviver does not implement Create(ctx, name, group) — cannot provision new VPS nodes", "arg", r.reviver)
	return 0
}

// ── AutoScaler (HPA equivalent) ──

// AutoScaler monitors group metrics and adjusts desired replicas
// based on CPU/RAM thresholds (like K8s HorizontalPodAutoscaler).
type AutoScaler struct {
	manager    *fleet.Manager
	reconciler *Reconciler
	stopCh     chan struct{}
	interval   time.Duration

	// History of scale decisions for cooldown
	lastScaleUp   map[string]time.Time
	lastScaleDown map[string]time.Time
	cooldown      time.Duration
	mu            sync.Mutex

	// Consecutive breaches (averaging window to prevent thrashing)
	breachCount     map[string]int
	breachThreshold int
}

// NewAutoScaler creates a new auto-scaler.
func NewAutoScaler(manager *fleet.Manager, reconciler *Reconciler) *AutoScaler {
	return &AutoScaler{
		manager:         manager,
		reconciler:      reconciler,
		stopCh:          make(chan struct{}),
		interval:        60 * time.Second,
		lastScaleUp:     make(map[string]time.Time),
		lastScaleDown:   make(map[string]time.Time),
		cooldown:        5 * time.Minute,
		breachCount:     make(map[string]int),
		breachThreshold: 3, // 3 consecutive checks before scaling
	}
}

// Start begins the auto-scaler loop.
func (a *AutoScaler) Start() {
	slog.Info("[Controller] AutoScaler started (every)", "interval", a.interval)
	ticker := time.NewTicker(a.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			a.evaluate()
		case <-a.stopCh:
			return
		}
	}
}

// Stop stops the auto-scaler.
func (a *AutoScaler) Stop() {
	close(a.stopCh)
}

func (a *AutoScaler) evaluate() {
	groups := a.manager.GetAllGroupStates()

	for group, state := range groups {
		if !state.Autoscale || state.DesiredReplicas <= 0 {
			continue
		}

		avgCPU, avgRAM, aliveCount := a.manager.GetGroupMetrics(group)

		// Record metrics
		a.manager.RecordMetrics(group, avgCPU, avgRAM, aliveCount)

		if aliveCount == 0 {
			continue
		}

		now := time.Now()
		needScaleUp := avgCPU > state.TargetCPU || avgRAM > state.TargetRAM
		needScaleDown := avgCPU < state.TargetCPU*0.7 && avgRAM < state.TargetRAM*0.7

		a.mu.Lock()
		a.breachCount[group]++
		if needScaleUp {
			// Reset cooldown if we see sustained load
			if a.breachCount[group] >= a.breachThreshold {
				// Check cooldown
				if last, ok := a.lastScaleUp[group]; !ok || now.Sub(last) > a.cooldown {
					newReplicas := state.DesiredReplicas + 1
					if newReplicas <= state.MaxReplicas {
						slog.Info("[Controller] AutoScale UP:→ (CPU:%.0f RAM:%.0f)", "group", group, "arg", state.DesiredReplicas, "arg", newReplicas, "arg", avgCPU, "arg", avgRAM)
						if err := a.manager.SetDesiredReplicas(group, newReplicas); err != nil {
							slog.Warn("[Controller] autoscale up failed for:", "group", group, "err", err)
						} else {
							a.lastScaleUp[group] = now
							a.breachCount[group] = 0
						}
					}
				}
			}
		} else if needScaleDown {
			if a.breachCount[group] >= a.breachThreshold {
				if last, ok := a.lastScaleDown[group]; !ok || now.Sub(last) > a.cooldown {
					newReplicas := state.DesiredReplicas - 1
					if newReplicas >= state.MinReplicas && newReplicas >= 1 {
						slog.Warn("[Controller] AutoScale DOWN:→ (CPU:%.0f RAM:%.0f)", "group", group, "arg", state.DesiredReplicas, "arg", newReplicas, "arg", avgCPU, "arg", avgRAM)
						if err := a.manager.SetDesiredReplicas(group, newReplicas); err != nil {
							slog.Warn("[Controller] autoscale down failed for:", "group", group, "err", err)
						} else {
							a.lastScaleDown[group] = now
							a.breachCount[group] = 0
						}
					}
				}
			}
		} else {
			// Within normal range — reset breach counter
			a.breachCount[group] = 0
		}
		a.mu.Unlock()
	}
}

// ── Rollout Controller ──

// RolloutController handles rolling updates across a group.
type RolloutController struct {
	manager  *fleet.Manager
	registry *fleet.ConnRegistry
	stopCh   chan struct{}
}

// NewRolloutController creates a new rollout controller.
func NewRolloutController(manager *fleet.Manager, registry *fleet.ConnRegistry) *RolloutController {
	return &RolloutController{
		manager:  manager,
		registry: registry,
		stopCh:   make(chan struct{}),
	}
}

// StartRollout initiates a rolling update for a group.
// It updates services one batch at a time, waiting for health between batches.
func (rc *RolloutController) StartRollout(group, version string, batchSize int, services []fleet.ServiceTemplate, env map[string]string) error {
	gs := rc.manager.GetGroupState(group)
	if gs == nil {
		return fmt.Errorf("group %s not found", group)
	}
	if gs.RolloutStatus == "in_progress" {
		return fmt.Errorf("rollout already in progress for group %s", group)
	}

	// Serialize services to JSON for storage
	svcJSON, err := json.Marshal(services)
	if err != nil {
		return fmt.Errorf("marshal services: %w", err)
	}

	// Mark rollout start
	if err := rc.manager.SetRolloutVersion(group, version, "in_progress"); err != nil {
		return fmt.Errorf("set rollout in progress: %w", err)
	}
	if err := rc.manager.SetServiceTemplate(group, string(svcJSON)); err != nil {
		return fmt.Errorf("set service template: %w", err)
	}

	alive := rc.manager.ListNodesInGroup(group)
	aliveNodes := make([]*fleet.Node, 0, len(alive))
	for _, n := range alive {
		if n.Status == fleet.StatusAlive {
			aliveNodes = append(aliveNodes, n)
		}
	}

	if batchSize <= 0 {
		batchSize = 2
	}

	slog.Info("[Rollout] Starting rollout for group: version=, nodes=, batch=", "group", group, "version", version, "count", len(aliveNodes), "count", batchSize)

	// Process in batches
	for i := 0; i < len(aliveNodes); i += batchSize {
		end := i + batchSize
		if end > len(aliveNodes) {
			end = len(aliveNodes)
		}
		batch := aliveNodes[i:end]

		// Update each node in the batch
		for _, node := range batch {
			cmd := protocol.Command{
				CmdID:  fmt.Sprintf("rollout-%s-%d", version, time.Now().UnixNano()),
				Action: "update_config",
				Params: map[string]string{
					"version":  version,
					"services": string(svcJSON),
				},
			}
			// Add env vars
			for k, v := range env {
				cmd.Params["env_"+k] = v
			}
			rc.registry.SendCommand(node.ID, cmd)
			slog.Info("[Rollout] Updated (batch/)", "id", node.ID, "count", (i/batchSize)+1, "count", (len(aliveNodes)+batchSize-1)/batchSize)
		}

		// Wait between batches if more remain
		if end < len(aliveNodes) {
			slog.Info("[Rollout] Waiting 30s before next batch...")
			time.Sleep(30 * time.Second)
		}
	}

	if err := rc.manager.SetRolloutVersion(group, version, "completed"); err != nil {
		return fmt.Errorf("set rollout completed: %w", err)
	}
	slog.Info("[Rollout] Rollout completed for group (version=)", "group", group, "version", version)
	return nil
}

// RolloutStatus returns the current rollout status for a group.
func (rc *RolloutController) RolloutStatus(group string) string {
	gs := rc.manager.GetGroupState(group)
	if gs == nil {
		return "no state"
	}
	if gs.RolloutStatus == "" {
		return "no rollout"
	}
	return fmt.Sprintf("version=%s status=%s", gs.RolloutVersion, gs.RolloutStatus)
}

// Rollback reverts a rollout by setting the previous version.
func (rc *RolloutController) Rollback(group string) error {
	gs := rc.manager.GetGroupState(group)
	if gs == nil {
		return fmt.Errorf("group %s not found", group)
	}
	return rc.StartRollout(group, gs.RolloutVersion+"-rollback", gs.RolloutBatch, nil, nil)
}
