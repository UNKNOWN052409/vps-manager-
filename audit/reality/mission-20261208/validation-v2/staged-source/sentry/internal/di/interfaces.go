// Package di provides a lightweight dependency injection container.
// Modules register their implementations as interfaces; the DI container
// resolves dependencies and provides lifecycle management.
//
// Architecture: Constructor-based DI with explicit wiring.
// No reflection magic. No global state.
package di

import (
	"context"
	"fmt"
)

// Container is the dependency injection container.
// It holds interface→implementation mappings and manages lifecycle.
type Container struct {
	registrations map[string]Registration
	instances     map[string]interface{}
	order         []string
}

// Registration binds an interface name to a factory function.
type Registration struct {
	Name    string
	Factory func(*Container) (interface{}, error)
	Lifetime Lifetime
}

// Lifetime determines when instances are created.
type Lifetime int

const (
	// Singleton: one instance, created on first resolution.
	Singleton Lifetime = iota
	// Transient: new instance per resolution.
	Transient
)

// New creates a new DI container.
func New() *Container {
	return &Container{
		registrations: make(map[string]Registration),
		instances:     make(map[string]interface{}),
	}
}

// Register adds a factory for an interface.
func (c *Container) Register(name string, factory func(*Container) (interface{}, error)) {
	c.RegisterLifetime(name, factory, Singleton)
}

// RegisterLifetime adds a factory with explicit lifetime.
func (c *Container) RegisterLifetime(name string, factory func(*Container) (interface{}, error), lifetime Lifetime) {
	c.registrations[name] = Registration{
		Name:    name,
		Factory: factory,
		Lifetime: lifetime,
	}
	c.order = append(c.order, name)
}

// Resolve returns an implementation for the given interface name.
func (c *Container) Resolve(name string) (interface{}, error) {
	reg, ok := c.registrations[name]
	if !ok {
		return nil, fmt.Errorf("di: no registration for %q", name)
	}

	if reg.Lifetime == Singleton {
		if inst, ok := c.instances[name]; ok {
			return inst, nil
		}
	}

	inst, err := reg.Factory(c)
	if err != nil {
		return nil, fmt.Errorf("di: factory for %q failed: %w", name, err)
	}

	if reg.Lifetime == Singleton {
		c.instances[name] = inst
	}

	return inst, nil
}

// MustResolve resolves or panics (for startup wiring).
func (c *Container) MustResolve(name string) interface{} {
	inst, err := c.Resolve(name)
	if err != nil {
		panic(fmt.Sprintf("di: must resolve %q: %v", name, err))
	}
	return inst
}

// MustRegister registers a singleton factory (panics on duplicate).
func (c *Container) MustRegister(name string, factory func(*Container) (interface{}, error)) {
	if _, ok := c.registrations[name]; ok {
		panic(fmt.Sprintf("di: duplicate registration: %q", name))
	}
	c.Register(name, factory)
}

// StartAll calls OnStart on all started instances that implement LifecycleHook.
func (c *Container) StartAll(ctx context.Context) error {
	for _, name := range c.order {
		if inst, ok := c.instances[name]; ok {
			if h, ok := inst.(interface{ OnStart(context.Context) error }); ok {
				if err := h.OnStart(ctx); err != nil {
					return fmt.Errorf("di: start %q: %w", name, err)
				}
			}
		}
	}
	return nil
}

// StopAll calls OnStop on all started instances that implement LifecycleHook.
func (c *Container) StopAll(ctx context.Context) error {
	var lastErr error
	// Stop in reverse order.
	for i := len(c.order) - 1; i >= 0; i-- {
		name := c.order[i]
		if inst, ok := c.instances[name]; ok {
			if h, ok := inst.(interface{ OnStop(context.Context) error }); ok {
				if err := h.OnStop(ctx); err != nil {
					lastErr = err
				}
			}
		}
	}
	return lastErr
}

// Registered returns all registered interface names.
func (c *Container) Registered() []string {
	names := make([]string, len(c.order))
	copy(names, c.order)
	return names
}

// Standard interface names used across the system.
const (
	InterfaceRuntime    = "runtime"
	InterfaceConfig     = "config"
	InterfaceLifecycle  = "lifecycle"
	InterfaceEventBus   = "event_bus"
	InterfaceMessageBus = "message_bus"
	InterfaceTransport  = "transport"
	InterfaceConnMgr    = "connection_manager"
	InterfaceIdentity   = "identity"
	InterfaceAuth       = "auth"
	InterfaceAuthz      = "authz"
	InterfaceCapability = "capability"
	InterfaceCommand    = "command_registry"
	InterfaceExecutor   = "executor"
	InterfaceSession    = "session"
	InterfaceLogger     = "logger"
	InterfaceMetrics    = "metrics"
	InterfaceHealth     = "health"
	InterfaceFilesystem = "filesystem"
	InterfaceStorage    = "storage"
	InterfaceSecrets    = "secrets"
	InterfaceCerts      = "certs"
	InterfaceEnv        = "env"
	InterfacePlugin     = "plugin_loader"
	InterfaceStreamMgr  = "stream_manager"
	InterfaceWorkload   = "workload"
	InterfaceTerminal   = "terminal"
	InterfaceRecovery   = "recovery"
	InterfaceState      = "state_manager"
)
