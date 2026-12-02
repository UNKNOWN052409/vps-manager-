---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 93
date: 2026-07-11
loop: 5
---

# LOOP 5 — UCF / Lifecycle auto-heal (partial)

## Pass criteria (master)
- Pulse headroom placement
- Kill Cell → migrate/heal without user
- Lifecycle TTL pre-drain
- EXIT: chaos evidence measured

## Gap found
Prior chaos test `TestKillCellMigratesWorkload` **manually** called `MigrateWorkload` after `MarkCrashed` — that does **not** prove automatic one-computer heal.

## What was fixed

### `nexus/internal/lifecycle/manager.go`
- `Tick()` — public one-shot: TTL check + crash heal
- `healCrashedNodes()` — scan fleet for `StatusCrashed`, drain workloads
- `drainCrashedNode()` — migrate or direct redeploy onto alive cells
- `Start()` now calls `Tick()` each 10s (not only TTL)

### `nexus/internal/lifecycle/chaos_integration_test.go`
- Kill cell → **`lm.Tick()` only** → assert workload on survivor, not still running on crashed cell

## Evidence
```
go test -count=1 ./internal/lifecycle/...
ok  github.com/omega-vps/nexus/internal/lifecycle  2.116s
EXIT=0
go vet ./internal/lifecycle/... ./cmd/server/ → VET=0
```

## LOOP 5 EXIT assessment
| Criterion | Status |
|-----------|:------:|
| Auto kill→migrate via Tick | ✅ proven in unit/integration test |
| TTL pre-drain path exists | ✅ (`executePreemptiveRestart`) |
| Live multi-process sentry cells chaos | ❌ not run this session |
| Pulse headroom in placement hot path | ❌ not proven this session |

**Verdict:** LOOP 5 **partially complete**. Automatic heal path is real code + test. Full Weave chaos with real sentry processes still open.

## Organism delta
**Y** — crashed Cell no longer requires operator to call migrate; lifecycle Tick owns heal. Still not full internet-scale one computer.
