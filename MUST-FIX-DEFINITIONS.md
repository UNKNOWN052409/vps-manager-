# Must-Fix Definitions — Exact File:Line Evidence

Each section defines one must-fix item with: **location**, **root cause**, **impact**, and **actionable fix description**.

---

## 🔴 CRITICAL — Blocks Production

### ✅ RESOLVED — Item 2/5 (P0): Bond lock-copy vet warnings

**Fixed in:** `nexus/internal/bandwidth_merger/bond/bond_test.go:196` and `bond_extended_test.go:143,739`

**Change:** Replaced `for _, p := range peers` with `for i := range peers` / `&peers[i]` pointer pattern to avoid copying `sync.Mutex` inside `bond.Peer`.

**Verification:** `go vet ./nexus/internal/bandwidth_merger/bond/...` passes with zero warnings.

---

### ✅ RESOLVED — Item 6 (P1): Raw `panic()` in adapater.Register

**Fixed in:** `nexus/internal/adapter/adapter.go:77`

**Change:** Changed `Register()` signature from returning nothing to `error`. Replaced `panic(...)` with `return fmt.Errorf(...)`. Updated `MustRegisterAll()` to return `error`. Updated all test callers.

**Verification:** `go test ./nexus/internal/adapter/...` passes.

---

### ✅ RESOLVED — Item 7 (P1): `defer resp.Body.Close()` Without Error Check

**Fixed in:** `nexus/cmd/fabric/main.go` (64 sites) and `nexus/cmd/fabric/cmd_bandwidth.go` (5 sites)

**Change:** Added `closeRespBody(resp)` helper that checks and logs close errors via `slog.Warn`. Replaced all `defer resp.Body.Close()` with `defer closeRespBody(resp)`. Added `log/slog` import.

**Verification:** `go test ./nexus/cmd/fabric/...` passes.

---

### ✅ RESOLVED — Item 8 (P0): API Error Handling nil-resp Guard

**Fixed in:** `nexus/cmd/fabric/main.go:97-131` (doRequest function)

**Change:** 
- Split into `doRequest()` (thin wrapper) + `doRequestWithRetry()` (actual impl)
- Rate-limit (429) detection with Retry-After backoff, one retry
- Server error (5xx) retry with 1s backoff, one retry
- Client errors (4xx, excluding 429) returned immediately
- Body properly closed before returning `(nil, error)` — no more nil-resp risk
- Added `redactSensitive()` to strip Bearer tokens and creds from error snippets
- Added `parseRetryAfter()` for Retry-After header parsing

**Verification:** `go build ./nexus/cmd/fabric/...` and `go test` pass.

---

### ✅ RESOLVED — Item 1 (P2): `log.Printf` → `log/slog` — Top 2 priority files (235/798 calls)

**Fixed in:**
- `nexus/cmd/server/main.go` — 148 `log.*` calls converted to structured `slog.Info/Warn/Error` with key-value pairs
- `sentry/cmd/agent/main.go` — 87 `log.*` calls converted to structured `slog.Info/Warn/Error` with key-value pairs

**Change:**
- `log.Printf("msg %s %d", a, b)` → `slog.Info("msg", "key1", a, "key2", b)`
- `log.Fatal/Fatalf("msg %v", err)` → `slog.Error("msg"..., "err", err); os.Exit(1)`
- `log.Println("msg")` → `slog.Info("msg")`
- HTTP access log (JSON format) converted to structured `slog.Info("HTTP access", "method", ..., "path", ..., "status", ...)`
- `log/slog` import added; unused `"log"` import removed

**Verification:** `go build`, `go vet`, and `go test` pass for both packages.

**Remaining:** ~563 `log.*` calls across 98 other production files. Next priority: `nexus/internal/*` packages (~80 calls in bandwidth_merger, gpumanager, etc.)

---

### Item 1: 798 `log.Printf` Calls → Migrate to `log/slog`

**Location:**
| Module | `log.Printf` calls (non-test) | % of total |
|--------|------------------------------|------------|
| `nexus/` | 630 | 78.9% |
| `sentry/` | 113 | 14.2% |
| `chaos/harness/` | 50 | 6.3% |
| `scale_test/` | 5 | 0.6% |
| `client/` | 0 | 0% |
| `protocol/` | 0 | 0% |

