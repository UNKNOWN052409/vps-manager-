// Package gpb implements the Global Performance Budget (Roadmap Part 7 §13–16).
//
// Architecture:
//
//	CPU Budget ─┐
//	Thermal ────┤
//	Memory ─────┤──→ GPB States (FULL → HIGH → NORMAL → LIMITED → SAFE → MINIMUM)
//	Storage ────┤
//	Receiver ───┤
//	Battery ────┤
//	Network ────┘
//
// The Adaptive Engine reads ONLY GPB, not individual budgets.
// One budget. One decision path. Simpler control.
//
// Per roadmap Part 6→7 evolution: replaces 5 independent budgets.
package gpb

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// ── GPB States ──

// State represents the Global Performance Budget level.
type State int

const (
	StateFull    State = 0 // everything good
	StateHigh    State = 1 // slightly constrained
	StateNormal  State = 2 // moderate
	StateLimited State = 3 // constrained
	StateSafe    State = 4 // very constrained, safe mode
	StateMinimum State = 5 // emergency — minimum viable
)

func (s State) String() string {
	switch s {
	case StateFull:
		return "FULL"
	case StateHigh:
		return "HIGH"
	case StateNormal:
		return "NORMAL"
	case StateLimited:
		return "LIMITED"
	case StateSafe:
		return "SAFE"
	case StateMinimum:
		return "MINIMUM"
	default:
		return "UNKNOWN"
	}
}

// BudgetScale maps GPB state to a 0–1 scaling factor for the Adaptive Engine.
func (s State) BudgetScale() float64 {
	switch s {
	case StateFull:
		return 1.0
	case StateHigh:
		return 0.85
	case StateNormal:
		return 0.65
	case StateLimited:
		return 0.40
	case StateSafe:
		return 0.20
	case StateMinimum:
		return 0.05
	default:
		return 0.5
	}
}

// ── Input Metrics ──

// Inputs holds all metrics that contribute to GPB.
// Per roadmap §14: CPU, Thermal, Memory, Storage, Receiver, Battery, Network, Utility.
type Inputs struct {
	CPU              float64 `json:"cpu"`              // 0–100 usage %
	Thermal          float64 `json:"thermal"`          // 0–100 budget (100=good)
	Memory           float64 `json:"memory"`           // 0–100 pressure (0=free)
	Storage          float64 `json:"storage"`          // 0–100 speed (100=fast)
	ReceiverCapacity float64 `json:"receiver_capacity"` // 0–100
	Battery          float64 `json:"battery"`          // 0–100 level %
	BatteryCharging  bool    `json:"battery_charging"`
	NetworkStability float64 `json:"network_stability"` // 0–1 (1=stable)
	Utility          float64 `json:"utility"`           // 0–1 (1=optimal)

	Timestamp time.Time `json:"timestamp"`
}

// ── GPB Engine ──

// Engine computes the Global Performance Budget from all inputs.
// Thread-safe. Idempotent. Deterministic.
type Engine struct {
	mu           sync.Mutex
	currentState State
	prevState    State
	scale        float64

	// Smoothing — per roadmap §13: combine into ONE budget.
	ewmaScale *ewma

	// Callbacks.
	onChange func(old, new State)

	log func(format string, v ...interface{})
}

// Option configures the GPB engine.
type Option func(*Engine)

// WithLogger sets the log function.
func WithLogger(logFn func(format string, v ...interface{})) Option {
	return func(e *Engine) {
		e.log = logFn
	}
}

// OnStateChange registers a callback for GPB state transitions.
func OnStateChange(fn func(old, new State)) Option {
	return func(e *Engine) {
		e.onChange = fn
	}
}

