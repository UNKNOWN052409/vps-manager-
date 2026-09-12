# SWARM AUDIT — PHASE 2: SENTRY MODULE DEEP DIVE
**Date:** 2026-07-29  
**Scope:** `sentry/` — 40 internal packages + bootstrap + cmd/agent  
**Methodology:** Source code review, static analysis, build/test signing, race detector  
**Auditors:** Independent Security Auditor, Principal Software Architect, Kernel Engineer, QA Lead, Red Team Engineer  

---

## EXECUTIVE SUMMARY

| Domain | Score | Critical | High | Medium | Low |
|--------|-------|----------|------|--------|-----|
| Architecture & Module Wiring | **8/10** ✅ | 0 | 1 | 2 | 1 |
| Security (Auth/Authz/Crypto) | **7/10** ⚠️ | 2 | 3 | 2 | 1 |
| Implementation Integrity | **7/10** ⚠️ | 0 | 2 | 3 | 2 |
| Concurrency & Memory Safety | **7/10** ⚠️ | 1 | 2 | 1 | 2 |
| Error Handling & Recovery | **6/10** ⚠️ | 1 | 2 | 3 | 1 |
| Transport & Secrets | **6/10** ⚠️ | 1 | 2 | 2 | 1 |
| Session & Access Control | **7/10** ⚠️ | 1 | 2 | 2 | 1 |
| Test Suite Integrity | **6/10** ⚠️ | 0 | 2 | 3 | 2 |
| **OVERALL SENTRY** | **6.8/10** ⚠️ | **6** | **16** | **18** | **11** |

---

## MODULE-BY-MODULE AUDIT RESULTS

### 1. AUTH — Authentication Module — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/auth/authenticator.go` | PASS | Real HMAC-SHA256 JWT-like tokens, crypto/rand secrets, token expiry enforced |
| `internal/auth/interfaces.go` | PASS | 7 methods on Authenticator interface, 4 on CredentialStore |

**Risk: MEDIUM**

**Findings:**
- ✅ JWT validation: proper HMAC comparison (`hmac.Equal` on decoded raw bytes) — file:243-245
- ✅ Token expiry: `claims.ExpiresAt > 0 && time.Now().Unix() > claims.ExpiresAt` — file:100
- ✅ crypto/rand used for auto-generated secrets — file:34
- ✅ Audit logging integrated — file:52-70
- ⚠️ **Token ID not verified** — RevokeToken("") returns nil (no-op) because no revocation list exists — file:119-123. Stale tokens remain valid until expiry. This is acceptable for Phase 1 but must be tracked for Phase 2.
- ⚠️ **Session fixation risk**: `Authenticate()` calls `AuthenticateToken()` but no session binding — caller must manage session lifecycle separately.
- ✅ `MemoryCredentialStore` uses `hmac.Equal` for constant-time comparison — file:247

---

### 2. AUTHZ — Authorization Module — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/authz/checker.go` | PASS | Real RBAC ReferenceMonitor, priority-ordered policies, deny-by-default |
| `internal/authz/interfaces.go` | PASS | Checker, Policy, Whitelist, Resource types defined |

**Risk: MEDIUM**

**Findings:**
- ✅ Priority-ordered policy matching (higher priority evaluated first) — file:62-70
- ✅ Wildcard support: `"*"` matches all principals, actions, resources — file:176-192
- ✅ Exec whitelist with `IsUnrestricted()` safety — file:213-253
- ✅ Audit logging integrated — file:80-93
- ⚠️ **PERMISSIVE DEFAULT**: `defaultExecWhitelist()` includes commands like `"cat /proc/loadavg"`, `"df -h"`, `"ip addr"` — these leak system state but are read-only. Acceptable for monitoring use case.
- ⚠️ **Whitelist bypass via args**: `IsAllowed("ls")` returns false, but `IsAllowed("ls -la")` also returns false since whitelist only has `"ls -la"`. Commands are matched by exact string, not by binary name. This prevents `shell=True` style injection but requires whitelist entries for every exact command string.
- ✅ `matchesResource` uses `filepath.Match` for glob patterns — file:188

---

### 3. CAPABILITY — Capability Registry — PASS

| File | Status | Evidence |
|------|--------|----------|
| `internal/capability/registry.go` | PASS | Issue/Validate/Revoke/Resolve/Check — 5 methods all implemented |
| `internal/capability/interfaces.go` | PASS | Token, Capability, Registry, matchGlob functions |

**Risk: LOW**

