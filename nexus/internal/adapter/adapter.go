// Package adapter bridges the 10 deca engines to the protocol.WorkloadType system.
// Each engine implements RuntimeAdapter, wrapping its deca.Engine with a
// workload-focused Deploy/Status/Stop/Cleanup lifecycle.
package adapter

import (
	"context"
	"fmt"
	"sync"

	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/protocol"
)

// RuntimeAdapter wraps a deca engine with a workload-focused lifecycle.
// Methods map to deca.Engine as:
//
//	Deploy  = engine.Connect
//	Status  = engine.Status (+ Exec for health check)
//	Stop    = engine.Disconnect
//	Cleanup = engine.Disconnect + slot release
type RuntimeAdapter interface {
	// Type returns the protocol workload type.
	Type() protocol.WorkloadType

	// Name returns a human-readable name.
	Name() string

	// Validate checks whether the given credentials + resources are sufficient.
	Validate(creds map[string]string, resources map[string]string) error

	// Deploy establishes a connection / deploys a workload on the target.
	// Returns the node info from the engine.
	Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error)

	// Status returns the current health status of a deployed workload.
	Status(ctx context.Context, nodeID string) (deca.EngineStatus, error)

	// Stop terminates a deployed workload by disconnecting the engine.
	Stop(ctx context.Context, nodeID string) error

	// Cleanup stops the workload and releases any associated resources.
	Cleanup(ctx context.Context, nodeID string, provider string) error
}

// AdapterResult is the standardized result from a Deploy call.
type AdapterResult struct {
	NodeID  string          `json:"node_id"`
	Name    string          `json:"name"`
	Engine  deca.EngineType `json:"engine"`
	Status  string          `json:"status"`
	GPU     string          `json:"gpu,omitempty"`
	VRAM    float64         `json:"vram_gb,omitempty"`
	RAM     float64         `json:"ram_gb,omitempty"`
	CPUCore int             `json:"cpu_cores,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// Registry holds all registered runtime adapters.
type Registry struct {
	mu      sync.RWMutex
	adapters map[protocol.WorkloadType]RuntimeAdapter
}

// NewRegistry creates an empty adapter registry.
func NewRegistry() *Registry {
	return &Registry{
		adapters: make(map[protocol.WorkloadType]RuntimeAdapter),
	}
}

// Register adds an adapter. Returns an error on duplicate type.
func (r *Registry) Register(a RuntimeAdapter) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.adapters[a.Type()]; ok {
		return fmt.Errorf("adapter %s already registered", a.Type())
	}
	r.adapters[a.Type()] = a
	return nil
}

// Get returns an adapter by workload type.
func (r *Registry) Get(t protocol.WorkloadType) (RuntimeAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[t]
	if !ok {
		return nil, fmt.Errorf("no adapter for workload type %s", t)
	}
	return a, nil
}

// List returns all registered adapters.
func (r *Registry) List() []RuntimeAdapter {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]RuntimeAdapter, 0, len(r.adapters))
	for _, a := range r.adapters {
		out = append(out, a)
	}
	return out
}

// MustRegisterAll registers all 10 deca engine adapters into the registry.
// Returns an error if any adapter fails to register (duplicate type).
func MustRegisterAll(r *Registry, executor *deca.Executor) error {
	adapters := []RuntimeAdapter{
		NewSSHAdapter(executor),
		NewWSAgentAdapter(executor),
		NewLightningAdapter(executor),
		NewColabAdapter(executor),
		NewRenderAdapter(executor),
		NewCustomAdapter(executor),
		NewAPIAdapter(executor),
		NewDockerAdapter(executor),
		NewSandboxAdapter(executor),
		NewTunnelAdapter(executor),
		NewVPSBridgeAdapter(executor),
	}
	for _, a := range adapters {
		if err := r.Register(a); err != nil {
			return err
		}
	}
	return nil
}