// New creates a GPB engine with initial state FULL.
func New(opts ...Option) *Engine {
	e := &Engine{
		currentState: StateFull,
		prevState:    StateFull,
		scale:        1.0,
		ewmaScale:    newEWMA(0.125),
		log:          func(format string, v ...interface{}) {},
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// Update computes GPB from the given inputs and returns the new state.
// Per roadmap §14: Every metric contributes to GPB.
// Per roadmap §15: Adaptive Engine reads only GPB. Not individual budgets.
func (e *Engine) Update(in Inputs) State {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.prevState = e.currentState

	// ── Compute individual constraint scores (0–1, 1=perfect) ──

	// CPU: lower usage → higher score.
	cpuScore := 1.0
	if in.CPU > 90.0 {
		cpuScore = 0.05
	} else if in.CPU > 80.0 {
		cpuScore = 0.10
	} else if in.CPU > 30.0 {
		cpuScore = 1.0 - (in.CPU-30.0)/50.0
	}

	// Thermal: higher budget → higher score.
	thermalScore := clamp(in.Thermal/100.0, 0, 1)

	// Memory: lower pressure → higher score.
	memScore := 1.0
	if in.Memory > 90.0 {
		memScore = 0.0
	} else if in.Memory > 60.0 {
		memScore = 1.0 - (in.Memory-60.0)/30.0
	}

	// Storage: higher speed → higher score. Default 1.0 if unset (0).
	storageScore := in.Storage / 100.0
	if in.Storage <= 0 {
		storageScore = 1.0
	}
	storageScore = clamp(storageScore, 0, 1)

	// Battery.
	batteryScore := 1.0
	if !in.BatteryCharging && in.Battery < 20.0 {
		batteryScore = 0.1
	} else if !in.BatteryCharging && in.Battery < 50.0 {
		batteryScore = 0.5
	}

	// Receiver capacity. Default 1.0 if unset.
	receiverScore := in.ReceiverCapacity / 100.0
	if in.ReceiverCapacity <= 0 {
		receiverScore = 1.0
	}
	receiverScore = clamp(receiverScore, 0, 1)

	// Network stability. Default 1.0 if unset.
	netScore := in.NetworkStability
	if in.NetworkStability <= 0 {
		netScore = 1.0
	}
	netScore = clamp(netScore, 0, 1)

	// Utility. Default 1.0 if unset.
	utilScore := in.Utility
	if in.Utility <= 0 {
		utilScore = 1.0
	}
	utilScore = clamp(utilScore, 0, 1)

	// ── GPB = minimum of all scored inputs ──
	// Per roadmap §5: GPB = minimum(CPU, Thermal, Memory, Receiver, Bandwidth)
	rawScore := minFloat(cpuScore, thermalScore, memScore, storageScore, receiverScore, batteryScore, netScore, utilScore)

	// Smooth with EWMA — prevents oscillation.
	e.scale = e.ewmaScale.sample(rawScore)

	// Map to state.
	e.currentState = stateFromScale(e.scale)

	// Log transition.
	if e.currentState != e.prevState {
		e.log("[GPB] %s → %s (raw=%.2f, smooth=%.2f)", e.prevState, e.currentState, rawScore, e.scale)
		if e.onChange != nil {
			e.onChange(e.prevState, e.currentState)
		}
	}

	return e.currentState
}

// State returns the current GPB state.
func (e *Engine) State() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.currentState
}

// Scale returns the current budget scale (0.0–1.0).
func (e *Engine) Scale() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scale
}

// Stats returns a snapshot of GPB engine state.
func (e *Engine) Stats() map[string]interface{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	return map[string]interface{}{
		"state":      e.currentState.String(),
		"scale":      math.Round(e.scale*1000) / 1000,
		"prev_state": e.prevState.String(),
	}
}

// ── Helpers ──

func stateFromScale(scale float64) State {
	switch {
	case scale >= 0.90:
		return StateFull
	case scale >= 0.75:
		return StateHigh
	case scale >= 0.55:
		return StateNormal
	case scale >= 0.30:
		return StateLimited
	case scale >= 0.10:
		return StateSafe
	default:
		return StateMinimum
	}
}

func minFloat(vals ...float64) float64 {
	min := vals[0]
	for _, v := range vals[1:] {
		if v < min {
			min = v
		}
	}
	return min
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ── EWMA (private, lightweight) ──

type ewma struct {
	alpha float64
	value float64
	set   bool
}

func newEWMA(alpha float64) *ewma {
	return &ewma{alpha: alpha}
}

func (e *ewma) sample(value float64) float64 {
	if !e.set {
		e.value = value
		e.set = true
		return e.value
	}
	e.value = (1-e.alpha)*e.value + e.alpha*value
	return e.value
}

// Ensure Stringer interface.
var _ fmt.Stringer = (*State)(nil)
