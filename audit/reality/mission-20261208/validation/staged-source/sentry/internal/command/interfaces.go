// Package command provides the command framework — a registry of typed
// command handlers that the agent can execute. Commands are the primary
// way Nexus instructs the agent to perform actions.
package command

import (
	"context"
)

// Handler executes a specific command type.
type Handler interface {
	// Execute runs the command with the given parameters.
	Execute(ctx context.Context, params map[string]string) (*Result, error)

	// Name returns the command name (e.g., "exec", "write_file").
	Name() string

	// Validate checks if the parameters are valid.
	Validate(params map[string]string) error
}

// Result represents the outcome of a command execution.
type Result struct {
	Success bool   `json:"success"`
	Output  string `json:"output,omitempty"`
}

// Registry maintains the mapping of command names to handlers.
type Registry interface {
	// Register adds a command handler.
	Register(handler Handler) error

	// Unregister removes a command handler.
	Unregister(name string)

	// Execute runs a command by name with parameters.
	Execute(ctx context.Context, name string, params map[string]string) (*Result, error)

	// List returns all registered command names.
	List() []string

	// Get returns a handler by name.
	Get(name string) (Handler, bool)
}

// HandlerFunc wraps a function as a Handler.
type HandlerFunc struct {
	fn   func(ctx context.Context, params map[string]string) (*Result, error)
	name string
}

// NewHandlerFunc creates a Handler from a function.
func NewHandlerFunc(name string, fn func(ctx context.Context, params map[string]string) (*Result, error)) *HandlerFunc {
	return &HandlerFunc{name: name, fn: fn}
}

func (h *HandlerFunc) Execute(ctx context.Context, params map[string]string) (*Result, error) {
	return h.fn(ctx, params)
}

func (h *HandlerFunc) Name() string { return h.name }

func (h *HandlerFunc) Validate(params map[string]string) error { return nil }
