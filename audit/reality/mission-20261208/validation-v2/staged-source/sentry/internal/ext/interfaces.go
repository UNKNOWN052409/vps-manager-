// Package ext provides the extension framework for Fabric Runtime.
// Extensions add optional capabilities without modifying core modules.
// They follow the same lifecycle and interface patterns as core modules
// but are loaded separately and can be enabled/disabled at runtime.
package ext

import (
	"context"
)

// Status describes an extension's operational state.
type Status int

const (
	StatusDisabled Status = iota
	StatusEnabled
	StatusError
)

// Extension is the interface every extension must implement.
type Extension interface {
	// ID returns the extension's unique identifier.
	ID() string

	// Name returns the human-readable name.
	Name() string

	// Description returns a short description.
	Description() string

	// Init initializes the extension.
	Init(ctx context.Context, host Host) error

	// Start begins extension operation.
	Start(ctx context.Context) error

	// Stop gracefully shuts down the extension.
	Stop(ctx context.Context) error

	// Status returns the extension's current status.
	Status() Status
}

// Host provides services to extensions.
type Host interface {
	// GetModule returns a host module by name.
	GetModule(name string) (interface{}, bool)

	// RegisterAPI registers a public API endpoint.
	RegisterAPI(api API)

	// Log writes a log message.
	Log(level string, msg string, attrs ...interface{})

	// GetConfig returns a configuration value.
	GetConfig(key string) string
}

// API describes a public API registered by an extension.
type API struct {
	// Name is the API identifier.
	Name string

	// Version is the API version.
	Version string

	// Handler is the API implementation.
	Handler interface{}

	// Description explains what this API does.
	Description string
}

// Registry manages extension lifecycle.
type Registry interface {
	// Register adds an extension.
	Register(ext Extension) error

	// Unregister removes an extension.
	Unregister(id string) error

	// Enable activates an extension.
	Enable(id string) error

	// Disable deactivates an extension.
	Disable(id string) error

	// Get returns an extension by ID.
	Get(id string) (Extension, bool)

	// List returns all registered extensions.
	List() []Extension
}

// ConfigManager manages extension configuration.
type ConfigManager interface {
	// ExtensionConfig returns config for a specific extension.
	ExtensionConfig(extID string) (map[string]string, error)

	// SetExtensionConfig sets config for an extension.
	SetExtensionConfig(extID string, config map[string]string) error

	// GlobalConfig returns shared extension configuration.
	GlobalConfig() map[string]string
}