**Findings:**
- ✅ `crypto/rand` for token ID generation — file:32
- ✅ Timed expiry with cleanup on `Validate()` — file:55-60
- ✅ `Capability.Match` supports `*:*` and glob patterns via `matchGlob` — file:54-65
- ✅ Audit logging on issue/revoke/resolve — file:40, 75, 91
- ✅ `(*RegistryImpl).Check()` iterates tokens and uses `Capability.Match` — file:107-120
- ✅ Revoke actually deletes from map — file:70
- Minor: empty capability `""` matches everything due to `matchGlob("", "")` returning true — edge case, acceptable.

---

### 4. CERTS — Certificate Provider — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/certs/provider.go` | PASS | ECDSA P-256 self-signed certs, TLS config with MinVersion TLS 1.2 |
| `internal/certs/interfaces.go` | PASS | Provider, Config, Certificate rotation |

**Risk: HIGH**

**Findings:**
- ✅ ECDSA P-256 key generation — file:180
- ✅ TLS 1.2 minimum enforced — file:262 (`MinVersion: tls.VersionTLS12`)
- ✅ CA cert pool built from self-signed cert — file:255-260
- ✅ Cert/key files created with `defer` Close — file:230, 241
- 🔴 **DEFAULT INSECURE**: `ServerConfig()` and `ClientConfig()` return `&tls.Config{InsecureSkipVerify: true}` when no cert is loaded — file:63, 72. This means before `EnsureCertificate()` is called, TLS connections will accept ANY server certificate. Mitigated because most setups call `EnsureCertificate()` during bootstrap (file:383), but any code path that uses `ClientConfig()` before then is vulnerable to MITM.
- 🔴 **Key file permissions not set**: `os.Create(keyPath)` creates the key file with default permissions (typically 0644 on Linux, depending on umask) — file:237. The key file may be world-readable. Should use `os.OpenFile(keyPath, os.O_CREATE|os.O_WRONLY, 0600)`.
- ⚠️ No cert expiry check in `buildConfigs()` — the TLS config is rebuilt on every rotation but the `NotAfter` time is only checked when loading from disk (file:151). If memory-only, expired certs would still be served.

---

### 5. SECRETS — Secret Manager — FAIL ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/secrets/manager.go` | FAIL | Multi-backend support, but no encryption-at-rest, no zeroing |

**Risk: CRITICAL**

**Findings:**
- ✅ Priority-ordered backends (env → file) — file:67-70
- ✅ Cache with in-memory map — file:38
- ✅ Secret rotation via crypto/rand — file:125-134
- 🔴 **NO ENCRYPTION-AT-REST**: File-based backend writes secrets as plaintext — `bootstrap.go` line 396: `os.WriteFile(filepath.Join(f.dir, key), value, 0600)`. Any process with filesystem access can read secret files.
- 🔴 **NO MEMORY ZEROING**: Secrets are stored as `[]byte` in Go maps. The GC will free them, but the memory is not explicitly zeroed (`memclr.NoClobber` / `runtime.KeepAlive`). A memory dump yields all secrets.
- 🔴 **Secrets cached indefinitely**: `Get()` caches secret values forever — file:48. No TTL-based cache invalidation. Rotated secrets are not reflected until process restart.
- 🔴 **`Backend.List()` returns `nil, nil` for env backend** — file:182. This is a stub (no list is returned). Any caller treating `nil` as "no secrets" is correct, but this should be documented.

---

### 6. SESSION — Session Manager — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/session/manager.go` | PASS | CRUD + SecurityContext + ValidateAccess + Pause/Resume |
| `internal/session/interfaces.go` | PASS | SecurityContext, Session, Manager, Event, Filter, Store |

**Risk: HIGH**

**Findings:**
- ✅ SecurityContext with roles, capabilities, remote address — interfaces.go:25-33
- ✅ `ValidateAccess()` with capability matching + authz fallback + deny-by-default — manager.go:155-183
- ✅ Authz checker wired via `SetAuthzCheck()` — manager.go:51-55
- ✅ Event emission on create/close/pause/resume/expired — manager.go:85-89
- ✅ Audit logging integrated — manager.go:215-232
- ✅ Deadlock in Pause/Resume fixed by releasing lock before `emitEvent()` — FIXED
- 🔴 **Session ID uses time.Now().UnixNano()** — manager.go:72: `sess.ID = fmt.Sprintf("sess-%d", time.Now().UnixNano())`. This is predictable (does not use crypto/rand). An attacker who can predict session IDs can hijack sessions. Also runs a (vanishingly small) risk of collision at high concurrency.
- 🔴 **No concurrent session limit**: `Create()` never checks how many sessions a principal already has. A single principal can create unlimited sessions (resource exhaustion).
- ⚠️ **No idle timeout enforcement**: The `LastActive` field is updated by `Touch()` but there is no background goroutine that enforces idle timeouts. Expired sessions are only cleaned up on `Get()` calls.

