package execintelligence

import (
	"testing"
	"time"

	"github.com/omega-vps/nexus/internal/cognitive"
	"github.com/omega-vps/nexus/internal/knowledgefabric"
)

// kfabView adapts knowledgefabric for cognitive.KnowledgeViewer (same shape as main).
type kfabView struct {
	eng *knowledgefabric.Engine
}

func (v kfabView) SuccessRate(target, key string) (float64, bool) {
	rec := v.eng.Store().Query(knowledgefabric.KindSchedulingInsight, target, key)
	if rec == nil {
		return 0, false
	}
	return rec.Value, true
}

func (v kfabView) LatencyMs(target, key string) (float64, bool) {
	rec := v.eng.Store().Query(knowledgefabric.KindSchedulingInsight, target, key)
	if rec == nil {
		return 0, false
	}
	return rec.Value, true
}

func equalCells() []cognitive.CellView {
	mk := func(id string) cognitive.CellView {
		return cognitive.CellView{
			ID:             id,
			Provider:       "test",
			Region:         "local",
			CPUAvailable:   0.80,
			RAMAvailableGB: 16,
			CostPerHour:    0.20,
			UptimePct:      99.0,
			WorkloadScore:  0.80,
		}
	}
	return []cognitive.CellView{mk("cell-a"), mk("cell-b")}
}

// TestClosedLoop_RecordOutcomeChangesNextPlan proves the real organism path:
// RecordOutcome → ObserveIntentOutcome → scorePlan rank flip (no map-only rates).
func TestClosedLoop_RecordOutcomeChangesNextPlan(t *testing.T) {
	kfab := knowledgefabric.NewEngine("core-loop8")
	sched := cognitive.NewScheduler()
	sched.SetKnowledge(kfabView{eng: kfab})

	e := NewEngine()
	e.OnKnowledgeObserve(func(cellID, workloadType string, success bool, duration time.Duration, cost float64) {
		kfab.ObserveIntentOutcome(cellID, workloadType, success, duration, cost)
	})
	e.OnOutcome(func(planID, cellID string, cost float64, duration time.Duration, success bool) {
		sched.RecordOutcome(planID, cellID, cost, duration, success)
	})

	// Seed: cell-a fails repeatedly, cell-b succeeds — via RecordOutcome only.
	for i := 0; i < 8; i++ {
		e.RecordOutcome(Outcome{
			PlanID:     "p-a",
			WorkloadID: "wl-loop8",
			CellID:     "cell-a",
			Duration:   20 * time.Millisecond,
			CostUSD:    0.01,
			Success:    false,
		})
		e.RecordOutcome(Outcome{
			PlanID:     "p-b",
			WorkloadID: "wl-loop8",
			CellID:     "cell-b",
			Duration:   20 * time.Millisecond,
			CostUSD:    0.01,
			Success:    true,
		})
	}

	// Knowledge must exist on both cells.
	if _, ok := (kfabView{eng: kfab}).SuccessRate("cell-a", knowledgefabric.KeySuccessRate); !ok {
		t.Fatal("expected success_rate for cell-a after failures")
	}
	if _, ok := (kfabView{eng: kfab}).SuccessRate("cell-b", knowledgefabric.KeySuccessRate); !ok {
		t.Fatal("expected success_rate for cell-b after successes")
	}

	plans := sched.Plan("wl-loop8-next", cognitive.Constraints{MaxCostUSD: 10, WorkloadType: "run"}, equalCells())
	if len(plans) < 2 {
		t.Fatalf("expected 2 plans, got %d", len(plans))
	}
	if plans[0].CellID != "cell-b" {
		ra, _ := (kfabView{eng: kfab}).SuccessRate("cell-a", knowledgefabric.KeySuccessRate)
		rb, _ := (kfabView{eng: kfab}).SuccessRate("cell-b", knowledgefabric.KeySuccessRate)
		t.Fatalf("expected cell-b first after closed loop, got %s (rateA=%.3f rateB=%.3f score0=%.4f score1=%.4f id1=%s)",
			plans[0].CellID, ra, rb, plans[0].Score, plans[1].Score, plans[1].CellID)
	}
}
