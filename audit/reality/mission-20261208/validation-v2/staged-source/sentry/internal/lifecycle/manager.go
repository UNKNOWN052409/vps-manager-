// Package lifecycle manages the agent's state machine with observable transitions.
package lifecycle

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ManagerImpl implements the Manager interface with a thread-safe state machine.
type ManagerImpl struct {
	mu        sync.RWMutex
	current   State
	listeners []Listener
	chRunning chan struct{}
	chShutdown chan struct{}
}

// NewManager creates a new lifecycle manager.
func NewManager() *ManagerImpl {
	return &ManagerImpl{
		current:   StateUninitialized,
		chRunning: make(chan struct{}),
		chShutdown: make(chan struct{}),
	}
}

// Current returns the current state.
func (m *ManagerImpl) Current() State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

// Transition moves to a new state. Returns error if transition is invalid.
func (m *ManagerImpl) Transition(to State, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	allowed, ok := AllowedTransitions[m.current]
	if !ok {
		return fmt.Errorf("lifecycle: no transitions defined from %s", m.current)
	}

	valid := false
	for _, s := range allowed {
		if s == to {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("lifecycle: invalid transition from %s to %s", m.current, to)
	}

	from := m.current
	m.current = to

	// Notify listeners
	t := Transition{
		From:      from,
		To:        to,
		Reason:    reason,
		Timestamp: time.Now(),
	}
	for _, l := range m.listeners {
		l.OnTransition(t)
	}

	// Signal state-based channels
	if to == StateRunning {
		select {
		case <-m.chRunning:
		default:
			close(m.chRunning)
		}
	}
	if to == StateShutdown {
		select {
		case <-m.chShutdown:
		default:
			close(m.chShutdown)
		}
	}

	return nil
}

// OnStateChange registers a listener for state transitions.
func (m *ManagerImpl) OnStateChange(l Listener) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, l)
}

// IsRunning returns true if the agent is in the running state.
func (m *ManagerImpl) IsRunning() bool {
	return m.Current() == StateRunning
}

// IsShutdown returns true if the agent has shut down.
func (m *ManagerImpl) IsShutdown() bool {
	return m.Current() == StateShutdown
}

// WaitForRunning blocks until the agent enters running state or context expires.
func (m *ManagerImpl) WaitForRunning(ctx context.Context) error {
	if m.IsRunning() {
		return nil
	}
	select {
	case <-m.chRunning:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// WaitForShutdown blocks until the agent shuts down or context expires.
func (m *ManagerImpl) WaitForShutdown(ctx context.Context) error {
	if m.IsShutdown() {
		return nil
	}
	select {
	case <-m.chShutdown:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Reset returns the lifecycle to uninitialized (for restart).
func (m *ManagerImpl) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current = StateUninitialized
	m.chRunning = make(chan struct{})
	m.chShutdown = make(chan struct{})
}