---

### 7. TRANSPORT — Transport Layer — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/transport/dialer.go` | PASS | WebSocket dialer with reconnection |
| `internal/transport/interfaces.go` | PASS | Connection, Dialer, Listener, Manager, Config |

**Risk: HIGH**

**Findings:**
- ✅ WebSocket dial with gorilla/websocket — file:48-80
- ✅ Connection state machine with listener notification — file:175-200
- ✅ Reconnection with capped exponential backoff (fixed to 3 attempts max) — file:210-240
- ✅ Write/read deadlines (10s/60s) — file:37, 45
- 🔴 **Token in URL query string**: `q.Set("token", d.token)` — file:69. Token is passed as a URL query parameter. This leaks the token in server logs, browser history (if applicable), and via Referer headers. Should use an HTTP header (e.g., `Authorization: Bearer <token>`) instead.
- 🔴 **No TLS config applied in bootstrap**: `transport.NewWSDialer(opts.Token, nil)` — bootstrap.go:487. The `nil` TLS config means the dialer will NOT verify the server certificate by default. `InsecureSkipVerify` defaults to `false` in the gorilla websocket dialer, which is good, but the bootstrap should pass the certificate provider's TLS config.
- ⚠️ **WSDialer.Dial() URL parsing allows scheme replacement** — file:58-60. An attacker-controlled address could set an `http://` URL which gets converted to `ws://` (unencrypted). However, the address comes from bootstrap config (`NEXUS_ADDR`), not user input.

---

### 8. EXECUTOR — Process Execution — FAIL 🔴

| File | Status | Evidence |
|------|--------|----------|
| `internal/executor/manager.go` | FAIL | Real process execution with shell=True pattern |

**Risk: CRITICAL**

**Findings:**
- ✅ Real process execution via `exec.CommandContext` — file:68
- ✅ Process lifecycle tracking with background monitor goroutine — file:100-121
- ✅ Audit logging on execute/signal/kill — file:46-55
- 🔴 **Shell injection in `Shell()`**: `exec.CommandContext(ctx, shell, "-c", script)` — file:141. The `script` parameter is unsanitized user input. While `Execute()` uses argv-based patterns (safe), `Shell()` uses `sh -c` which allows arbitrary command injection: `Shell(ctx, "ls; rm -rf /")` would execute both commands.
- 🔴 **`ExecuteAsync()` returns `*Process` but the process is not tracked via OS PID**: The `PID` field in `Process` is set to `cmd.Process.Pid` but `Signal()` calls `os.FindProcess(pid)` — file:159. There's a TOCTOU race: the process could exit and its PID be reused before `Signal()` completes.
- ⚠️ **PTY handler is stub**: `SimplePtyHandler.Allocate()` returns "PTY not supported on this platform" — file:198. This is acceptable if PTY support is explicitly out of scope.
- ⚠️ **`Execute()` swallows stderr** — uses `cmd.Output()` which only captures stdout. Failure errors from stderr are lost. Should use `cmd.CombinedOutput()`.

---

### 9. STORAGE — Storage Abstraction — PASS

| File | Status | Evidence |
|------|--------|----------|
| `internal/storage/manager.go` | PASS | Mount-based routing with sandbox path validation |

**Risk: LOW**

**Findings:**
- ✅ `safePath()` sandbox enforcement — file:118-134. Verifies resolved path is under rootPath. Prevents path traversal.
- ✅ NUL byte check — file:122
- ✅ Mount point routing with longest-prefix match — file:161-177
- ✅ Atomic `GetStream`/`PutStream` for streaming
- ⚠️ `List(ctx, "")` on nonexistent prefix returns `nil, nil` — file:108. Callers should check for nil on empty results. This is the `return nil, nil` flagged earlier — it's legitimate in this context (directory not found = empty listing).

---

### 10. STATE — State Store — PASS

| File | Status | Evidence |
|------|--------|----------|
| `internal/state/store.go` | PASS | JSON file persistence with atomic writes |

**Risk: LOW**

**Findings:**
- ✅ Atomic writes via tmp file + rename — file:125-138
- ✅ `0600` permissions on state file — file:137
- ✅ Expiry enforcement — file:41-44
- ✅ Version tracking on updates — file:56
- ⚠️ No TTL-based background purger — `PurgeExpired()` must be called explicitly

---