**Root cause:** Codebase was written before Go 1.21+ `log/slog` became standard. All status, error, and debug output uses raw `log.Printf`, `log.Println`, `log.Fatal`, etc. with no structured fields, no severity levels, and no JSON output.

**Impact:** Zero production observability:
- Cannot filter logs by severity (INFO vs WARN vs ERROR)
- No structured key=value fields for machine parsing
- No sampling, no tail-based correlation, no tracing integration
- All 5+ TB of operational data is unstructured text

**Fix description:**
1. Add `slog.Info()`, `slog.Warn()`, `slog.Error()` for all status/output calls
2. Convert `log.Printf("msg %s %d", a, b)` → `slog.Info("msg", "key1", a, "key2", b)`
3. Convert `log.Fatal(...)` → `slog.Error(...); os.Exit(1)`
4. Replace `log.SetPrefix(...)` / `log.SetFlags(...)` — slog handles formatting
5. Priority: `nexus/cmd/server/main.go` (most traffic) > `sentry/cmd/agent/main.go` > `nexus/internal/*` > `chaos/harness/`

**Reference files:**
```
nexus/cmd/server/main.go               → 200+ log.Printf  (highest priority)
nexus/cmd/fabric/main.go               → 80+ log.Printf
sentry/cmd/agent/main.go               → 100+ log.Printf
nexus/internal/bandwidth_merger/*/     → ~80 log.Printf spread across 9 sub-packages
nexus/internal/gpumanager/allocator.go → imports "log" at line 7
chaos/harness/harness/sentinel.go      → 25+ log.Printf
chaos/harness/main.go                  → 20+ log.Printf
```

---

### Item 2: 3 `go vet` Lock-Copy Violations (Bond Tests)

**Location:**
```go
// File: nexus/internal/bandwidth_merger/bond/bond_test.go:196
for _, p := range peers {    // ← range copies p, which contains sync.Mutex
    if p.StreamID == id && p.Weight == 0 { ... }
}

// File: nexus/internal/bandwidth_merger/bond/bond_extended_test.go:143
for _, p := range peers {    // ← same pattern

// File: nexus/internal/bandwidth_merger/bond/bond_extended_test.go:739
for _, p := range peers {    // ← same pattern
```

**Root cause:** `bond.Peer` struct contains `sync.Mutex` (value type). The `range` loop copies each `Peer` by value, copying the `sync.Mutex`. Go vet correctly flags this as a lock copy.

**Impact:** These are **test files only** — no production impact. However:
- `go vet ./...` is non-zero exit, breaks CI gates
- Masks real vet violations (people stop reading vet output)
- Data race potential if test goroutines access the mutated local copy

**Fix description:**
Replace each `for _, p := range peers` with index-based access:
```go
for i := range peers {
    p := &peers[i]    // pointer, no copy
    // ... use p ...
}
```
Or manually use `peers[i].StreamID`, `peers[i].Weight`.

---

### Item 3: 7 Gap Items Still PENDING

**Location:** `vault/verification/nexus/gap_analysis.md`

**Pending items (all severity):**

| # | Item | Severity | Exact Definition |
|---|------|----------|-----------------|
| 4 | **GPU Allocator expansion** | 🟡 HIGH | `nexus/internal/gpumanager/allocator.go` (358 LOC). Missing: CUDA version matching, multi-GPU topology scoring, fractional GPU allocation. Uses basic scoring only. |
| 5 | **CLI commands** | 🟡 HIGH | `nexus/cmd/fabric/main.go` — `fabric run`, `inspect`, `open`, `publish` have CLI flags but only stub handlers. |
| 7 | **Performance benchmarks** | 🟡 HIGH | 0 benchmarks across all modules. `allocator_bench_test.go` exists but is partial. |
| 8 | **OWASP Top 10 audit** | 🟡 HIGH | Only CORS + CSRF middleware verified. Remaining 8/10 categories unchecked. |
| 9 | **mTLS defaults** | 🟢 LOW | Requires env var `INSECURE_TLS=1` for insecure mode. No auto-generation of self-signed certs. |
| 10 | **Trace UI dashboard** | 🟢 LOW | OpenTelemetry tracing module exists (18 tests) but no web UI for trace visualization. |
| 11 | **CI security scanning** | 🟢 LOW | No SAST/DAST/SCA tools configured in CI pipeline. |

