---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
mode: integration-only
date: 2026-07-14
---

# LOOP 5 Mode A - integration heal assertions

## Scope
In-process only: real fleet.Manager + workload.Manager + lifecycle.Manager + httptest WS cells that validate commands.
Not multi-OS-process Core+2-sentry system proof.

## Commands
cd nexus
go test ./internal/lifecycle -run TestKillCellMigratesWorkload|TestKillMultiCellIntentCompletes|TestTTLPreDrain -count=1 -v
go test ./internal/lifecycle -count=1

## Results
| Test | Result | Notes |
|------|--------|-------|
| TestKillCellMigratesWorkload | PASS | heal_latency ~18ms; source Removed; dest running; CRASHED |
| TestKillMultiCellIntentCompletes | PASS | alive_running=3 after cell-2 crash |
| TestTTLPreDrain | PASS | asserts work on cell-steady; no false Drained claim |
| package lifecycle | PASS | full package green |

## Changed file
- nexus/internal/lifecycle/chaos_integration_test.go

## Explicit non-claims
- Not production multi-cell process heal
- Not AIR complete / ceiling
- WS cells are not full sentry executors