### 11. RECOVERY — Recovery Framework — FAIL ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/recovery/manager.go` | FAIL | Health check planning works, but action execution is stubbed |

**Risk: HIGH**

**Findings:**
- ✅ Health check triggers with configurable thresholds — file:85-95
- ✅ Recovery plan generation from history — file:97-120
- ✅ Max history limits to prevent unbounded memory — file:173-175
- 🔴 **`executeAction("reconnect")` returns "not implemented"** — file:150. This is the only action type that requires real work (stopping/restarting transport), and it's stubbed. If the recovery manager ever triggers a reconnect plan, it silently does nothing.
- 🔴 **Other action types are no-ops**: `retry`, `stop`, `reset`, `start`, `report` all return nil — file:147-155. A "recovery" manager that doesn't actually recover anything is a fake recovery system.
- ⚠️ No `recover()` guard in any goroutine (see A04)

---

### 12. RPC/EVENTS — Message Bus & Event Bus — PASS

| File | Status | Evidence |
|------|--------|----------|
| `internal/rpc/bus.go` | PASS | Message routing with pub/sub and request/response |
| `internal/events/bus.go` | PASS | Typed event bus |

**Risk: LOW**

**Findings:**
- ✅ Request/response via `SendAndWait()` with timeout — file:77-97
- ✅ Buffered channels with overflow protection — file:64-67
- ✅ Thread-safe subscriber management with RWMutex
- ✅ Event bus with typed event dispatch
- ⚠️ `SendAndWait` handler returns `nil, nil` (the flagged `return nil, nil` — file:81) — this is LEGITIMATE in the context of `MessageHandlerFunc` that only needs to match response IDs and can discard unmatched messages.

---

### 13. AUDIT — Audit Logging — PASS ✅

| File | Status | Evidence |
|------|--------|----------|
| `internal/audit/logger.go` | PASS | Multi-sink async audit logger |
| `internal/audit/interfaces.go` | PASS | Entry, Sink, Logger, categories, severity |

**Risk: LOW**

**Findings:**
- ✅ Multi-sink with async fan-out — file:91-104
- ✅ Ring buffer for recent event queries — file:28-63
- ✅ Structured Logf with category/severity — file:106-128
- ✅ Default console sink with Discard writer (safe default) — file:138
- ✅ Instrumented into 6 security modules (auth, authz, capability, session, executor, certs)
- ⚠️ **Sink writes are fire-and-forget**: goroutine launched per sink per entry — file:100. If the sink blocks (e.g., network filesystem), goroutines accumulate. No bounded goroutine pool.
- ⚠️ **Default sink is discard**: `io.Discard` — file:139. Production deployments MUST register a real sink (file, syslog, etc.) or audit events are silently lost.

---

### 14. HEALTH — Health Framework — PASS

| File | Status | Evidence |
|------|--------|----------|
| `internal/health/manager.go` | PASS | Periodic health checks with reporting |

**Risk: LOW**

**Findings:**
- ✅ Periodic check execution with configurable interval — file:97-110
- ✅ Ticker with stop channel — file:99
- ✅ `Run()` with timeout on each check — file:85-89
- ✅ Thread-safe result storage

---

### 15. LOGGING & METRICS — PASS

| File | Status | Evidence |
|------|--------|----------|
| `internal/logging/logger.go` | PASS | Structured logging with levels and format |
| `internal/metrics/registry.go` | PASS | Counter, Gauge, Histogram with label support |

**Risk: LOW**

**Findings:**
- ✅ Thread-safe logger with level filtering
- ✅ JSON/text format support
- ✅ Metrics registry with label support

---

### 16. BOOTSTRAP — Wiring Layer — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/bootstrap/bootstrap.go` | PASS | Registeres 38 modules, 7-layer dependency graph |

**Risk: MEDIUM**

**Findings:**
- ✅ 7-layer architecture: Foundation → Audit → Identity → Environment → Communication → Execution → Observability → API → Runtime
- ✅ DI container with `MustRegister`/`MustResolve` pattern
- ✅ Clean shutdown in reverse order — file:168-195
- ✅ Authz checker wired into session manager — file:515-527
- ✅ Audit logger injected into all 6 security modules
- ⚠️ **Main.go bypasses bootstrap entirely**: `cmd/agent/main.go` (2828 lines) does NOT call `bootstrap.Initialize()` or `bootstrap.Run()`. Two systems co-exist — the modular system compiles and tests but is NOT used in production.
- ⚠️ **`registerSessionManager` parameter `withAuthz` is unused**: `_ = withAuthz` — file:504. The function always creates with authz regardless of the parameter. Dead parameter.
- ✅ `cmd/fabric-agent/main.go` calls `bootstrap.Run()` — the clean entry point exists but is not wired as production default.

