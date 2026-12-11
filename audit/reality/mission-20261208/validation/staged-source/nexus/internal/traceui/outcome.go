package traceui

import (
	"errors"
	"math"
	"time"
)

// Estimate describes a plan. Neither field contributes to actual outcome totals.
// A nil value means unknown; a pointer to zero is a known zero estimate.
type Estimate struct {
	CostUSD    *float64 `json:"cost_usd"`
	DurationMs *int64   `json:"duration_ms"`
}

type OutcomeStatus string

const (
	OutcomeCompleted OutcomeStatus = "completed"
	OutcomeFailed    OutcomeStatus = "failed"
	OutcomeCancelled OutcomeStatus = "cancelled"
)

// MeasuredOutcome must be supplied by the execution adapter after an attempt ends.
// ElapsedMs is the full observed duration; CostUSD remains nil without a measured
// cost source. A planned price is never an actual cost measurement.
type MeasuredOutcome struct {
	Status      OutcomeStatus `json:"status"`
	ElapsedMs   int64         `json:"elapsed_ms"`
	CostUSD     *float64      `json:"cost_usd"`
	CompletedAt time.Time     `json:"completed_at"`
}

// UnverifiedReport preserves the status of a legacy caller without treating its
// ambiguous cost/time arguments as measurements.
type UnverifiedReport struct {
	Status string `json:"status"`
}

func validCost(v *float64) bool {
	return v == nil || (!math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0)
}

func copyCost(v *float64) *float64 {
	if v == nil {
		return nil
	}
	value := *v
	return &value
}

func copyDuration(v *int64) *int64 {
	if v == nil {
		return nil
	}
	value := *v
	return &value
}

func validMeasuredOutcome(o *MeasuredOutcome) bool {
	if o == nil || o.ElapsedMs < 0 || o.CompletedAt.IsZero() || !validCost(o.CostUSD) {
		return false
	}
	return o.Status == OutcomeCompleted || o.Status == OutcomeFailed || o.Status == OutcomeCancelled
}

func hasMeasuredOutcome(t *Trace) bool {
	return t != nil && validMeasuredOutcome(t.Outcome) && t.Status == string(t.Outcome.Status)
}

// SetEstimate attaches planning data without completing the trace.
func (b *Builder) SetEstimate(e Estimate) error {
	if !validCost(e.CostUSD) || (e.DurationMs != nil && *e.DurationMs < 0) {
		return errors.New("invalid trace estimate")
	}
	if b.trace.Outcome != nil {
		return errors.New("cannot change a completed trace estimate")
	}
	b.trace.Estimate = &Estimate{CostUSD: copyCost(e.CostUSD), DurationMs: copyDuration(e.DurationMs)}
	return nil
}

// Plan records a placement plan, including an empty plan, without an outcome.
func (b *Builder) Plan(e Estimate) error {
	if err := b.SetEstimate(e); err != nil {
		return err
	}
	b.trace.Status = "planned"
	b.trace.CompletedAt = nil
	b.trace.UnverifiedReport = nil
	b.trace.TotalCost, b.trace.TotalTimeMs = 0, 0
	return nil
}

// FailPlanning records rejection before execution. It is not a measured failed
// execution and has no completed timestamp, duration, or actual cost.
func (b *Builder) FailPlanning() error {
	if b.trace.Outcome != nil {
		return errors.New("cannot replace a measured outcome with a planning failure")
	}
	b.trace.Status = "planning_failed"
	b.trace.CompletedAt = nil
	b.trace.UnverifiedReport = nil
	b.trace.TotalCost, b.trace.TotalTimeMs = 0, 0
	return nil
}

func (b *Builder) CompleteOutcome(o MeasuredOutcome) error {
	if b.trace.Outcome != nil {
		return errors.New("trace already has a measured outcome")
	}
	if o.CompletedAt.IsZero() {
		o.CompletedAt = time.Now()
	}
	if !validMeasuredOutcome(&o) {
		return errors.New("invalid measured trace outcome")
	}
	o.CostUSD = copyCost(o.CostUSD)
	b.trace.Outcome = &o
	b.trace.Status = string(o.Status)
	b.trace.CompletedAt = &o.CompletedAt
	b.trace.UnverifiedReport = nil
	b.trace.TotalCost = 0
	if o.CostUSD != nil {
		b.trace.TotalCost = *o.CostUSD
	}
	b.trace.TotalTimeMs = o.ElapsedMs
	return nil
}

func cloneTrace(t *Trace) *Trace {
	if t == nil {
		return nil
	}
	out := *t
	out.Decisions = append(make([]Decision, 0, len(t.Decisions)), t.Decisions...)
	for i := range out.Decisions {
		out.Decisions[i].Alternatives = append([]string(nil), t.Decisions[i].Alternatives...)
	}
	out.Candidates = append(make([]Candidate, 0, len(t.Candidates)), t.Candidates...)
	out.Recoveries = append([]Recovery(nil), t.Recoveries...)
	out.OutputIDs = append([]string(nil), t.OutputIDs...)
	if t.Estimate != nil {
		out.Estimate = &Estimate{CostUSD: copyCost(t.Estimate.CostUSD), DurationMs: copyDuration(t.Estimate.DurationMs)}
	}
	if t.Outcome != nil {
		o := *t.Outcome
		o.CostUSD = copyCost(o.CostUSD)
		out.Outcome = &o
	}
	if t.CompletedAt != nil {
		at := *t.CompletedAt
		out.CompletedAt = &at
	}
	if t.UnverifiedReport != nil {
		report := *t.UnverifiedReport
		out.UnverifiedReport = &report
	}
	return &out
}
