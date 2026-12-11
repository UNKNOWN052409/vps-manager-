// Package runtime provides the core Runtime implementation — the central
// orchestrator for the Fabric Agent. It owns the lifecycle, connects all
// modules, and provides the execution environment for commands, streams,
// and plugins.
package runtime

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Engine implements the Runtime interface.
// It follows hexagonal architecture: all adapters (transport, storage,
// observability) are injected via the DI container.
type Engine struct {
	mu       sync.RWMutex
	id       string
	state    State
	modules  map[string]any
	startedAt time.Time

	// Lifecycle hooks
	onBeforeStart func(ctx context.Context) error
	onAfterStop   func(ctx context.Context) error

	// starters are run in order during Start; every subsystem that needs a
	// live action at boot (transport connect, server listen, reaper loops)
	// registers one. A Start with zero starters is a red flag — the
	// runtime would just flip state and idle.
	starters []func(ctx context.Context) error

	// stoppers run in reverse order during Stop.
	stoppers []func(ctx context.Context) error

	stateListeners []func(old, new State)
}

// NewEngine creates a new Runtime engine.
func NewEngine(id string) *Engine {
	return &Engine{
		id:      id,
		state:   StateUninitialized,
		modules: make(map[string]any),
	}
}

// ID returns the unique node identifier.
func (e *Engine) ID() string {
	return e.id
}

// AddStarter registers a start hook. Starters run in registration order;
// the first error aborts the boot and marks the runtime failed.
func (e *Engine) AddStarter(fn func(ctx context.Context) error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.starters = append(e.starters, fn)
}

// AddStopper registers a stop hook; stoppers run in reverse order.
func (e *Engine) AddStopper(fn func(ctx context.Context) error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stoppers = append(e.stoppers, fn)
}

// Start initializes all subsystems and begins operation: every registered
// starter runs for real (transport connects, servers listen). Without
// starters the runtime refuses to go StateRunning — an idle state flip is
// how the mock-runtime bug hid for months.
func (e *Engine) Start(ctx context.Context) error {
	e.setState(StateInitializing)

	if e.onBeforeStart != nil {
		if err := e.onBeforeStart(ctx); err != nil {
			e.setState(StateFailed)
			return fmt.Errorf("runtime: before start: %w", err)
		}
	}

	e.mu.RLock()
	starters := make([]func(ctx context.Context) error, len(e.starters))
	copy(starters, e.starters)
	e.mu.RUnlock()

	if len(starters) == 0 {
		e.setState(StateFailed)
		return fmt.Errorf("runtime: no starters registered — refusing to start an idle runtime (register transport connect / server listen via AddStarter)")
	}
	for i, fn := range starters {
		if err := fn(ctx); err != nil {
			e.setState(StateFailed)
			return fmt.Errorf("runtime: starter %d: %w", i, err)
		}
	}

	e.startedAt = time.Now()
	e.setState(StateRunning)
	return nil
}

// Stop gracefully shuts down all subsystems in reverse start order.
func (e *Engine) Stop(ctx context.Context) error {
	e.setState(StateDraining)

	e.mu.RLock()
	stoppers := make([]func(ctx context.Context) error, len(e.stoppers))
	copy(stoppers, e.stoppers)
	e.mu.RUnlock()

	// Reverse order: last-started stops first.
	for i := len(stoppers) - 1; i >= 0; i-- {
		_ = stoppers[i](ctx)
	}

	if e.onAfterStop != nil {
		_ = e.onAfterStop(ctx)
	}

	e.setState(StateShutdown)
	return nil
}

// State returns the current lifecycle state.
func (e *Engine) State() State {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.state
}

// Module returns a registered module by name, or nil.
func (e *Engine) Module(name string) any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.modules[name]
}

// RegisterModule adds a module to the runtime registry.
func (e *Engine) RegisterModule(name string, module any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.modules[name] = module
}

// SetBeforeStart sets a callback called before the runtime starts.
func (e *Engine) SetBeforeStart(fn func(ctx context.Context) error) {
	e.onBeforeStart = fn
}

// SetAfterStop sets a callback called after the runtime stops.
func (e *Engine) SetAfterStop(fn func(ctx context.Context) error) {
	e.onAfterStop = fn
}

// OnStateChange registers a listener for state transitions.
func (e *Engine) OnStateChange(fn func(old, new State)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stateListeners = append(e.stateListeners, fn)
}

// Uptime returns how long the runtime has been running.
func (e *Engine) Uptime() time.Duration {
	if e.startedAt.IsZero() {
		return 0
	}
	return time.Since(e.startedAt)
}

func (e *Engine) setState(new State) {
	e.mu.Lock()
	old := e.state
	e.state = new
	listeners := make([]func(old, new State), len(e.stateListeners))
	copy(listeners, e.stateListeners)
	e.mu.Unlock()

	for _, fn := range listeners {
		fn(old, new)
	}
}
