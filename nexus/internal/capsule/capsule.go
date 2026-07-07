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
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
