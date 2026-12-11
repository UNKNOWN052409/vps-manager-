// Package recovery provides a real recovery framework.
package recovery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	mrand "math/rand/v2"
	"sync"
	"time"

	"github.com/omega-vps/sentry/internal/lifecycle"
	"github.com/omega-vps/sentry/internal/transport"
)

// ManagerImpl implements the Manager interface.
type ManagerImpl struct {
	mu           sync.RWMutex
	history      []Event
	maxHistory   int
	listeners    []func(Event)
	transportMgr transport.Manager
	lifecycleMgr lifecycle.Manager
}

// NewManager creates a recovery manager.
func NewManager(transportMgr transport.Manager, lifecycleMgr lifecycle.Manager) *ManagerImpl {
	return &ManagerImpl{
		maxHistory:   100,
		transportMgr: transportMgr,
		lifecycleMgr: lifecycleMgr,
	}
}

// RegisterFailure records a failure and triggers recovery.
func (m *ManagerImpl) RegisterFailure(ctx context.Context, failure Failure) error {
	// Log the failure
	slog.Warn("[Recovery] Failure registered",
		"component", failure.Component,
		"error", failure.Error,
		"severity", failure.Severity,
		"count", failure.Count,
	)

	// Auto-plan based on severity
	plan, err := m.autoPlan(failure)
	if err != nil {
		return fmt.Errorf("recovery: plan: %w", err)
	}

	return m.ExecutePlan(ctx, plan)
}

// ExecutePlan runs a recovery plan.
func (m *ManagerImpl) ExecutePlan(ctx context.Context, plan *Plan) error {
	if plan == nil {
		return fmt.Errorf("recovery: nil plan")
	}

	slog.Info("[Recovery] Executing plan",
		"id", plan.ID,
		"strategy", plan.Strategy,
		"actions", len(plan.Actions),
	)

	start := time.Now()
	event := Event{
		Plan:      plan,
		Failure:   Failure{ID: plan.FailureID},
		Timestamp: time.Now(),
	}

	for i, action := range plan.Actions {
		slog.Info("[Recovery] Running action",
			"plan", plan.ID,
			"action", i,
			"type", action.Type,
		)

		// Execute action with timeout
		actionCtx, cancel := context.WithTimeout(ctx, action.Timeout)
		err := m.executeAction(actionCtx, action)
		cancel()

		if err != nil {
			event.Success = false
			event.Error = fmt.Sprintf("action %d: %s", i, err.Error())
			m.recordEvent(event)
			return fmt.Errorf("recovery: plan %s action %d: %w", plan.ID, i, err)
		}
	}

	event.Success = true
	event.Duration = time.Since(start)
	m.recordEvent(event)

	return nil
}

// History returns recent recovery events.
func (m *ManagerImpl) History() []Event {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Event, len(m.history))
	copy(out, m.history)
	return out
}

// OnRecovery registers a callback for recovery events.
func (m *ManagerImpl) OnRecovery(fn func(Event)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, fn)
}

func (m *ManagerImpl) autoPlan(failure Failure) (*Plan, error) {
	plan := &Plan{
		ID: "recovery-" + recoveryGenerateID(),
		FailureID:   failure.ID,
		Timeout:     30 * time.Second,
		AutoExecute: true,
	}

	switch failure.Severity {
	case SeverityMinor, SeverityWarning:
		plan.Strategy = StrategyReconnect
		plan.Actions = []Action{
			{Type: "retry", Timeout: 5 * time.Second},
			{Type: "reconnect", Timeout: 10 * time.Second},
		}
	case SeverityCritical:
		plan.Strategy = StrategyRestart
		plan.Actions = []Action{
			{Type: "stop", Timeout: 5 * time.Second},
			{Type: "reset", Timeout: 2 * time.Second},
			{Type: "start", Timeout: 10 * time.Second},
		}
	case SeverityFatal:
		plan.Strategy = StrategyNone
		plan.Actions = []Action{
			{Type: "report", Timeout: 5 * time.Second},
		}
	default:
		plan.Strategy = StrategyNone
		plan.Actions = []Action{
			{Type: "retry", Timeout: 5 * time.Second},
		}
	}

	return plan, nil
}

