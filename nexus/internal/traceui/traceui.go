// Package traceui implements the Trace UI — a web-based interface that explains
// every execution decision Fabric makes: why a Cell was selected, what alternatives
// existed, what it cost, what failed, how recovery worked, and where outputs are.
//
// The UI is served as an embedded single-page HTML application.
package traceui

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"
)

//go:embed static/*
var staticFiles embed.FS

// ── Trace Types ──

// Trace separates planning evidence from measured execution outcomes.
type Trace struct {
	IntentID    string     `json:"intent_id"`
	Label       string     `json:"label"`
	Goal        string     `json:"goal"`
	SubmittedAt time.Time  `json:"submitted_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Status      string     `json:"status"` // planned, planning_failed, running, completed, failed, cancelled, unverified

	// Decision chain
	Decisions []Decision `json:"decisions"`

	Estimate         *Estimate         `json:"estimate,omitempty"`
	Outcome          *MeasuredOutcome  `json:"outcome,omitempty"`
	UnverifiedReport *UnverifiedReport `json:"unverified_report,omitempty"`

	// Retained for Go caller compatibility. JSON consumers must use Outcome so
	// an unknown actual cost cannot silently become a zero.
	TotalCost   float64 `json:"-"`
	TotalTimeMs int64   `json:"-"`

	// Cells considered (for transparency)
	Candidates []Candidate `json:"candidates"`

	// Recovery (if any failure occurred)
	Recoveries []Recovery `json:"recoveries,omitempty"`

	// Output references
	OutputIDs []string `json:"output_ids,omitempty"`
}

// Decision explains a single placement or runtime choice.
type Decision struct {
	Step         string    `json:"step"`         // "placement", "scaling", "migration", "recovery"
	Description  string    `json:"description"`  // human-readable
	Chosen       string    `json:"chosen"`       // what was chosen
	Alternatives []string  `json:"alternatives"` // what was considered
	Reason       string    `json:"reason"`       // why this was chosen
	Score        float64   `json:"score"`
	CostImpact   float64   `json:"cost_impact"`
	DurationMs   int64     `json:"duration_ms"`
	Timestamp    time.Time `json:"timestamp"`
}

// Candidate is a Cell that was considered for placement.
type Candidate struct {
	CellID    string  `json:"cell_id"`
	Score     float64 `json:"score"`
	CostUSD   float64 `json:"cost_usd"`
	LatencyMs float64 `json:"latency_ms"`
	Reason    string  `json:"reason,omitempty"` // why accepted or rejected
	Selected  bool    `json:"selected"`
}

// Recovery records an autonomous recovery action.
type Recovery struct {
	Trigger     string    `json:"trigger"` // "node_failure", "oom", "timeout"
	Action      string    `json:"action"`  // "migrate", "restart", "scale"
	FromNode    string    `json:"from_node"`
	ToNode      string    `json:"to_node,omitempty"`
	DurationMs  int64     `json:"duration_ms"`
	Success     bool      `json:"success"`
	Description string    `json:"description"`
	Timestamp   time.Time `json:"timestamp"`
}

// ── Trace Store ──

// Store holds all traces in memory.
type Store struct {
	mu     sync.RWMutex
	traces map[string]*Trace
}

// NewStore creates a trace store.
func NewStore() *Store {
	return &Store{
		traces: make(map[string]*Trace),
	}
}

// Record stores a snapshot. A late planner callback cannot erase a measured
// execution outcome for the same intent. This store retains one trace per intent.
func (s *Store) Record(trace *Trace) {
	if trace == nil || trace.IntentID == "" {
		return
	}
	snapshot := cloneTrace(trace)
	if !hasMeasuredOutcome(snapshot) {
		snapshot.Outcome = nil
		snapshot.CompletedAt = nil
		snapshot.TotalCost, snapshot.TotalTimeMs = 0, 0
		switch snapshot.Status {
		case "planned", "planning_failed", "running", "unverified":
		default:
			snapshot.UnverifiedReport = &UnverifiedReport{Status: snapshot.Status}
			snapshot.Status = "unverified"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if hasMeasuredOutcome(s.traces[trace.IntentID]) && !hasMeasuredOutcome(snapshot) {
		return
	}
	s.traces[trace.IntentID] = snapshot
}

// Get returns a trace by intent ID.
func (s *Store) Get(intentID string) *Trace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneTrace(s.traces[intentID])
}

// List returns all traces, newest first.
func (s *Store) List() []*Trace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Trace, 0, len(s.traces))
	for _, t := range s.traces {
		out = append(out, cloneTrace(t))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SubmittedAt.After(out[j].SubmittedAt)
	})
	return out
}

// Delete removes a trace.
func (s *Store) Delete(intentID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.traces, intentID)
}

// Stats counts terminal executions only when their typed measured outcome is valid.
// Known costs are a partial sum with an explicit denominator, never estimated cost.
func (s *Store) Stats() map[string]interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[string]int{"planned": 0, "planning_failed": 0, "running": 0, "completed": 0, "failed": 0, "cancelled": 0, "unverified": 0}
	costSamples, unpriced, timeSamples := 0, 0, 0
	var totalCost float64
	var totalTime int64
	costOverflow, timeOverflow := false, false
	for _, t := range s.traces {
		if !hasMeasuredOutcome(t) {
			switch t.Status {
			case "planned", "planning_failed", "running":
				counts[t.Status]++
			default:
				counts["unverified"]++
			}
			continue
		}
		counts[string(t.Outcome.Status)]++
		timeSamples++
		if math.MaxInt64-totalTime < t.Outcome.ElapsedMs {
			timeOverflow = true
		} else {
			totalTime += t.Outcome.ElapsedMs
		}
		if t.Outcome.CostUSD == nil {
			unpriced++
		} else {
			costSamples++
			totalCost += *t.Outcome.CostUSD
			costOverflow = costOverflow || math.IsInf(totalCost, 0)
		}
	}
	var cost *float64
	var elapsed *int64
	costLabel := "Unknown"
	if costSamples > 0 && !costOverflow {
		cost = &totalCost
		costLabel = fmt.Sprintf("$%.4f", totalCost)
	}
	if timeSamples > 0 && !timeOverflow {
		elapsed = &totalTime
	}
	return map[string]interface{}{
		"total_traces": len(s.traces),
		"planned":      counts["planned"], "planning_failed": counts["planning_failed"], "running": counts["running"],
		"completed": counts["completed"], "failed": counts["failed"], "cancelled": counts["cancelled"], "unverified": counts["unverified"],
		"total_cost": costLabel, "total_cost_usd": cost, "cost_samples": costSamples,
		"unpriced_outcomes": unpriced, "cost_overflow": costOverflow,
		"total_measured_time_ms": elapsed, "time_samples": timeSamples, "time_overflow": timeOverflow,
	}
}

// ── Helper: Build Trace from Components ──

// Builder helps construct traces step by step.
type Builder struct {
	trace *Trace
}

// NewTraceBuilder creates a new trace builder.
func NewTraceBuilder(intentID, label, goal string) *Builder {
	return &Builder{
		trace: &Trace{
			IntentID:    intentID,
			Label:       label,
			Goal:        goal,
			SubmittedAt: time.Now(),
			Status:      "running",
			Decisions:   make([]Decision, 0),
			Candidates:  make([]Candidate, 0),
			Recoveries:  make([]Recovery, 0),
			OutputIDs:   make([]string, 0),
		},
	}
}

// AddDecision records a decision in the trace.
func (b *Builder) AddDecision(step, description, chosen, reason string, score, costImpact float64, alternatives []string) {
	b.trace.Decisions = append(b.trace.Decisions, Decision{
		Step:         step,
		Description:  description,
		Chosen:       chosen,
		Alternatives: alternatives,
		Reason:       reason,
		Score:        score,
		CostImpact:   costImpact,
		Timestamp:    time.Now(),
	})
}

// AddCandidate records a Cell that was considered.
func (b *Builder) AddCandidate(cellID string, score, costUSD, latencyMs float64, reason string, selected bool) {
	b.trace.Candidates = append(b.trace.Candidates, Candidate{
		CellID:    cellID,
		Score:     score,
		CostUSD:   costUSD,
		LatencyMs: latencyMs,
		Reason:    reason,
		Selected:  selected,
	})
}

// AddRecovery records a recovery action.
func (b *Builder) AddRecovery(trigger, action, fromNode, toNode, description string, success bool, durationMs int64) {
	b.trace.Recoveries = append(b.trace.Recoveries, Recovery{
		Trigger:     trigger,
		Action:      action,
		FromNode:    fromNode,
		ToNode:      toNode,
		Description: description,
		Success:     success,
		DurationMs:  durationMs,
		Timestamp:   time.Now(),
	})
}

// AddOutput links an output to the trace.
func (b *Builder) AddOutput(outputID string) {
	b.trace.OutputIDs = append(b.trace.OutputIDs, outputID)
}

// Complete preserves source compatibility for adapters whose arguments have no
// measurement provenance. Migrate callers to Plan or CompleteOutcome. Legacy
// reports stay visible as unverified and never contribute to actual totals.
func (b *Builder) Complete(status string, totalCost float64, totalTimeMs int64) {
	if b.trace.Outcome != nil {
		return
	}
	b.trace.Status = "unverified"
	b.trace.CompletedAt = nil
	b.trace.TotalCost, b.trace.TotalTimeMs = 0, 0
	b.trace.UnverifiedReport = &UnverifiedReport{Status: status}
}

// Build returns a snapshot, so later builder mutations cannot alter a stored trace.
func (b *Builder) Build() *Trace {
	return cloneTrace(b.trace)
}

// ── HTTP Handlers ──

// UIHandler serves the embedded static UI.
func UIHandler() (http.Handler, error) {
	subFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("[TraceUI] static sub FS: %w", err)
	}
	return http.FileServer(http.FS(subFS)), nil
}

// APIHandler returns HTTP handlers for trace API access.
func APIHandler(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")

		switch r.Method {
		case http.MethodGet:
			// GET /api/trace — list all traces
			// GET /api/trace/{id} — get specific trace
			id := r.URL.Query().Get("id")
			if id != "" {
				trace := store.Get(id)
				if trace == nil {
					http.Error(w, `{"error":"trace not found"}`, http.StatusNotFound)
					return
				}
				if err := json.NewEncoder(w).Encode(trace); err != nil {
					http.Error(w, `{"error":"encode failed"}`, http.StatusInternalServerError)
					return
				}
			} else {
				if err := json.NewEncoder(w).Encode(store.List()); err != nil {
					http.Error(w, `{"error":"encode failed"}`, http.StatusInternalServerError)
					return
				}
			}

		case http.MethodDelete:
			id := r.URL.Query().Get("id")
			if id == "" {
				http.Error(w, `{"error":"id required"}`, http.StatusBadRequest)
				return
			}
			store.Delete(id)
			if err := json.NewEncoder(w).Encode(map[string]string{"status": "deleted"}); err != nil {
				http.Error(w, `{"error":"encode failed"}`, http.StatusInternalServerError)
				return
			}

		default:
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		}
	}
}

// StatsHandler returns trace store statistics.
func StatsHandler(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(store.Stats()); err != nil {
			http.Error(w, `{"error":"encode failed"}`, http.StatusInternalServerError)
			return
		}
	}
}
