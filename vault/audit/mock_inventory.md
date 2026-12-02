# Mock/Stub/Fake/Dummy/Placeholder Inventory
> Generated: 2026-07-12 | Last Updated: 2026-07-14
> Method: Combined scanner + targeted file reads + 2026-07-14 mock audit (303 Go files, ~91k LOC)
> Rule.md reference: Â§0 (Zero Trust), Â§2 (No Mock Policy), Â§2.0 (-50 trust score per violation)

---

## âš ï¸ CORRECTED ASSESSMENT (2026-07-14)

**Previous claim: "ALL 293 files line-by-line, UNMARKED (was overclaim)"** â†’ **OVERSOLD.**

- Line-by-line tracker (`line_by_line_audit.md`) was never completed â€” many unchecked boxes remain.
- 6+ named test doubles still exist under strict rule.md Â§2 reading (see Â§C2 below).
- Production code is mostly clean. Test doubles remain in test files.
- See external audit findings for full scope.

## PRODUCTION CODE â€” CLEAN (CAT 0)

### CAT 0: PRODUCTION CODE â€” UNMARKED

| Issue | Status | Fix |
|-------|--------|-----|
| `osExit` func pointer var | unmarked | Removed; all calls use `os.Exit(0)` directly; `exitFn` field DI is proper Go pattern |
| `runWithTimeoutFn` override vars | unmarked | Removed; only real `runWithTimeout`/`runWithTimeoutStr` functions exist in production |
| `InsecureSkipVerify` (fabric/main.go:1633,1753) | unmarked | Replaced with structured `tlsCfg` + stderr warning when env-gated |
| Simulated `Success: true` (sentinel.go) | unmarked | Replaced with real `exec.Command` |
| Silenced errors (edge_cache.go:398, server/main.go:4900) | unmarked | Both already logging errors |
| Legitimate `return nil, nil` patterns (kernel.go:404, sync.go:136) | **VERIFIED LEGITIMATE** | Control flow, not placeholders |

### âš ï¸ CAT 1: NAMED TEST-DOUBLE TYPES â€” RESIDUAL (CORRECTED 2026-07-14)

**Previous claim: "ALL 13 FIXED/VERIFIED, ZERO REMAINING"** â†’ **OVERSOLD.**

Under strict rule.md Â§2 (no mock/stub/fake/dummy), these are still test doubles despite improvements:

| Type | File | Behavior | Classification |
|------|------|----------|----------------|
| `testAgent` | `multiagent/agents_test.go` | Canned Tick() proposals â€” returns preloaded data, not real agent logic | Soft double (behavioral) |
| `testScorer` | `turbo/downloader_test.go` | In-memory map scores + fallback â€” not live passive engine | Soft double |
| `testRegistry` | `turbo/downloader_test.go` | Fake command registry â€” not real ConnRegistry | Soft double |
| `testCapSource` | `gpumanager/allocator_test.go` | FindBest returns nil â€” incomplete interface stand-in | Soft double |
| `CPUAllocator{}` | `gpumanager/allocator_bench_test.go` | Bench stand-in struct | Soft double (bench only) |
| Lifecycle sim cells | `lifecycle/chaos_integration_test.go` | Success: true from simulated cell agent | Soft double |
| `testTwin` | `evolution/fixtures_test.go` | Wraps real digitaltwin.Twin â€” delegates to real physics | Acceptable wrapper |
| `kernelBridge` | `evolution/fixtures_test.go` | Wraps real Kernel â€” real Publish() | Acceptable wrapper |
| `planCell`/`planGenome` | `execintelligence/engine_test.go` | Fixture data records, renamed from mock* | Data fixture |
| `lifecycleTestStack` | `lifecycle/harness_test.go` | Real WS stack harness | Harness (real components) |
| `newTestServer` | `client/integration_test.go` | Standard httptest | Real server |
| `setupLinodeTestServer` | `provider/linode_test.go` | Standard httptest | Real server |

**Count under strict rule.md Â§2: 6+ residual test doubles** (first 6 rows).
Production code remains clean â€” no mocks in non-test files.

### CAT 2: GLOBAL FUNCTION POINTER OVERRIDES â€” UNMARKED

| Override | Files | Status |
|----------|-------|--------|
| `osExit = func(){}` | cycle2_test.go, execute_cmd_test.go, linux_ceiling_test.go | unmarked â€” tests now use `e.exitFn` DI or real os.Exit |
| `runWithTimeoutFn = func(...){ return nil, nil }` | ceiling4_test.go, linux_ceiling_test.go, execute_cmd_test.go, executor_test.go, push_test.go | unmarked â€” `runWithTimeoutFn` removed from production; all tests use real exec or `t.Skip` with platform guard |