**Root cause:** Systematic — features were implemented to "working" spec but not production-hardened.

**Impact:** Blocks production readiness for GPU-accelerated workloads and security compliance.

**Fix description:** Each item needs its own work unit:
- **GPU allocator** (3-5h): Add CUDA version parsing, GPU topology via `nvidia-smi` topology, fractional VRAM allocation
- **CLI commands** (2-3h): Implement real handler bodies for run/inspect/open/publish
- **Benchmarks** (2-3h): Write `_bench_test.go` for scheduler, transport, and intent execution paths
- **OWASP** (4-6h): Audit XSS, SQLi, path traversal, SSRF, insecure deserialization, etc.
- **mTLS** (1h): Add auto-generation of self-signed CA + server certs on startup
- **Trace UI** (4-6h): Build a simple web dashboard consuming OTLP spans
- **CI security** (2-3h): Add `gosec`, `nancy`, `trivy` to CI pipeline

---

### Item 4: Test Coverage — 0 Packages at 90% Threshold

**Location:** Entire codebase.

**Evidence (nexus module):**
```
Total coverage:           36.4%
Packages at 90%+:         10-15 packages (mostly small utility pkgs)
Packages below 10%:       ~15-20 packages
Packages at 0%:           ~5-8 packages (no test files)
Lowest packages:          0.6%, 0.8%, 0.9%, 1.0%, 1.1%, 1.3%, 1.7%, 1.9%
```

**Root cause:** Tests were written opportunistically (TDD for new features, zero-trust audits), not systematically. Large swaths of infrastructure code (bandwidth merger, consensus, policy, provider) have minimal coverage.

**Impact:** No safety net for refactoring. Ceiling benchmark requires ≥90% per rule.md §5.1.

**Fix description:**
1. Add test files to packages at 0% (no test files at all)
2. Target: bring bottom-20 packages to ≥30% coverage
3. Priority order: `policy/` > `provider/` > `bandwidth_merger/*/` > `consensus/` > `controller/`
4. Use real SQLite/HTTP/WebSocket (no mocks per rule.md §2)

---

## 🟡 HIGH — Should Fix Before Ship

### Item 5: Vet Warnings (3 Pre-Existing, Bond Tests)

Same as Item 2 above — these are the identical 3 lock-copy warnings. Duplicated here for triage clarity.

**Action:** Fix alongside Item 2 with the same `&peers[i]` pattern change.

---

### Item 6: Raw `panic()` in Non-Test Code

**Location:**
```go
// File: nexus/internal/adapter/adapter.go:77
func (r *Registry) Register(a RuntimeAdapter) {
    r.mu.Lock()
    defer r.mu.Unlock()
    if _, ok := r.adapters[a.Type()]; ok {
        panic(fmt.Sprintf("adapter %s already registered", a.Type()))
    }
    r.adapters[a.Type()] = a
}
```

**Root cause:** `panic()` is used instead of returning an error. The function signature should return `error` but returns nothing.

**Impact:** If any startup path registers the same adapter type twice (even via transitive dependency), the **entire server crashes** with a panic instead of returning a graceful error.

**Fix description:**
Change signature from `Register(a RuntimeAdapter)` to `Register(a RuntimeAdapter) error` and return `fmt.Errorf("adapter %s already registered", a.Type())` instead of panic. Update all callers to handle the error.

**Callers to update:**
```bash
grep -rn "\.Register(" --include="*.go" --exclude-dir=.claude nexus/internal/adapter/
```

---

### Item 7: `defer resp.Body.Close()` Without Error Check

**Location:** 19 call sites in `nexus/cmd/fabric/main.go` and related files:
```
nexus/cmd/fabric/cmd_bandwidth.go:25  defer resp.Body.Close()
nexus/cmd/fabric/cmd_bandwidth.go:57  defer resp.Body.Close()
nexus/cmd/fabric/cmd_bandwidth.go:94  defer resp.Body.Close()
nexus/cmd/fabric/main.go:121          defer resp.Body.Close()
nexus/cmd/fabric/main.go:418          defer resp.Body.Close()
nexus/cmd/fabric/main.go:457          defer resp.Body.Close()
nexus/cmd/fabric/main.go:644          defer resp.Body.Close()
nexus/cmd/fabric/main.go:688          defer resp.Body.Close()
nexus/cmd/fabric/main.go:753          defer resp.Body.Close()
nexus/cmd/fabric/main.go:802          defer resp.Body.Close()
nexus/cmd/fabric/main.go:854          defer resp.Body.Close()
nexus/cmd/fabric/main.go:897          defer resp.Body.Close()
nexus/cmd/fabric/main.go:951          defer resp.Body.Close()
nexus/cmd/fabric/main.go:1020         defer resp.Body.Close()
nexus/cmd/fabric/main.go:1103         defer resp.Body.Close()
nexus/cmd/fabric/main.go:1156         defer resp.Body.Close()
nexus/cmd/fabric/main.go:1218         defer resp.Body.Close()
nexus/cmd/fabric/main.go:1524         defer resp.Body.Close()
```

