// Package runtime defines the core Runtime interface — the central abstraction
// for the Fabric Agent. Every module interacts with the runtime through this
// interface, not through direct struct references.
//
// Architecture: Hexagonal (ports & adapters).
// The Runtime is the "application" core. All external concerns (transport,
// storage, observability) are adapters injected via the DI container.
package runtime

import (
	"context"
	"time"
)

// Runtime is the central orchestrator for the Fabric Agent.
// It owns the lifecycle, connects all modules, and provides the
// execution environment for commands, streams, and plugins.
type Runtime interface {
	// ID returns the unique node identifier.
	ID() string

	// Start initializes all subsystems and begins the connect loop.
	// Blocks until the context is cancelled or a fatal error occurs.
	Start(ctx context.Context) error

	// Stop gracefully shuts down all subsystems.
	// Returns after shutdown completes or timeout expires.
	Stop(ctx context.Context) error

	// State returns the current lifecycle state.
	State() State

	// Module returns a registered module by name, or nil.
	// This is the ONLY way modules discover each other — through
	// the Runtime interface, not direct imports.
	Module(name string) any

	// RegisterModule adds a module to the runtime registry.
	RegisterModule(name string, module any)
}

// State represents the agent lifecycle state machine.
type State int

const (
	StateUninitialized State = iota
	StateInitializing
	StateConnecting
	StateAuthenticating
	StateRunning
	StateDraining
	StateShutdown
	StateFailed
)

func (s State) String() string {
	switch s {
	case StateUninitialized:
		return "uninitialized"
	case StateInitializing:
		return "initializing"
	case StateConnecting:
		return "connecting"
	case StateAuthenticating:
		return "authenticating"
	case StateRunning:
		return "running"
	case StateDraining:
		return "draining"
	case StateShutdown:
		return "shutdown"
	case StateFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// LifecycleHook is implemented by modules that need start/stop notifications.
type LifecycleHook interface {
	OnStart(ctx context.Context) error
	OnStop(ctx context.Context) error
}

// HealthChecker is implemented by modules that can report health.
type HealthChecker interface {
	Health(ctx context.Context) HealthReport
}

// HealthReport describes the health of a single component.
type HealthReport struct {
	Name    string `json:"name"`
	Healthy bool   `json:"healthy"`
	Message string `json:"message,omitempty"`
	Latency string `json:"latency,omitempty"`
}

// ConfigWatcher is implemented by modules that support hot-reload.
type ConfigWatcher interface {
	OnConfigReload(old, new map[string]any) error
}

// MetricsProvider is implemented by modules that expose metrics.
type MetricsProvider interface {
	Metrics() map[string]any
}

// ShutdownReason describes why the agent is shutting down.
type ShutdownReason string

const (
	ShutdownCommand   ShutdownReason = "command"
	ShutdownSignal    ShutdownReason = "signal"
	ShutdownFatal     ShutdownReason = "fatal"
	ShutdownUpdate    ShutdownReason = "self_update"
	ShutdownRestartVPS ShutdownReason = "restart_vps"
)

// ShutdownEvent is emitted when the runtime is about to shut down.
type ShutdownEvent struct {
	Reason   ShutdownReason
	ExitCode int
	Message  string
}

// RuntimeOption configures the runtime at construction.
type RuntimeOption func(*runtimeConfig)

type runtimeConfig struct {
	id          string
	token       string
	group       string
	nexusAddr   string
	version     string
	startupTime time.Time
}

// WithID sets the agent node ID.
func WithID(id string) RuntimeOption {
	return func(c *runtimeConfig) { c.id = id }
}

// WithToken sets the auth token.
func WithToken(token string) RuntimeOption {
	return func(c *runtimeConfig) { c.token = token }
}

// WithGroup sets the node group/circuit.
func WithGroup(group string) RuntimeOption {
	return func(c *runtimeConfig) { c.group = group }
}

// WithNexusAddr sets the Nexus server address.
func WithNexusAddr(addr string) RuntimeOption {
	return func(c *runtimeConfig) { c.nexusAddr = addr }
}
