// Package recovery provides the recovery framework — automatic recovery
// from failures, crashes, and degraded states. Monitors component health
// and executes recovery actions when failures are detected.
package recovery

import (
	"context"
	"time"
)

// Strategy defines how to recover from a failure.
type Strategy string

const (
	StrategyRestart    Strategy = "restart"     // restart the component
	StrategyFailover   Strategy = "failover"    // switch to backup
	StrategyDegrade    Strategy = "degrade"     // operate in degraded mode
	StrategyReset      Strategy = "reset"       // reset state
	StrategyReconnect  Strategy = "reconnect"   // reconnect to server
	StrategyReinstall  Strategy = "reinstall"   // reinstall component
	StrategyNone       Strategy = "none"        // no recovery possible
)

// Planner determines what recovery strategy to use.
type Planner interface {
	// Plan returns a recovery plan for the given failure.
	Plan(failure Failure) (*Plan, error)

	// Severity classifies a failure's severity.
	Severity(failure Failure) Severity
}

// Plan describes a recovery action.
type Plan struct {
	ID          string        `json:"id"`
	FailureID   string        `json:"failure_id"`
	Strategy    Strategy      `json:"strategy"`
	Actions     []Action      `json:"actions"`
	Timeout     time.Duration `json:"timeout"`
	AutoExecute bool          `json:"auto_execute"`
}

// Action is a single step in a recovery plan.
type Action struct {
	Type    string            `json:"type"`
	Params  map[string]string `json:"params,omitempty"`
	Timeout time.Duration     `json:"timeout,omitempty"`
}

// Failure describes a component failure.
type Failure struct {
	ID        string    `json:"id"`
	Component string    `json:"component"`
	Error     string    `json:"error"`
	Severity  Severity  `json:"severity"`
	Timestamp time.Time `json:"timestamp"`
	Count     int       `json:"count"` // consecutive failures
}

// Severity of a failure.
type Severity int

const (
	SeverityMinor   Severity = 0
	SeverityWarning Severity = 1
	SeverityCritical Severity = 2
	SeverityFatal   Severity = 3
)

func (s Severity) String() string {
	switch s {
	case SeverityMinor:
		return "minor"
	case SeverityWarning:
		return "warning"
	case SeverityCritical:
		return "critical"
	case SeverityFatal:
		return "fatal"
	default:
		return "unknown"
	}
}

// Executor runs recovery actions.
type Executor interface {
	// Execute runs a recovery action.
	Execute(ctx context.Context, action Action) error

	// Cancel cancels a running recovery.
	Cancel(actionID string) error

	// Status returns the status of a recovery action.
	Status(actionID string) (string, error)
}

// Manager controls the recovery framework.
type Manager interface {
	// RegisterFailure records a failure and triggers recovery.
	RegisterFailure(ctx context.Context, failure Failure) error

	// ExecutePlan runs a recovery plan.
	ExecutePlan(ctx context.Context, plan *Plan) error

	// History returns recent recovery events.
	History() []Event

	// OnRecovery registers a callback for recovery events.
	OnRecovery(fn func(Event))
}

// Event describes a recovery event.
type Event struct {
	Plan      *Plan    `json:"plan,omitempty"`
	Failure   Failure  `json:"failure"`
	Success   bool     `json:"success"`
	Duration  time.Duration `json:"duration"`
	Error     string   `json:"error,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}
