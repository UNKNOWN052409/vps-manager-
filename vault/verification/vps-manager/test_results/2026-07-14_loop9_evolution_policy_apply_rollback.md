---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop9-evolution-policy-apply-rollback-v1
date: 2026-07-14
label: LOOP 9 v1 - PolicyApplier reliability_weight apply + twin gate + rollback - PASS partial
---

# LOOP 9 v1 - Evolution Engine with teeth

## Proven exit 0

Commands run from nexus/:

- go test ./internal/evolution/ -count=1  PASS
- go test ./internal/cognitive/ -count=1 -run SetReliabilityWeight  PASS
- go build -o NUL ./cmd/server  exit 0
- go vet ./internal/evolution/ ./internal/cognitive/  exit 0

Key tests:
- TestPolicyApplier_ApplyMutatesScheduler
- TestEvolvePolicies_AppliesAllowlistedParam weight 0.250 to 0.295
- TestEvolvePolicies_NoApplierStillAdvisory
- TestEvolvePolicies_TwinBlocksNoApply
- TestRollback_WhenScoreWorsens weight 0.295 to 0.250
- TestClosedLoop_EvolutionChangesNextPlan score gap widens

## Real path

1. rising latency observations
2. evolvePoliciesRuntime proposes reliability_weight
3. twin SimulateChange policy_evolution gate
4. PolicyApplier.Apply sets cognitive.Scheduler reliability weight
5. ledger + pendingValidate
6. validateAppliedPolicies; rollback if score worse than baseline
7. next Plan uses higher reliability weight

main.go wires SetPolicyApplier and OnOutcome ObserveMetric feeds.

## Files

- nexus/internal/cognitive/scheduler.go
- nexus/internal/cognitive/scheduler_test.go
- nexus/internal/evolution/engine.go
- nexus/internal/evolution/policy_runtime.go
- nexus/internal/evolution/closed_loop_test.go
- nexus/cmd/server/main.go
- this vault note

## NOT true

- Multi-process Core+sentry evolution chaos
- Architecture self-rewrite runtime
- Full ML twin
- AIR complete / ceiling / production-ready
- Full-repo mock_free absolute
- Coverage target re-measured

## Falsify

- Remove SetPolicyApplier: no apply ledger / no Plan gap change
- Twin overload: no apply
- Skip post-apply observations: no rollback