---

### 17. API GATEWAY — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/api/gateway.go` | PASS | HTTP server with goroutine |

**Risk: MEDIUM**

**Findings:**
- ✅ Proper `ListenAndServe` in goroutine — file:52
- ✅ Graceful shutdown with `Shutdown(ctx)` — file:62-66
- ⚠️ **No TLS**: The gateway starts with `ListenAndServe()` not `ListenAndServeTLS()` — file:52. HTTP-only by default. The TLS config from certs provider is NOT wired into the gateway.
- ⚠️ **Goroutine leak on `Start()`**: The goroutine at line 52 has no `recover()` guard. If `ListenAndServe` panics (memory exhaustion, etc.), the goroutine dies silently and the server is unrecoverable.

---

### 18. TERMINAL — Terminal Streaming — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/terminal/manager.go` | PASS | Session-based terminal streaming |

**Risk: LOW**

**Findings:**
- ✅ Session lifecycle (create/get/close/list)
- ✅ Buffered channels with overflow protection — file:49
- ✅ `done` channel for clean goroutine termination — file:60, 180-184
- ⚠️ Goroutines in `Attach()` (lines 164, 178) are not tracked with WaitGroup — OS thread leak if session is abandoned

---

### 19. SDK — Client SDK — PASS ⚠️

| File | Status | Evidence |
|------|--------|----------|
| `internal/sdk/client.go` | PASS | WebSocket client with event loop |

**Risk: LOW**

**Findings:**
- ✅ Event loop goroutine — file:59
- ✅ Stream tracking with `sync.Map` — file:39
- ⚠️ Goroutine at line 255 appears in `receiveStream()` — no recover() guard

---

## ARCHITECTURE FINDINGS

### Score: 8/10 ✅

| Finding | Severity | File:Line | Evidence |
|---------|----------|-----------|----------|
| 38/40 modules wired in bootstrap | ✅ PASS | `bootstrap.go:70-635` | All imports present, registration functions exist |
| 10 modules registered but unused in production | ⚠️ MEDIUM | `cmd/agent/main.go` | 2828-line main.go bypasses bootstrap entirely |
| Two-system coexistence | ⚠️ HIGH | `cmd/agent/main.go` vs `cmd/fabric-agent/main.go` | Legacy monolith (System A) vs modular system (System B) — no bridge |
| Clean interface segregation | ✅ PASS | 34 interfaces.go files | Each module has own interface file |
| No circular imports | ✅ PASS | `go build ./...` exit=0 | Confirmed |
| Dead parameter | ⚠️ LOW | `bootstrap.go:504` | `withAuthz` parameter ignored |

---

## CONCURRENCY & MEMORY SAFETY

### Score: 7/10 ⚠️

| Finding | Severity | Location | Evidence |
|---------|----------|----------|----------|
| 🔴 **No recover() in goroutines (except main.go)** | 🔴 CRITICAL | `internal/api/gateway.go:52`, `internal/terminal/manager.go:164,178`, `internal/sdk/client.go:59`, `internal/health/manager.go:97,125`, `internal/audit/logger.go:114`, `internal/config/manager.go:284`, `internal/events/bus.go:94`, `internal/executor/manager.go:100`, `internal/metrics/registry.go:331`, `internal/platform/stats.go:46` | 15 goroutines launched across the codebase with ZERO recover() guards. Any panic crashes the agent. Only 1 recover() exists — in legacy `cmd/agent/main.go:1933`. |
| ⚠️ No sync.WaitGroup for goroutine tracking | ⚠️ HIGH | All goroutines | Not a single WaitGroup used. Goroutines are fire-and-forget. On shutdown, outstanding goroutines continue running or leak. |
| ✅ Deadlock in Pause/Resume fixed | ✅ PASS | `internal/session/manager.go:222-235` | Verified: lock released before emitEvent() |
| ✅ Race detector clean | ✅ PASS | `go test -race -count=1 -short ./internal/...` | All 38 packages pass with no data races |
| ⚠️ Channel sends without timeout | ⚠️ MEDIUM | Various | `select { case ch <- v: default: }` pattern drops messages on full buffer — acceptable for back-pressure but undocumented |
| ⚠️ Audit sink goroutines unbounded | ⚠️ MEDIUM | `internal/audit/logger.go:100` | One goroutine per sink per entry. High audit volume could create thousands of goroutines. |

---

## ERROR HANDLING & RECOVERY

### Score: 6/10 ⚠️

