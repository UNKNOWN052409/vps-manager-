// Package capsule implements Execution Capsules — portable execution units that
// can migrate between any runtime or backend without modification.
//
// A capsule packages:
//   - Filesystem image (squashfs or tar)
//   - Execution manifest (command, env, resources, capabilities required)
//   - Checkpoint state (for live migration)
//   - Cryptographic signature (integrity verification)
//
// Capsules are the universal deployable unit — they run on any node type,
// any provider, any architecture, as long as the capability requirements
// are met.
package capsule

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/rand"
	"sync"
	"time"
)

// ── Capsule ──

// State represents the lifecycle state of a capsule.
type State string

const (
	StateCreated   State = "created"
	StateStaged    State = "staged"
	StateRunning   State = "running"
	StatePaused    State = "paused"
	StateMigrating State = "migrating"
	StateCompleted State = "completed"
	StateFailed    State = "failed"
)

// Manifest describes what a capsule needs to run.
type Manifest struct {
	Command       []string          `json:"command"`
	Entrypoint    string            `json:"entrypoint,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	ResourceReq   ResourceReq       `json:"resource_req"`
	Capabilities  []string          `json:"capabilities"` // required capabilities
	Ports         []int             `json:"ports,omitempty"`
	Volumes       []VolumeMount     `json:"volumes,omitempty"`
	RestartPolicy string            `json:"restart_policy"` // "never", "on_failure", "always"
}

// ResourceReq specifies minimum resource requirements.
type ResourceReq struct {
	RAMMB    int     `json:"ram_mb"`
	CPUCores float64 `json:"cpu_cores"`
	DiskMB   int     `json:"disk_mb"`
	GPUCount int     `json:"gpu_count,omitempty"`
}

// VolumeMount describes a volume to mount in the capsule.
type VolumeMount struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

// Capsule is a portable execution unit.
type Capsule struct {
	ID           string    `json:"id"`
	Label        string    `json:"label"`
	Manifest     Manifest  `json:"manifest"`
	Checksum     string    `json:"checksum"` // SHA-256 of manifest
	State        State     `json:"state"`
	NodeID       string    `json:"node_id,omitempty"` // where it's running
	CheckpointID string    `json:"checkpoint_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Version      uint64    `json:"version"` // bumped on each state change
}

// NewCapsule creates a new execution capsule.
func NewCapsule(label string, manifest Manifest) *Capsule {
	manifestJSON, _ := json.Marshal(manifest)
	hash := sha256.Sum256(manifestJSON)

	return &Capsule{
		ID:        fmt.Sprintf("cap-%x", time.Now().UnixNano()),
		Label:     label,
		Manifest:  manifest,
		Checksum:  fmt.Sprintf("%x", hash[:8]),
		State:     StateCreated,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
		Version:   1,
	}
}

// ── Registry ──

// Registry manages capsule lifecycle across the cluster.
type Registry struct {
	mu       sync.RWMutex
	capsules map[string]*Capsule
	versions map[string]uint64
}

// NewRegistry creates a capsule registry.
func NewRegistry() *Registry {
	return &Registry{
		capsules: make(map[string]*Capsule),
		versions: make(map[string]uint64),
	}
}

// Register adds a capsule to the registry.
func (r *Registry) Register(c *Capsule) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.capsules[c.ID] = c
	r.versions[c.ID] = c.Version
}

// Get retrieves a capsule by ID.
func (r *Registry) Get(id string) *Capsule {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.capsules[id]
}

// UpdateState changes a capsule's state and bumps version.
func (r *Registry) UpdateState(id string, state State) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.capsules[id]
	if !ok {
		return fmt.Errorf("capsule %s not found", id)
	}
	c.State = state
	c.UpdatedAt = time.Now()
	c.Version++
	r.versions[id] = c.Version
	return nil
}

// AssignNode assigns a capsule to a node for execution.
func (r *Registry) AssignNode(id, nodeID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.capsules[id]
	if !ok {
		return fmt.Errorf("capsule %s not found", id)
	}
	c.NodeID = nodeID
	c.State = StateStaged
	c.UpdatedAt = time.Now()
	c.Version++
	return nil
}

// List returns all capsules, optionally filtered by state.
func (r *Registry) List(state State) []*Capsule {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []*Capsule
	for _, c := range r.capsules {
		if state == "" || c.State == state {
			out = append(out, c)
		}
	}
	return out
}

// Remove deletes a capsule from the registry.
func (r *Registry) Remove(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.capsules, id)
	delete(r.versions, id)
}