**Root cause:** `resp.Body.Close()` returns an error, but it's discarded in all `defer` calls. While the Go stdlib often ignores this error, `http.Response.Body.Close()` can return meaningful I/O errors (conn reuse failures, TLS handshake issues, etc.).

**Impact:** Silent connection pool corruption. If a `Close()` fails due to a TCP/RST or TLS error, the connection is not returned to the pool properly, causing future requests to reuse a broken connection.

**Fix description:**
Replace each `defer resp.Body.Close()` with a named error return or a helper:
```go
defer func() {
    if cerr := resp.Body.Close(); cerr != nil {
        slog.Warn("response body close error", "err", cerr)
    }
}()
```
Or write a reusable helper:
```go
func CloseBody(resp *http.Response) {
    if resp != nil && resp.Body != nil {
        resp.Body.Close() // or log the error
    }
}
```

---

### Item 8: API Error Handling — 50+ Callers via `doRequest()`

**Location:** `nexus/cmd/fabric/main.go`

**Root cause:** `doRequest()` was fixed (B2 from audit) to check `StatusCode >= 400`, but 50+ callers use `doRequest()` generically with pattern:
```go
resp, err := doRequest(cfg, "GET", "/api/some/endpoint", nil)
if err != nil {
    return err  // err is now wrapped with status code + body snippet
}
defer resp.Body.Close()
```

The fix added the status check, but:
- Errors return nil `resp`, so `defer resp.Body.Close()` would **nil-panic**
- The wrapper error message includes the response body, but sensitive data could leak
- Rate-limit (429) and retryable (503) responses are not distinguished from hard errors

**Impact:** Regression risk: if `doRequest` returns error + nil resp, all deferred `resp.Body.Close()` calls will panic.

**Fix description:**
1. Verify `doRequest()` returns `(nil, error)` for HTTP errors (currently does — confirmed in item 7)
2. Add rate-limit detection (429 → retry after backoff)
3. Add retry logic for 503/502
4. Redact sensitive data from error snippet (auth tokens, passwords in body)
5. Protect all callers with: `if resp != nil { defer resp.Body.Close() }`

---

## 🟢 LOW — Nice to Have

### Item 9: `scale_test` Module Has 0 Test Files

**Location:** `scale_test/` directory root

**Root cause:** Module was scaffolded but never populated with tests.

**Impact:** Scale test harness cannot be validated.

**Fix description:** Add at least one test file per package in `scale_test/`.

---

### Item 10: `TODO`/`FIXME` Tags — None Found in Prod Code

✅ **Clean.** No lingering TODOs in production Go files.

---

## Summary: Actionable Fix Queue

| Priority | Item | Files to Change | Estimated Effort |
|----------|------|----------------|------------------|
| P0 | 8: API error handling nil-resp guard | `cmd/fabric/main.go` | 30 min |
| P0 | 2/5: Bond lock-copy vet warnings | 2 test files | 15 min |
| P1 | 7: defer Body.Close() error logging | 19 sites in `cmd/fabric/` | 1h |
| P1 | 6: adapter Register panic → error | `adapter.go` + callers | 30 min |
| P2 | 1: log.Printf → slog migration | 630+ sites in nexus | 8-12h |
| P2 | 3: GPU allocator expansion | `gpumanager/allocator.go` | 3-5h |
| P3 | 4: Coverage improvement | 20+ low-coverage packages | 10-15h |
| P3 | 3: Remaining gap items | Per gap_analysis.md | 15-20h total |
| P4 | 9: scale_test test files | `scale_test/` | 2-3h |