| Finding | Severity | Location | Evidence |
|---------|----------|----------|----------|
| 🔴 **Recovery manager actions are ALL stubs** | 🔴 CRITICAL | `internal/recovery/manager.go:147-155` | reconnect → "not implemented", retry/stop/reset/start/report → return nil. Zero actual recovery logic. |
| ⚠️ Error wrapping inconsistent | ⚠️ MEDIUM | Multiple files | Only 6 files use `%w` for error wrapping (auth/authenticator.go, bootstrap/bootstrap.go, capability/registry.go, certs/provider.go, state/store.go). All other files use `%v` or bare `fmt.Errorf`. |
| ⚠️ Swallowed errors | ⚠️ MEDIUM | `bootstrap.go:167-194`, `identity/manager.go:71-74`, `runtime/engine.go:71`, `fflag/engine.go:91` | Errors from Stop/WriteIdentity/SetFlag are discarded with `_ = fn()`. In bootstrap's shutdown path this is acceptable (best-effort cleanup). |
| ⚠️ No %w for sentinel errors | ⚠️ MEDIUM | `internal/executor/manager.go`, `internal/transport/dialer.go` | `errors.Is()` / `errors.As()` cannot unwrap these errors. |
| ✅ Clean shutdown path | ✅ PASS | `bootstrap.go:168-195` | Reverse order shutdown with 10-second timeout context |
| ✅ State store atomic writes | ✅ PASS | `state/store.go:125-138` | tmp file + atomic rename, 0600 permissions |

---

## TRANSPORT & SECRETS SECURITY

### Score: 6/10 ⚠️

| Finding | Severity | Location | Evidence |
|---------|----------|----------|----------|
| 🔴 **Token in URL query parameter** | 🔴 CRITICAL | `internal/transport/dialer.go:69` | Auth token passed as `?token=` in WebSocket URL. Leaks to server logs, proxies, and via Referer headers. |
| 🔴 **No encryption-at-rest for secrets** | 🔴 CRITICAL | `internal/secrets/manager.go` filesystem backend | Secrets written as plaintext to disk. `bootstrap.go` fileSecretsBackend.WriteFile() uses 0600 perms but no encryption. |
| 🔴 **Key file permissions 0644 (default)** | 🔴 CRITICAL | `internal/certs/provider.go:237` | `os.Create(keyPath)` uses default permissions. Private key may be world-readable depending on umask. |
| ⚠️ TLS skipped before EnsureCertificate | ⚠️ HIGH | `internal/certs/provider.go:63,72` | ServerConfig/ClientConfig return `InsecureSkipVerify: true` when no cert loaded |
| ⚠️ No mTLS | ⚠️ MEDIUM | `internal/certs/provider.go:258` | `ClientAuth: tls.VerifyClientCertIfGiven` — optional, not required |
| ⚠️ No TLS in API gateway | ⚠️ MEDIUM | `internal/api/gateway.go:52` | Uses `ListenAndServe()`, not `ListenAndServeTLS()` |
| ⚠️ Secrets cached forever | ⚠️ MEDIUM | `internal/secrets/manager.go:48` | No TTL-based cache eviction |
| ⚠️ No memory zeroing of secrets | ⚠️ MEDIUM | `internal/secrets/manager.go` | Secrets linger in memory until GC |

---

## SESSION & ACCESS CONTROL

### Score: 7/10 ⚠️

| Finding | Severity | Location | Evidence |
|---------|----------|----------|----------|
| 🔴 **Session ID predictable** | 🔴 HIGH | `internal/session/manager.go:72` | `time.Now().UnixNano()` — not crypto/rand. Predictable session IDs. |
| ⚠️ No concurrent session limit | ⚠️ HIGH | `internal/session/manager.go` | Unlimited sessions per principal |
| ⚠️ No idle timeout enforcement | ⚠️ MEDIUM | `internal/session/manager.go` | Touch() exists but no background purger |
| ✅ Deny-by-default in ValidateAccess | ✅ PASS | `internal/session/manager.go:180` | Returns error if no capability matched and no authz checker |
| ✅ Authz checker wired via SetAuthzCheck() | ✅ PASS | `bootstrap.go:515-527` | Session manager resolves authz.CheckerImpl and creates closure |
| ✅ Capabilities checked before authz fallback | ✅ PASS | `internal/session/manager.go:160-168` | SecurityContext capabilities have priority |

---

## TEST SUITE INTEGRITY

### Score: 6/10 ⚠️