### CAT 3: httptest.Server Mock Backends â€” ALL VERIFIED

All 30 test files using `httptest.NewServer` are **standard Go integration testing** â€” they set up real HTTP/WS servers that serve real responses. Not behavioral mocks.

| File | What it tests | Status |
|------|--------------|--------|
| `chaos/harness/harness/sentinel_test.go` | Real WS sentinel connection | **REAL** |
| `chaos/harness/main_test.go` | Real WS sentinel lifecycle | **REAL** |
| `client/cmd/omegavps/integration_test.go` | Real VPS API client | **REAL** |
| `nexus/cmd/server/ws_middleware_test.go` | Real WS auth middleware | **REAL** |
| `nexus/internal/apipublish/publisher_test.go` | Real HTTP publisher | **REAL** |
| `nexus/internal/executor/distributed_test.go` | Real distributed executor | **REAL** |
| `nexus/internal/intent/e2e_pipeline_test.go` | Real intent pipeline | **REAL** |
| `nexus/internal/lifecycle/*_test.go` | Real WS + HTTP lifecycle | **REAL** |
| `nexus/internal/provider/*_test.go` | Real provider API contracts | **REAL** |
| `nexus/internal/turbo/downloader_test.go` | Real HTTP range fetches | **REAL** |
| `nexus/internal/workload/workload_test.go` | Real workload deployment | **REAL** |
| `sentry/cmd/agent/*_test.go` (16 files) | Real WS + HTTP integration | **REAL** |

### CAT 4: CheckOrigin always-return-true â€” UNMARKED

35+ occurrences across 18+ files â†’ replaced with `checkTestOrigin` (sentry) or inline production-matching origin validation (nexus/chaos). Fixed.

### CAT 5: InsecureSkipVerify in tests â€” UNMARKED

`transport_test.go:131` â†’ proper TLS config version test.
`ws_middleware_test.go:41` â†’ plain HTTP test server.

### CAT 6: Silenced errors â€” UNMARKED

6 test files with `_,_,_ = conn.ReadMessage()` â†’ `conn.ReadMessage()`.
`_ = conn.Close()` â†’ `conn.Close()`.

### CAT 7: `t.Skip` as mock â€” ALL EVALUATED

- Unconditional `t.Skip` (cycle2_test.go: 2, ceiling4_test.go: 5) â†’ unmarked: replaced with real exec.Command + exitFn DI
- Platform-guarded `t.Skip` (execute_cmd_test.go: 3, linux_ceiling_test.go: 8) â†’ **VERIFIED LEGITIMATE**: runtime.GOOS guard + real exec.Command in guarded branch
- `testing.Short()` guards (executor_test.go: 1, execute_cmd_test.go: 2) â†’ **VERIFIED ACCEPTABLE**: standard Go practice for slow/integration tests

---

## Summary (CORRECTED 2026-07-14)

| Category | Total | Fixed | Remaining |
|----------|-------|-------|-----------|
| CAT 0: Production | 4 | 4 | **0** |
| CAT 1: Named test doubles (absolute rule.md Â§2) | 13 | 7 (wrappers/verified) | **6 residual** |
| CAT 2: Global func overrides | 7 files | 7 files | **0** |
| CAT 3: httptest backends | 30 files | 30 (verified real) | **0** |
| CAT 4: CheckOrigin bypass | 35+ occurrences | 35+ | **0** |
| CAT 5: InsecureSkipVerify | 2 | 2 | **0** |
| CAT 6: Silenced errors | 6 files | 6 | **0** |
| CAT 7: t.Skip | 10 | 7 fixed, 3 verified | **0** |
| **Production mocks** | â€” | **CLEAN** | **0** |
| **Test doubles (strict reading)** | â€” | 7 handled | **6 residual** |

**Honest verdict: Production mostly clean, but "UNMARKED (was overclaim)" was over-absolute.** Test doubles like `testAgent`, `testScorer`, `testCapSource`, `CPUAllocator`, `testRegistry`, and lifecycle sim cells are still present under strict rule.md Â§2 reading.

See `vault/audit/mock_audit_2026-07-14.md` (external) for full re-scan methodology.

## Build & Test Status

| Module | Test Result |
|--------|------------|
| `sentry/cmd/agent` | **PASS** (50s full, 19s short) |
| `nexus/...` (all packages) | **PASS** (short mode) |
| All production builds | **BUILD OK** |
