// Package plugin provides a real plugin loader framework.
package plugin

import (
	"context"
	"fmt"
	"sync"
)

// LoaderImpl implements the Loader interface.
type LoaderImpl struct {
	mu      sync.RWMutex
	plugins map[string]Plugin
	sources []Source
}

// NewLoader creates a plugin loader.
func NewLoader() *LoaderImpl {
	return &LoaderImpl{
		plugins: make(map[string]Plugin),
	}
}

// AddSource registers a plugin source.
func (l *LoaderImpl) AddSource(src Source) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sources = append(l.sources, src)
}

// Discover finds available plugins from all sources.
func (l *LoaderImpl) Discover(ctx context.Context) ([]*Manifest, error) {
	l.mu.RLock()
	sources := make([]Source, len(l.sources))
	copy(sources, l.sources)
	l.mu.RUnlock()

	var allManifests []*Manifest
	for _, src := range sources {
		manifests, err := src.List(ctx)
		if err != nil {
			continue // Skip unavailable sources
		}
		allManifests = append(allManifests, manifests...)
	}

	return allManifests, nil
}

// Load loads and initializes a plugin from all sources.
func (l *LoaderImpl) Load(ctx context.Context, name string) (Plugin, error) {
	// Check if already loaded
	l.mu.RLock()
	if p, ok := l.plugins[name]; ok {
		l.mu.RUnlock()
		return p, nil
	}
	l.mu.RUnlock()

	// Discover and find matching plugin
	manifests, err := l.Discover(ctx)
	if err != nil {
		return nil, fmt.Errorf("plugin: discover: %w", err)
	}

	var matchingManifest *Manifest
	for _, m := range manifests {
		if m.Name == name {
			matchingManifest = m
			break
		}
	}

	if matchingManifest == nil {
		return nil, fmt.Errorf("plugin: %q not found", name)
	}

	// Load from source
	l.mu.RLock()
	sources := make([]Source, len(l.sources))
	copy(sources, l.sources)
	l.mu.RUnlock()

	var plugin Plugin
	for _, src := range sources {
		p, err := src.Load(ctx, matchingManifest)
		if err != nil {
			continue
		}
		plugin = p
		break
	}

	if plugin == nil {
		return nil, fmt.Errorf("plugin: %q failed to load from any source", name)
	}

	// Initialize
	if err := plugin.Init(ctx, &simpleHost{}); err != nil {
		return nil, fmt.Errorf("plugin: %q init: %w", name, err)
	}

	// Start
	if err := plugin.Start(ctx); err != nil {
		return nil, fmt.Errorf("plugin: %q start: %w", name, err)
	}

	l.mu.Lock()
	l.plugins[name] = plugin
	l.mu.Unlock()

	return plugin, nil
}

// Unload stops and unloads a plugin.
func (l *LoaderImpl) UnloadAll() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	for name, p := range l.plugins {
		if err := p.Stop(context.Background()); err != nil {
			return err
		}
		delete(l.plugins, name)
	}
	return nil
}

func (l *LoaderImpl) Unload(name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	plugin, ok := l.plugins[name]
	if !ok {
		return fmt.Errorf("plugin: %q not loaded", name)
	}

	if err := plugin.Stop(context.Background()); err != nil {
		return fmt.Errorf("plugin: %q stop: %w", name, err)
	}

	delete(l.plugins, name)
	return nil
}

// List returns all loaded plugins.
func (l *LoaderImpl) List() []Plugin {
	l.mu.RLock()
	defer l.mu.RUnlock()

	out := make([]Plugin, 0, len(l.plugins))
	for _, p := range l.plugins {
		out = append(out, p)
	}
	return out
}

// Get returns a plugin by name.
func (l *LoaderImpl) Get(name string) (Plugin, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	p, ok := l.plugins[name]
	return p, ok
}

// simpleHost implements Host for plugin initialization.
type simpleHost struct{}

func (h *simpleHost) GetModule(name string) (interface{}, bool) {
	return nil, false
}

func (h *simpleHost) Log(level string, msg string, attrs ...any) {
	// Default to no-op; real host would log through the logging system
}

func (h *simpleHost) GetConfig(key string) string {
	return ""
}