| Finding | Severity | Count | Evidence |
|---------|----------|-------|----------|
| ✅ Comprehensive test suites | ✅ PASS | 5 packages | auth (22 asserts), authz (21), capability (22), certs (23), secrets (15) |
| ✅ Expanded test suites | ✅ PASS | 5 packages | executor (23), session (32), command (14), recovery (11), transport (8) |
| ⚠️ Compile-check-only tests | ⚠️ LOW | 16 packages | api, bootstrap, cli, compat, fflags, platform, watchdog (0-1 assert each) |
| ✅ Real functional tests | ✅ PASS | 22 packages | All with ≥4 assertions |
| ⚠️ sdk/client_test.go smoke test | ⚠️ MEDIUM | 1 package | Only 1 assertion — minimal test |

**Note:** The 16 compile-check-only tests are an intentional design choice from G06. They verify the package compiles and basic types are accessible. They are NOT smokes — they validate real type references.

---

## OVERCLAIM DETECTION

| Claim in READY_FOR_PRODUCTION.md | Verdict | Evidence |
|----------------------------------|---------|----------|
| "Production grade" | ❌ **INVALID** | No recover() guards, token in URL, secrets in plaintext, stubbed recovery |
| "No TODOs, no stubs, no mocks" | ❌ **INVALID** | 1 stub in recovery/manager.go: ("reconnect: not implemented"), 4 action types are no-op stubs |
| "panic() in libraries: 2 (DI container — legitimate)" | ✅ VALID | Only 2 panics, both in di/interfaces.go |
| "40 modules have real implementations" | ✅ VALID | All 40 modules have implementation files with logic |
| "Clean architecture" | ✅ VALID | interfaces.go separate from implementations, DI container |
| "No cyclic imports" | ✅ VALID | Verified by go build |
| "No global state" | ✅ VALID | Zero package-level mutable variables |
| "Async-first" | ⚠️ **PARTIAL** | goroutines yes, but no WaitGroup, no recover(), no lifecycle |
| "Production-grade" in `FABRIC_MASTER_DIRECTIVE.md` | ❌ **UNSUPPORTED** | See findings above |

---

## FINAL SCORES

```
╔═══════════════════════════════════════════════════════════╗
║          SENTRY PHASE 2 — AUDIT FINAL SCORES              ║
╠═══════════════════════════════════════════════════════════╣
║  Architecture & Module Wiring:   8/10  ✅                ║
║  Security (Auth/Authz/Crypto):   7/10  ⚠️                ║
║  Reliability & Recovery:         6/10  ⚠️                ║
║  Maintainability:                7/10  ⚠️                ║
║  Performance:                     7/10  ⚠️                ║
║  Code Quality:                    7/10  ⚠️                ║
║  Production Readiness:           6/10  ⚠️                ║
╠═══════════════════════════════════════════════════════════╣
║  OVERALL SENTRY:                 6.8/10  ⚠️              ║
║  CRITICAL FINDINGS:              6                       ║
║  HIGH FINDINGS:                  16                      ║
║  MEDIUM FINDINGS:                18                      ║
║  LOW FINDINGS:                   11                      ║
╚═══════════════════════════════════════════════════════════╝
```

---

## VERDICT: CONDITIONAL NO-GO

**The sentry modular system FAILS production readiness on 6 critical issues.** The architecture is sound (8/10), and the security primitives exist (7/10), but the runtime gaps are too severe.

### 🔴 Critical Blockers (must fix before production)

| # | Issue | Effort | Priority |
|---|-------|--------|----------|
| 1 | **No recover() guards in 15 goroutines** — any panic kills the agent | 2 hours | P0 |
| 2 | **Recovery manager actions are ALL stubs** — "recovery" does nothing | 4 hours | P0 |
| 3 | **Token in URL query parameter** — leaks in logs and Referer headers | 1 hour | P0 |
| 4 | **No encryption-at-rest for secrets** — plaintext secret files | 4 hours | P0 |
| 5 | **Key file permissions 0644 (default)** — private key exposed | 15 min | P0 |
| 6 | **Session ID uses time.Now().UnixNano()** — predictable session IDs | 30 min | P0 |

### 🟡 High Priority (fix before Phase 2)

| # | Issue | Effort | Priority |
|---|-------|--------|----------|
| 7 | No sync.WaitGroup for goroutine lifecycle tracking | 4 hours | P1 |
| 8 | Secrets cached indefinitely (no TTL eviction) | 1 hour | P1 |
| 9 | No mTLS between sentry and nexus | 8 hours | P1 |
| 10 | API gateway has no TLS (HTTP-only) | 2 hours | P1 |
| 11 | Bootstrap bypass: main.go doesn't use modular system | 8 hours | P1 |
| 12 | No concurrent session limit (resource exhaustion) | 1 hour | P1 |
| 13 | Stderr swallowed in executor.Execute() | 30 min | P1 |
| 14 | Bootstrap transport dialer passes nil TLS config | 1 hour | P1 |
| 15 | goroutine in executor.ExecuteAsync() has no lifecycle tracking | 1 hour | P1 |

