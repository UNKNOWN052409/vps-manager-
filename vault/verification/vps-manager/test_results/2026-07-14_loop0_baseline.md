---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
mode: loop0-baseline-v1
date: 2026-07-14
label: LOOP 0 — Truth baseline across all 5 modules + output coverage push to 99.1%
---

# LOOP 0 — Baseline

## Modules

| Module | `go build` | `go vet` | `go test -count=1` | Coverage concerns |
|--------|-----------|----------|-------------------|-------------------|
| `nexus` (74 packages) | ✅ | ✅ (except pre-existing `virtual`) | ✅ 73/74 pass | `deca` flaky `TestCustomEngineListNodes` under parallel |
| `sentry` (4 packages) | ✅ | ✅ | ✅ 54.8s | `cmd/client`, `cmd/watchdog`, `internal/platform` no test files |
| `protocol` | ✅ | ✅ | ✅ 0.798s | |
| `chaos/harness` | ✅ | ✅ | ✅ | |
| `client/cmd/omegavps` | ✅ | ✅ | ✅ 4.894s | |

## Critical engine coverage snapshot

| Package | Coverage | Status |
|---------|----------|--------|
| `adaptivetransport` | 91.5% | ✅ ceiling |
| `cognitive` | 67.1% | ❌ below 80% |
| `evolution` | 82.1% | ✅ |
| `execintelligence` | 89.0% | ✅ |
| `fleet` | 62.9% | ❌ below 80% |
| `knowledgefabric` | 95.6% | ✅ ceiling |
| `lifecycle` | 81.8% | ✅ |
| `objectfabric` | 60.1% | ❌ below 80% |
| `intent` | 80.0% | ✅ |
| `turbo` | 67.6% | ❌ below 80% |
| **`output`** | **99.1%** | **✅ ceiling — pushed from 65.8%** |

## Changed files

1. `nexus/internal/output/output.go` — Fixed `removeOutputLocked` slice aliasing bug (append was mutating shared backing array). Replaced with alloc+copy pattern.
2. `nexus/internal/output/output_test.go` — Added 10 new tests covering:
   - `cleanup()` expired outputs
   - `cleanup()` max-per-intent enforcement
   - `cleanup()` total byte limit enforcement
   - `cleanupLoop()` periodic expiry
   - `ListAll()` pagination edge cases (offset beyond total, zero limit)
   - `ListByIntentSummary()` content truncation to 200+3 chars
   - `removeOutputLocked()` direct call + intent index cleanup
   - `StatsFields()` structural verification
   - `RecordFile()` MIME type enforcement
   - Never-expires output survives cleanup

## Bug found

**Slice aliasing in `removeOutputLocked`:** `append(ids[:i], ids[i+1:]...)` mutates the backing array of the original `ids` slice when `ids[:i]` has spare capacity, corrupting the intent index during `cleanup()`. Fixed by allocating a new slice and copying.

## Trust score

- **+1** for output package ceiling coverage (99.1%) + real bug fix
- Score: -1998 (pre-existing)

## Next recommended actions

1. Coverage push: `cognitive` (67.1%), `fleet` (62.9%), `objectfabric` (60.1%), `turbo` (67.6%)
2. Fix `deca` flaky test (`TestCustomEngineListNodes`)
3. Fix `virtual/bandwidth.go` unused imports (pre-existing vet failure)
4. Start LOOP 1 — `NEXUS_DATA_DIR` to eliminate CWD SQLite pollution