func (m *ManagerImpl) executeAction(ctx context.Context, action Action) error {
	switch action.Type {
	case "retry":
		return m.executeRetry(ctx, action)
	case "reconnect":
		return m.executeReconnect(ctx, action)
	case "stop":
		return m.executeStop(ctx, action)
	case "reset":
		return m.executeReset(ctx, action)
	case "start":
		return m.executeStart(ctx, action)
	case "report":
		return m.executeReport(ctx, action)
	default:
		return fmt.Errorf("unknown action type: %s", action.Type)
	}
}

func (m *ManagerImpl) executeRetry(ctx context.Context, action Action) error {
	// If no transport manager available, retry is trivially successful
	if m.transportMgr == nil {
		slog.Warn("[Recovery] Retry requested but no transport manager available")
		return nil
	}

	// Exponential backoff with jitter: base 1s, max 60s
	baseDelay := 1 * time.Second
	maxDelay := 60 * time.Second
	maxRetries := 5

	for attempt := 0; attempt < maxRetries; attempt++ {
		// Check if context is already cancelled
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// Compute delay with jitter
		delay := time.Duration(math.Pow(2, float64(attempt))) * baseDelay
		if delay > maxDelay {
			delay = maxDelay
		}
		// Add jitter: +/- 50%
		jitter := time.Duration(mrand.Float64() * float64(delay) * 0.5)
		delay = delay - jitter + time.Duration(mrand.Float64()*float64(delay)*0.5)

		select {
		case <-time.After(delay):
			// Attempt reconnection
			if m.transportMgr != nil {
				if err := m.transportMgr.Reconnect(ctx); err != nil {
					slog.Warn("[Recovery] Retry attempt failed", "attempt", attempt, "error", err)
					continue
				}
				return nil
			}
			return nil // no transport manager, consider it succeeded
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fmt.Errorf("retry: max attempts reached")
}

func (m *ManagerImpl) executeReconnect(ctx context.Context, action Action) error {
	if m.transportMgr == nil {
		slog.Warn("[Recovery] Reconnect requested but no transport manager available")
		return nil
	}
	return m.transportMgr.Reconnect(ctx)
}

func (m *ManagerImpl) executeStop(ctx context.Context, action Action) error {
	if m.lifecycleMgr == nil {
		slog.Warn("[Recovery] Stop requested but no lifecycle manager available")
		return nil
	}
	return m.lifecycleMgr.Transition(lifecycle.StateShutdown, "recovery: stop requested")
}

func (m *ManagerImpl) executeReset(ctx context.Context, action Action) error {
	if m.lifecycleMgr == nil {
		slog.Warn("[Recovery] Reset requested but no lifecycle manager available")
		return nil
	}
	m.lifecycleMgr.Reset()
	return nil
}

func (m *ManagerImpl) executeStart(ctx context.Context, action Action) error {
	if m.lifecycleMgr == nil {
		slog.Warn("[Recovery] Start requested but no lifecycle manager available")
		return nil
	}
	return m.lifecycleMgr.Transition(lifecycle.StateRunning, "recovery: start requested")
}

func (m *ManagerImpl) executeReport(ctx context.Context, action Action) error {
	slog.Error("[Recovery] Fatal failure — no recovery possible",
		"plan", "n/a",
	)
	return nil
}

func (m *ManagerImpl) recordEvent(e Event) {
	m.mu.Lock()
	m.history = append(m.history, e)
	if len(m.history) > m.maxHistory {
		m.history = m.history[len(m.history)-m.maxHistory:]
	}

	listeners := make([]func(Event), len(m.listeners))
	copy(listeners, m.listeners)
	m.mu.Unlock()

	for _, fn := range listeners {
		fn(e)
	}
}

// recoveryGenerateID returns a cryptographically random hex string for plan IDs.
func recoveryGenerateID() string {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	if err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
