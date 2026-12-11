// Package workload manages workload deployment and lifecycle.
// Workloads are long-running processes (Lightning AI, Colab, custom)
// that run on the agent. The workload manager handles setup, start,
// monitoring, and teardown.
package workload

import (
	"context"
	"time"
)

// Type identifies the workload type.
type Type string

const (
	TypeLightningAI Type = "lightning_ai"
	TypeColab       Type = "colab"
	TypeCustom      Type = "custom"
	TypeSSH         Type = "ssh"
	TypeDocker      Type = "docker"
	TypeTunnel      Type = "tunnel"
	TypeAPI         Type = "api"
)

// State tracks workload lifecycle.
type State string

const (
	StatePending  State = "pending"
	StateRunning  State = "running"
	StateStopped  State = "stopped"
	StateFailed   State = "failed"
	StateRemoved  State = "removed"
)

// Workload describes a deployed workload.
type Workload struct {
	ID         string            `json:"id"`
	Type       Type              `json:"type"`
	State      State             `json:"state"`
	WorkDir    string            `json:"work_dir"`
	Account    string            `json:"account,omitempty"`
	GPUIndex   string            `json:"gpu_index,omitempty"`
	Params     map[string]string `json:"params,omitempty"`
	PID        int               `json:"pid,omitempty"`
	StartedAt  time.Time         `json:"started_at,omitempty"`
	StoppedAt  time.Time         `json:"stopped_at,omitempty"`
	ExitCode   int               `json:"exit_code,omitempty"`
}

// Manager controls workload lifecycle.
type Manager interface {
	// Deploy sets up and starts a workload.
	Deploy(ctx context.Context, wl *Workload) error

	// Remove stops and cleans up a workload.
	Remove(ctx context.Context, id string) error

	// Get returns a workload by ID.
	Get(id string) (*Workload, bool)

	// List returns all workloads.
	List() []*Workload

	// Stop stops a running workload.
	Stop(ctx context.Context, id string) error

	// Watch registers a callback for workload events.
	Watch(fn func(Event))
}

// Event describes a workload lifecycle event.
type Event struct {
	WorkloadID string `json:"workload_id"`
	State      State  `json:"state"`
	Error      string `json:"error,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

// SetupProvider prepares the environment for a workload type.
type SetupProvider interface {
	// Type returns the workload type this provider handles.
	Type() Type

	// Setup prepares the environment and returns setup commands.
	Setup(ctx context.Context, wl *Workload) ([]string, error)

	// StartCmd returns the command to start the workload.
	StartCmd(ctx context.Context, wl *Workload) (string, error)

	// HealthCheck returns true if the workload is healthy.
	HealthCheck(ctx context.Context, wl *Workload) bool
}