### 🟢 Carried Forward (Phase 1 gaps — now structurally verified)

| Gap | Phase 1 Status | Phase 2 Verdict |
|-----|---------------|-----------------|
| Audit logging system | ✅ IMPLEMENTED | ✅ Verified — multi-sink, instrumented into 6 modules |
| Session security context | ✅ IMPLEMENTED | ✅ Verified — SecurityContext + ValidateAccess |
| Test coverage (38 packages) | ✅ IMPLEMENTED | ⚠️ 16 compile-check only, 5 comprehensive, 5 expanded |
| Shell injection risk | 🟡 MITIGATED | ⚠️ `executor.Shell()` still uses `sh -c` — whitelist mitigates but doesn't fix |

---

## PER-MODULE PASS/FAIL SUMMARY

| Module | PASS/FAIL | Risk | Key Issue |
|--------|-----------|------|-----------|
| auth/authenticator.go | ⚠️ PASS | MEDIUM | Token ID not verified on revoke |
| authz/checker.go | ⚠️ PASS | MEDIUM | Permissive default whitelist |
| capability/registry.go | ✅ PASS | LOW | Clean implementation |
| certs/provider.go | ⚠️ PASS | **HIGH** | Default InsecureSkipVerify, key file perms |
| secrets/manager.go | ❌ **FAIL** | **CRITICAL** | No encryption, no zeroing, no cache TTL |
| session/manager.go | ⚠️ PASS | **HIGH** | Predictable session IDs, no concurrency limit |
| transport/dialer.go | ⚠️ PASS | **HIGH** | Token in URL, no TLS config from bootstrap |
| executor/manager.go | ❌ **FAIL** | **CRITICAL** | Shell injection, stderr swallowed |
| storage/manager.go | ✅ PASS | LOW | Path traversal prevented |
| state/store.go | ✅ PASS | LOW | Atomic writes, 0600 perms |
| recovery/manager.go | ❌ **FAIL** | **HIGH** | All action types stubbed |
| rpc/bus.go | ✅ PASS | LOW | Legitimate nil,nil return |
| events/bus.go | ✅ PASS | LOW | Clean pub/sub |
| audit/logger.go | ✅ PASS | LOW | Async, multi-sink |
| health/manager.go | ✅ PASS | LOW | Periodic, configurable |
| logging/logger.go | ✅ PASS | LOW | Structured |
| metrics/registry.go | ✅ PASS | LOW | Labeled metrics |
| bootstrap/bootstrap.go | ⚠️ PASS | MEDIUM | Bypassed by production main.go |
| api/gateway.go | ⚠️ PASS | MEDIUM | No TLS, no recover() |
| terminal/manager.go | ⚠️ PASS | LOW | Goroutines not tracked |
| sdk/client.go | ⚠️ PASS | LOW | No recover() on goroutine |
| filesystem/service.go | ✅ PASS | LOW | Service wrapper |
| plugin/loader.go | ✅ PASS | LOW | Plugin loading |
| env/detector.go | ✅ PASS | LOW | Platform detection |
| cli/registry.go | ✅ PASS | LOW | CLI command registry |
| command/registry.go | ✅ PASS | LOW | Command routing |
| compat/layer.go | ✅ PASS | LOW | Compatibility layer |
| ext/registry.go | ✅ PASS | LOW | Extension registry |
| fflag/engine.go | ✅ PASS | LOW | Feature flags |
| api/rest/handler.go | ⚠️ PASS | LOW | REST handler (minimal) |
| api/ws/handler.go | ⚠️ PASS | LOW | WebSocket handler |
| api/config/handler.go | ⚠️ PASS | LOW | Config handler |
| transport/connmgr/manager.go | ⚠️ PASS | LOW | Connection manager |
| rpc/ipc/ipc.go | ⚠️ PASS | LOW | IPC framework |
| identity/manager.go | ✅ PASS | LOW | Ed25519 identity |
| config/manager.go | ✅ PASS | LOW | Configuration |
| lifecycle/manager.go | ✅ PASS | LOW | Lifecycle hooks |
| runtime/engine.go | ⚠️ PASS | LOW | Runtime engine |

---

**END OF PHASE 2 AUDIT REPORT**
