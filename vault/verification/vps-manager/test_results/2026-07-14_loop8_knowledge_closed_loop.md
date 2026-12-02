---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop8-knowledge-closed-loop-v1
date: 2026-07-14
label: LOOP 8 v1 - RecordOutcome→kfab→Plan rank flip - PASS (partial organism)
---

# LOOP 8 v1 — Knowledge Fabric closed placement loop

## Proven (exit 0)

```
cd nexus
go test ./internal/knowledgefabric/ -count=1 -v
# PASS TestObserveIntentOutcome_WritesCellScoped
# PASS TestObserveIntentOutcome_EmptyAndAutoNoWrite
# PASS TestObserveIntentOutcome_FailureLowersRate

go test ./internal/cognitive/ -count=1 -v -run "Knowledge|Plan_"
# PASS TestPlan_KnowledgeDeprioritizesFailingCell (cell-b first @ A=0.1 B=0.95)
# PASS TestPlan_NoKnowledgeNeutral

go test ./internal/execintelligence/ -count=1 -v -run "ClosedLoop|RecordOutcome"
# PASS TestClosedLoop_RecordOutcomeChangesNextPlan
#     (8x fail A + 8x success B via RecordOutcome only → next Plan best=cell-b)
# PASS TestEngine_RecordOutcome_KnowledgeObserve

go test ./internal/intent/ -count=1   # PASS
go build -o NUL ./cmd/server         # exit 0
go vet knowledgefabric cognitive execintelligence  # exit 0
```

## Real path

```
eiEngine.RecordOutcome
  → OnOutcome → cogSched.RecordOutcome
  → OnKnowledgeObserve → kfab.ObserveIntentOutcome(cellID)
       KindSchedulingInsight / success_rate|latency_ms
next cogSched.Plan → scorePlan × (0.15+0.85×rate)
  cold miss = neutral; empty/auto cellID = no write
```

main.go wires OnKnowledgeObserve + SetKnowledge(kfabPlacementView); multi-node outcomes use SelectedCellID or each nodeID.

## Files

- nexus/internal/knowledgefabric/knowledgefabric.go (+ tests)
- nexus/internal/execintelligence/engine.go (+ engine_test + closed_loop_test.go)
- nexus/internal/cognitive/scheduler.go (+ tests)
- nexus/cmd/server/main.go
- this vault note

## NOT true

- Multi-process live Core+sentry second-intent E2E
- Federated peer exchange affecting placement
- LOOP 5/6/7 residuals closed
- LOOP 9 evolution
- AIR complete / ceiling / production-ready
- Full-repo mock_free absolute
- Actual billed cost in outcomes (still plan estimate)

## Falsify

- Remove scorePlan knowledge branch → ClosedLoop + KnowledgeDeprioritize fail
- Skip OnKnowledgeObserve wire → store empty → no rank flip from RecordOutcome
