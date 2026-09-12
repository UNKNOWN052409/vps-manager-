// Package ext provides the extension framework implementation.
package ext

import (
	"context"
	"fmt"
	"sync"
)

// RegistryImpl implements the Registry interface.
type RegistryImpl struct {
	mu         sync.RWMutex
	extensions map[string]Extension
	host       Host
}

// NewRegistry creates an extension registry.
func NewRegistry() *RegistryImpl {
	return &RegistryImpl{
		extensions: make(map[string]Extension),
	}
}

// Register adds an extension.
func (r *RegistryImpl) Register(ext Extension) error {
	if ext == nil || ext.ID() == "" {
		return fmt.Errorf("ext: invalid extension")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.extensions[ext.ID()]; exists {
		return fmt.Errorf("ext: %q already registered", ext.ID())
	}

	r.extensions[ext.ID()] = ext
	return nil
}

// Unregister removes an extension.
func (r *RegistryImpl) Unregister(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	ext, ok := r.extensions[id]
	if !ok {
		return fmt.Errorf("ext: %q not found", id)
	}

	if err := ext.Stop(context.Background()); err != nil {
		return err
	}

	delete(r.extensions, id)
	return nil
}

// Enable activates an extension.
func (r *RegistryImpl) Enable(id string) error {
	r.mu.RLock()
	ext, ok := r.extensions[id]
	r.mu.RUnlock()

	if !ok {
		return fmt.Errorf("ext: %q not found", id)
	}

	return ext.Start(context.Background())
}

// Disable deactivates an extension.
func (r *RegistryImpl) Disable(id string) error {
	r.mu.RLock()
	ext, ok := r.extensions[id]
	r.mu.RUnlock()

	if !ok {
		return fmt.Errorf("ext: %q not found", id)
	}

	return ext.Stop(context.Background())
}

// Get returns an extension by ID.
func (r *RegistryImpl) Get(id string) (Extension, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ext, ok := r.extensions[id]
	return ext, ok
}

// List returns all registered extensions.
func (r *RegistryImpl) List() []Extension {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Extension, 0, len(r.extensions))
	for _, ext := range r.extensions {
		out = append(out, ext)
	}
	return out
}

// SetHost sets the host interface for extensions.
func (r *RegistryImpl) SetHost(h Host) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.host = h
}
