# Mock Audit Re-Check + Ceiling ML Field Check — 2026-07-14

> **Mode**: READ ONLY | **Scope**: 303 Go files (~91,883 LOC) inventory + keyword/AST-style re-scan  
> **Source**: External audit (user-provided) | **Purpose**: Correct prior over-absoluteness in vault docs

---

## A. What Was Overclaimed

| Prior Claim | Source | Truth |
|-------------|--------|-------|
| "Zero mocks remaining" | mock_inventory.md, mock_cleanup_tracker.md | Production clean ✅, but 6+ test doubles remain under strict rule.md §2 |
| "293 files line-by-line complete" | same | Tracker `line_by_line_audit.md` still INCOMPLETE — many unchecked boxes |
| "Ceiling-level fixes" (implied ML) | audit_charts | Codebase is heuristic/EWMA — ceiling ML ~20/100 |
| Trust 100/100 = mock-free product | trust_score.md | Mock cleanup ≠ ML ceiling ≠ security complete |

## B. Ceiling ML — Not Achieved

| Question | Answer |
|----------|--------|
| Is ceiling ML achieved? | **NO** |
| Is every field ML-optimized? | **NO** |
| Is naming = real ML? | Mostly NO (doc.go files admit this) |
| Any real ML-ish code? | Partial: TreeML inference + heuristics/EWMA/CMA-ES |

**ML ceiling score: ~20/100** — not "tasks done" for ceiling ML.

## C. Residual Test Doubles (Strict rule.md §2 Reading)

| Type | File | Severity |
|------|------|----------|
| `testAgent` | multiagent/agents_test.go | Canned Tick() proposals |
| `testScorer` | turbo/downloader_test.go | In-memory map scores, not live passive engine |
| `testRegistry` | turbo/downloader_test.go | Fake command registry |
| `testCapSource` | gpumanager/allocator_test.go | FindBest returns nil |
| `CPUAllocator{}` | gpumanager/allocator_bench_test.go | Bench stand-in |
| Lifecycle sim cells | lifecycle/chaos_integration_test.go | Success: true from sim cell |

**Total: 6+ residual named test doubles.**

## D. Honest Category Scorecard

| Category | Status |
|----------|--------|
| CAT-0 Production classic mocks | ✅ PASS (clean) |
| CAT-1 Named test doubles | ❌ FAIL absolute / ✅ PASS soft DI |
| CAT-2 Global osExit/runWithTimeoutFn overrides | ✅ PASS (exitFn DI) |
| CAT-3 httptest real servers | ✅ PASS (real local servers) |
| CAT-4 CheckOrigin always true | ✅ PASS |
| CAT-5 Unconditional skip-verify in prod | ✅ PASS (env only, footgun) |
| CAT-6 Silenced errors | ⚠️ Partial (residual possible) |
| CAT-7 Unconditional t.Skip as mock | ✅ Mostly PASS (platform/short only) |
| CAT-ML Name implies ML, code is heuristic | ~12 packages — naming honesty debt |

## E. Corrective Actions Taken

1. **mock_inventory.md**: Added corrected header + residual test doubles table
2. **mock_cleanup_tracker.md**: Status downgraded from COMPLETE to OVERCLAIMED
3. **line_by_line_audit.md**: Status corrected to INCOMPLETE with honest explanation
4. **trust_score.md**: Score reduced to 50/100 with documented violation reasons

## F. Final Verdict

> Ceiling ML: NO (~20/100). Mock-free under strict rule.md: NO (6+ residual test doubles).  
> Production classic mocks: MOSTLY CLEAN.  
> All tasks done: NO.  
> Vault documentation: CORRECTED for honesty.
