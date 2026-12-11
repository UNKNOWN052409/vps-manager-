// Package health provides the health check framework — each component
// reports its health, and the health manager aggregates them into a
// system-wide health status. Exposes health endpoints for monitoring.
package health

import (
	"context"
	"time"
)

// Status represents the health status of a component.
type Status int

const (
	StatusHealthy   Status = 0
	StatusDegraded  Status = 1
	StatusUnhealthy Status = 2
	StatusUnknown   Status = 3
)

// String returns the status as a string.
func (s Status) String() string {
	switch s {
	case StatusHealthy:
		return "healthy"
	case StatusDegraded:
		return "degraded"
	case StatusUnhealthy:
		return "unhealthy"
	case StatusUnknown:
		return "unknown"
	default:
		return "unknown"
	}
}

// Check represents a single health check result.
type Check struct {
	Name      string    `json:"name"`
	Status    Status    `json:"status"`
	Message   string    `json:"message,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
	Duration  time.Duration `json:"duration,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Report aggregates all component health checks.
type Report struct {
	Status    Status    `json:"status"`
	Checks    []Check   `json:"checks"`
	CheckedAt time.Time `json:"checked_at"`
	Uptime    time.Duration `json:"uptime"`
}

// Checker performs a health check for a component.
type Checker interface {
	// Health returns the current health status.
	Health(ctx context.Context) Check
}

// CheckerFunc wraps a function as a Checker.
type CheckerFunc func(ctx context.Context) Check

func (f CheckerFunc) Health(ctx context.Context) Check {
	return f(ctx)
}

// Manager aggregates checks and produces a system health report.
type Manager interface {
	// Register adds a health checker for a component.
	Register(name string, checker Checker)

	// Unregister removes a health checker.
	Unregister(name string)

	// Run performs all registered checks.
	Run(ctx context.Context) *Report

	// RunAsync runs checks asynchronously and returns a channel.
	RunAsync(ctx context.Context) <-chan *Report

	// Status returns the aggregated system status.
	Status() Status

	// IsHealthy returns true if all checks pass.
	IsHealthy() bool

	// OnChange registers a callback for health status changes.
	OnChange(fn func(old, new Status))

	// Start begins periodic health checking.
	Start(ctx context.Context, interval time.Duration)

	// Stop stops periodic health checking.
	Stop()
}
