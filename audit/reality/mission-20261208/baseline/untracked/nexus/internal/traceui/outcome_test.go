package traceui

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"testing"
	"testing/quick"
	"time"
)

func actualCostFromStats(t *testing.T, s *Store) *float64 {
	t.Helper()
	encoded, err := json.Marshal(s.Stats())
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Cost *float64 `json:"total_cost_usd"`
	}
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatal(err)
	}
	return result.Cost
}

func TestPlanAndLegacyReportsNeverCountAsActual(t *testing.T) {
	store := NewStore()
	cost, elapsed := 123.0, int64(9876)
	b := NewTraceBuilder("plan", "planner", "placement")
	if err := b.Plan(Estimate{CostUSD: &cost, DurationMs: &elapsed}); err != nil {
		t.Fatal(err)
	}
	plan := b.Build()
	if plan.Status != "planned" || plan.Outcome != nil || plan.CompletedAt != nil || plan.TotalCost != 0 || plan.TotalTimeMs != 0 {
		t.Fatalf("plan became an outcome: %+v", plan)
	}
	store.Record(plan)
	legacy := NewTraceBuilder("legacy", "legacy", "execution")
	legacy.Complete("completed", 999, 42)
	store.Record(legacy.Build())
	rejected := NewTraceBuilder("reject", "planner", "placement")
	if err := rejected.FailPlanning(); err != nil {
		t.Fatal(err)
	}
	store.Record(rejected.Build())
	stats := store.Stats()
	if stats["completed"] != 0 || stats["failed"] != 0 || stats["planned"] != 1 || stats["planning_failed"] != 1 || stats["unverified"] != 1 || stats["cost_samples"] != 0 || actualCostFromStats(t, store) != nil {
		t.Fatalf("unmeasured reports polluted actual totals: %+v", stats)
	}
	got := store.Get("legacy")
	if got.Status != "unverified" || got.Outcome != nil || got.CompletedAt != nil || got.UnverifiedReport == nil || got.UnverifiedReport.Status != "completed" {
		t.Fatalf("invalid legacy migration: %+v", got)
	}
}

func TestFullMeasuredDurationWithUnknownCost(t *testing.T) {
	b := NewTraceBuilder("measured", "execute", "workload")
	estimate := 99.0
	if err := b.SetEstimate(Estimate{CostUSD: &estimate}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)
	if err := b.CompleteOutcome(MeasuredOutcome{Status: OutcomeCompleted, ElapsedMs: 8765, CompletedAt: at}); err != nil {
		t.Fatal(err)
	}
	tr := b.Build()
	if tr.Status != "completed" || tr.Outcome == nil || tr.Outcome.ElapsedMs != 8765 || tr.TotalTimeMs != 8765 || tr.Outcome.CostUSD != nil || !tr.Outcome.CompletedAt.Equal(at) {
		t.Fatalf("measured data changed: %+v", tr)
	}
	store := NewStore()
	store.Record(tr)
	stats := store.Stats()
	if stats["completed"] != 1 || stats["unpriced_outcomes"] != 1 || stats["cost_samples"] != 0 || actualCostFromStats(t, store) != nil {
		t.Fatalf("estimate counted as actual: %+v", stats)
	}
	w := httptest.NewRecorder()
	APIHandler(store)(w, httptest.NewRequest("GET", "/api/trace?id=measured", nil))
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if _, exists := payload["total_cost_usd"]; exists {
		t.Fatal("ambiguous legacy actual cost field must not serialize zero")
	}
	var outcome struct {
		Elapsed int64    `json:"elapsed_ms"`
		Cost    *float64 `json:"cost_usd"`
	}
	if err := json.Unmarshal(payload["outcome"], &outcome); err != nil {
		t.Fatal(err)
	}
	if outcome.Elapsed != 8765 || outcome.Cost != nil {
		t.Fatal("wire outcome lost full duration or unknown price")
	}
}

func TestKnownZeroAndPartialActualCostDenominator(t *testing.T) {
	store := NewStore()
	for i, price := range []*float64{nil, new(float64), func() *float64 { v := 1.25; return &v }()} {
		b := NewTraceBuilder(string(rune('a'+i)), "execute", "workload")
		if err := b.CompleteOutcome(MeasuredOutcome{Status: OutcomeCompleted, ElapsedMs: 0, CostUSD: price}); err != nil {
			t.Fatal(err)
		}
		store.Record(b.Build())
	}
	stats := store.Stats()
	cost := actualCostFromStats(t, store)
	if cost == nil || *cost != 1.25 || stats["cost_samples"] != 2 || stats["unpriced_outcomes"] != 1 || stats["completed"] != 3 {
		t.Fatalf("wrong partial sum or known-zero denominator: %+v", stats)
	}
}

