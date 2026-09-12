// Package plugin provides the plugin loading framework.
// Supports dynamic loading, versioning, dependency resolution,
// capability discovery, and lifecycle hooks.
// Sandbox-ready architecture for future isolated execution.
package plugin

import (
	"context"
)

// Manifest describes a plugin's metadata.
type Manifest struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Author      string   `json:"author,omitempty"`
	Description string   `json:"description,omitempty"`
	DependsOn   []string `json:"depends_on,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	APIVersion  string   `json:"api_version"`
}

// Plugin is the interface every plugin must implement.
type Plugin interface {
	// Manifest returns the plugin's metadata.
	Manifest() *Manifest

	// Init initializes the plugin with the given context.
	Init(ctx context.Context, host Host) error

	// Start begins plugin operation.
	Start(ctx context.Context) error

	// Stop gracefully shuts down the plugin.
	Stop(ctx context.Context) error
}

// Host provides services to plugins.
type Host interface {
	// GetModule returns a host module by interface name.
	GetModule(name string) (interface{}, bool)

	// Log writes a log message.
	Log(level string, msg string, attrs ...any)

	// GetConfig returns a configuration value.
	GetConfig(key string) string
}

// Loader discovers and loads plugins.
type Loader interface {
	// Discover finds available plugins.
	Discover(ctx context.Context) ([]*Manifest, error)

	// Load loads and initializes a plugin.
	Load(ctx context.Context, name string) (Plugin, error)

	// Unload stops and unloads a plugin.
	Unload(name string) error

	// List returns all loaded plugins.
	List() []Plugin

	// Get returns a plugin by name.
	Get(name string) (Plugin, bool)
}

// Source discovers plugins from a location.
type Source interface {
	// List returns plugin manifests from this source.
	List(ctx context.Context) ([]*Manifest, error)

	// Load returns a plugin implementation.
	Load(ctx context.Context, manifest *Manifest) (Plugin, error)
}