// MigrateCheckpoint saves checkpoint data for live migration.
type MigrateCheckpoint struct {
	CapsuleID string      `json:"capsule_id"`
	StateData interface{} `json:"state_data"`
	MemDump   []byte      `json:"mem_dump,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
}

// ── Restart Policy Watcher ──
// Watches for failed capsules and restarts them according to their
// manifest's RestartPolicy. Uses exponential backoff between retries
// to prevent restart storms.

const (
	watcherPollInterval = 5 * time.Second  // how often to check for failed capsules
	restartMaxBackoff   = 5 * time.Minute  // max delay between retries
	restartBaseBackoff  = 2 * time.Second  // initial delay
	restartCleanupAge   = 30 * time.Minute // remove "always" capsules after this long failing
)

// RestartWatcher monitors a Capsule Registry and enforces restart policies.
// It ensures that capsules with RestartPolicy="always" or "on_failure" are
// automatically restarted when they fail, with exponential backoff.
type RestartWatcher struct {
	reg       *Registry
	restarter func(capsuleID string) error // called to restart a capsule on a node

	mu      sync.Mutex
	retries map[string]int       // capsuleID → attempt count
	nextTry map[string]time.Time // capsuleID → earliest next restart time
}

// NewRestartWatcher creates a restart policy watcher.
// restarter is the function that re-launches a capsule (e.g., assign to a node + update state).
func NewRestartWatcher(reg *Registry, restarter func(capsuleID string) error) *RestartWatcher {
	return &RestartWatcher{
		reg:       reg,
		restarter: restarter,
		retries:   make(map[string]int),
		nextTry:   make(map[string]time.Time),
	}
}

// Start begins polling the registry for failed capsules.
// Runs until ctx is cancelled.
func (w *RestartWatcher) Start(ctx context.Context) {
	slog.Info("[CapsuleWatcher] Restart policy watcher started (poll every 5s)")
	ticker := time.NewTicker(watcherPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("[CapsuleWatcher] Watcher stopped")
			return
		case <-ticker.C:
			w.tick()
		}
	}
}

// tick processes one poll cycle.
func (w *RestartWatcher) tick() {
	failed := w.reg.List(StateFailed)
	now := time.Now()
	cleanupCutoff := now.Add(-restartCleanupAge)

	for _, c := range failed {
		policy := c.Manifest.RestartPolicy
		switch policy {
		case "", "never":
			// Remove from registry if it's been dead long enough to avoid memory leak
			if c.UpdatedAt.Before(cleanupCutoff) {
				w.reg.Remove(c.ID)
				w.mu.Lock()
				delete(w.retries, c.ID)
				delete(w.nextTry, c.ID)
				w.mu.Unlock()
			}
			continue

		case "on_failure":
			w.mu.Lock()
			next, ok := w.nextTry[c.ID]
			if ok && now.Before(next) {
				w.mu.Unlock()
				continue // still in backoff
			}
			w.retries[c.ID]++
			attempt := w.retries[c.ID]
			w.mu.Unlock()

			w.restartWithBackoff(c.ID, attempt)

		case "always":
			w.mu.Lock()
			next, ok := w.nextTry[c.ID]
			if ok && now.Before(next) {
				w.mu.Unlock()
				continue
			}
			w.retries[c.ID]++
			attempt := w.retries[c.ID]
			w.mu.Unlock()

			w.restartWithBackoff(c.ID, attempt)
		}
	}
}

// restartWithBackoff attempts to restart a capsule with exponential backoff.
func (w *RestartWatcher) restartWithBackoff(capsuleID string, attempt int) {
	slog.Info("[CapsuleWatcher] Restarting (attempt, policy=)", "id", capsuleID, "arg", attempt, "arg", w.reg.Get(capsuleID).Manifest.RestartPolicy)

	err := w.restarter(capsuleID)
	if err != nil {
		// Compute exponential backoff with full jitter
		base := float64(restartBaseBackoff) * math.Pow(2, float64(attempt-1))
		cap := float64(restartMaxBackoff)
		window := math.Min(cap, base)
		wait := time.Duration(rand.Int63n(int64(window)))

		w.mu.Lock()
		w.nextTry[capsuleID] = time.Now().Add(wait)
		w.mu.Unlock()

		slog.Warn("[CapsuleWatcher] Restart failed: — next attempt in", "id", capsuleID, "err", err, "arg", wait.Round(time.Second))
		return
	}

	// Success — reset backoff
	w.mu.Lock()
	delete(w.retries, capsuleID)
	delete(w.nextTry, capsuleID)
	w.mu.Unlock()

	slog.Info("[CapsuleWatcher] restarted successfully", "id", capsuleID)
}

// ResetBackoff clears retry state for a capsule (call when manually restarted).
func (w *RestartWatcher) ResetBackoff(capsuleID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.retries, capsuleID)
	delete(w.nextTry, capsuleID)
}

// Stats returns watcher statistics.
func (w *RestartWatcher) Stats() map[string]interface{} {
	w.mu.Lock()
	defer w.mu.Unlock()

	total := 0
	byPolicy := map[string]int{"never": 0, "on_failure": 0, "always": 0}
	for _, c := range w.reg.List("") {
		p := c.Manifest.RestartPolicy
		if p == "" {
			p = "never"
		}
		byPolicy[p]++
		total++
	}

	return map[string]interface{}{
		"total_capsules":  total,
		"by_policy":       byPolicy,
		"active_retries":  len(w.retries),
		"failed_capsules": len(w.reg.List(StateFailed)),
	}
}
