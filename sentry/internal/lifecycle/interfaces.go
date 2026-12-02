// Package lifecycle manages the agent's state machine.
// Every state transition is observable via the event bus.
package lifecycle

import (
	"context"
	"time"
)

// State defines the agent lifecycle stages.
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

// String returns a human-readable state name.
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

// Transition represents a state change.
type Transition struct {
	From      State
	To        State
	Reason    string
	Timestamp time.Time
}

// Listener receives state transitions.
type Listener interface {
	OnTransition(t Transition)
}

// Manager controls the agent lifecycle state machine.
type Manager interface {
	// Current returns the current state.
	Current() State

	// Transition moves to a new state. Returns error if transition is invalid.
	Transition(to State, reason string) error

	// OnStateChange registers a listener for state transitions.
	OnStateChange(l Listener)

	// IsRunning returns true if the agent is in the running state.
	IsRunning() bool

	// IsShutdown returns true if the agent has shut down.
	IsShutdown() bool

	// WaitForRunning blocks until the agent enters running state or context expires.
	WaitForRunning(ctx context.Context) error

	// WaitForShutdown blocks until the agent shuts down or context expires.
	WaitForShutdown(ctx context.Context) error

	// Reset returns the lifecycle to uninitialized (for restart).
	Reset()
}

// AllowedTransitions defines valid state transitions.
var AllowedTransitions = map[State][]State{
	StateUninitialized: {StateInitializing},
	StateInitializing:  {StateConnecting, StateFailed},
	StateConnecting:    {StateAuthenticating, StateFailed},
	StateAuthenticating: {StateRunning, StateFailed},
	StateRunning:       {StateDraining, StateFailed},
	StateDraining:      {StateShutdown, StateFailed},
	StateShutdown:      {},
	StateFailed:        {StateUninitialized},
}
