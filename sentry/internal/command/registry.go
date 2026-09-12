// Package command provides a real command registry implementation.
package command

import (
	"context"
	"fmt"
	"sync"
)

// RegistryImpl implements the Registry interface.
type RegistryImpl struct {
	mu       sync.RWMutex
	handlers map[string]Handler
}

// NewRegistry creates a command registry.
func NewRegistry() *RegistryImpl {
	return &RegistryImpl{
		handlers: make(map[string]Handler),
	}
}

// Register adds a command handler.
func (r *RegistryImpl) Register(handler Handler) error {
	if handler == nil {
		return fmt.Errorf("command: cannot register nil handler")
	}
	name := handler.Name()
	if name == "" {
		return fmt.Errorf("command: handler name is required")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.handlers[name]; exists {
		return fmt.Errorf("command: %q already registered", name)
	}

	r.handlers[name] = handler
	return nil
}

// Unregister removes a command handler.
func (r *RegistryImpl) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.handlers, name)
}

// Execute runs a command by name with parameters.
func (r *RegistryImpl) Execute(ctx context.Context, name string, params map[string]string) (*Result, error) {
	handler, ok := r.Get(name)
	if !ok {
		return nil, fmt.Errorf("command: %q not found", name)
	}

	if err := handler.Validate(params); err != nil {
		return nil, fmt.Errorf("command: %q validation: %w", name, err)
	}

	return handler.Execute(ctx, params)
}

// List returns all registered command names.
func (r *RegistryImpl) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.handlers))
	for name := range r.handlers {
		names = append(names, name)
	}
	return names
}

// Get returns a handler by name.
func (r *RegistryImpl) Get(name string) (Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[name]
	return h, ok
}