func TestInvalidOutcomeDoesNotCompleteOrRewind(t *testing.T) {
	negative, nan, infinite := -1.0, math.NaN(), math.Inf(1)
	for _, outcome := range []MeasuredOutcome{
		{Status: OutcomeCompleted, ElapsedMs: -1},
		{Status: "planned", ElapsedMs: 1},
		{Status: OutcomeFailed, ElapsedMs: 1, CostUSD: &negative},
		{Status: OutcomeFailed, ElapsedMs: 1, CostUSD: &nan},
		{Status: OutcomeFailed, ElapsedMs: 1, CostUSD: &infinite},
	} {
		b := NewTraceBuilder("invalid", "execute", "workload")
		if err := b.CompleteOutcome(outcome); err == nil {
			t.Fatal("invalid outcome accepted")
		}
		if b.Build().Outcome != nil || b.Build().Status != "running" {
			t.Fatal("invalid input mutated trace")
		}
	}
	b := NewTraceBuilder("finished", "execute", "workload")
	if err := b.CompleteOutcome(MeasuredOutcome{Status: OutcomeFailed, ElapsedMs: 17}); err != nil {
		t.Fatal(err)
	}
	if err := b.Plan(Estimate{}); err == nil {
		t.Fatal("plan rewound measured outcome")
	}
	if err := b.FailPlanning(); err == nil {
		t.Fatal("planning failure rewound measured outcome")
	}
	if err := b.CompleteOutcome(MeasuredOutcome{Status: OutcomeCompleted, ElapsedMs: 1}); err == nil {
		t.Fatal("terminal rewrite accepted")
	}
	b.Complete("completed", 100, 1)
	if b.Build().Status != "failed" || b.Build().Outcome.ElapsedMs != 17 {
		t.Fatal("legacy report overwrote measured result")
	}
}

func TestStoreCopiesAndLatePlansCannotEraseOutcomes(t *testing.T) {
	store := NewStore()
	price := 2.0
	b := NewTraceBuilder("intent", "execute", "workload")
	b.AddDecision("placement", "chosen", "node", "reason", 1, 0, []string{"alternative"})
	if err := b.CompleteOutcome(MeasuredOutcome{Status: OutcomeCompleted, ElapsedMs: 120, CostUSD: &price}); err != nil {
		t.Fatal(err)
	}
	snapshot := b.Build()
	store.Record(snapshot)
	price = 999
	snapshot.Status = "failed"
	*snapshot.Outcome.CostUSD = 999
	snapshot.Decisions[0].Alternatives[0] = "mutated"
	copy := store.Get("intent")
	copy.Outcome.ElapsedMs = 1
	copy.Decisions[0].Alternatives[0] = "mutated again"
	list := store.List()
	list[0].Outcome.ElapsedMs = 2
	late := NewTraceBuilder("intent", "planner", "placement")
	if err := late.Plan(Estimate{}); err != nil {
		t.Fatal(err)
	}
	store.Record(late.Build())
	got := store.Get("intent")
	if got.Status != "completed" || got.Outcome.ElapsedMs != 120 || *got.Outcome.CostUSD != 2 || got.Decisions[0].Alternatives[0] != "alternative" {
		t.Fatalf("snapshot mutated: %+v", got)
	}
	store.Record(&Trace{IntentID: "unproven", Status: "completed", TotalCost: 123, TotalTimeMs: 100})
	if store.Get("unproven").Status != "unverified" {
		t.Fatal("bare status string became measured success")
	}
}

func TestEstimatesNeverAffectActualTotalsProperty(t *testing.T) {
	property := func(costs []uint32, duration uint32) bool {
		store := NewStore()
		for i, raw := range costs {
			cost, elapsed := float64(raw), int64(duration)
			b := NewTraceBuilder(string(rune(i+1)), "planner", "placement")
			if b.Plan(Estimate{CostUSD: &cost, DurationMs: &elapsed}) != nil {
				return false
			}
			store.Record(b.Build())
		}
		stats := store.Stats()
		cost, ok := stats["total_cost_usd"].(*float64)
		return ok && cost == nil && stats["completed"] == 0 && stats["cost_samples"] == 0 && stats["planned"] == len(costs)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 250}); err != nil {
		t.Fatal(err)
	}
}

func TestTraceAssetAndStatsWireContract(t *testing.T) {
	handler, err := UIHandler()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api-client.js", nil))
	if w.Code != 200 || w.Body.Len() == 0 {
		t.Fatal("embedded shared browser client unavailable")
	}
	w = httptest.NewRecorder()
	StatsHandler(NewStore())(w, httptest.NewRequest("GET", "/api/trace/stats", nil))
	var stats map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats["total_cost_usd"] != nil || stats["total_cost"] != "Unknown" || stats["completed"] != float64(0) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("empty stats became a measured zero cost")
	}
}
