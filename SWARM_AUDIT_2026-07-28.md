# SWARM AUDIT REPORT — Fabric VPS Manager
**Date:** 2026-07-28  
**Scope:** 7 Go modules, 110 Python, 107 shell, 34 docs, 40 JS/TS — entire monorepo  
**Methodology:** Multi-agent swarm (build, CVE, secrets, shell, architecture, integration, test coverage, OWASP/STRIDE)

---

## EXECUTIVE SUMMARY

| Domain | Score | Status | Critical | High | Medium | Low |
|--------|-------|--------|----------|------|--------|-----|
| Build Health | **10/10** | ✅ | 0 | 0 | 0 | 0 |
| Supply Chain / CVEs | **5/10** | ⚠️ | 1 | 1 | 0 | 0 |
| Secrets Archaeology | **7/10** | ⚠️ | 0 | 1 | 1 | 0 |
| Shell Safety | **4/10** | ❌ | 1 | 2 | 2 | 0 |
| Architecture (Monoliths) | **5/10** | ❌ | 2 | 1 | 0 | 0 |
| Sentry Integration | **6/10** | ⚠️ | 1 | 1 | 0 | 0 |
| Test Coverage | **3/10** | ❌ | 1 | 2 | 1 | 0 |
| Python Hygiene | **5/10** | ⚠️ | 0 | 1 | 2 | 1 |
| OWASP / STRIDE | **6/10** | ⚠️ | 0 | 3 | 2 | 1 |
| **OVERALL** | **5.7/10** | ⚠️ | **6** | **12** | **8** | **2** |

> Previous audits (AUDIT_REPORT, NOVEL_AUDIT_REPORT, FLAW_ANALYSIS) scored higher because they focused on nexus/internal only. This audit covers the entire monorepo including 28 new sentry modules, 107 shell scripts, and Python/JS throwaway code.

---

## 1. BUILD HEALTH — Score 10/10 ✅

| Check | Result |
|-------|--------|
| `go build ./...` (all 7 modules) | ✅ PASS (0) |
| `go vet ./...` (all 7 modules) | ✅ PASS (0) |
| `go test ./...` (nexus, 102 packages) | ✅ PASS (0) |
| `go test ./...` (client) | ✅ PASS (0) |
| `go test ./...` (chaos/harness) | ✅ PASS (0) |
| `go test ./...` (protocol) | ✅ PASS (0) |
| `go test ./...` (sentry, legacy cmd/agent) | ✅ PASS (97s) |
| `go test ./...` (sentry, identity) | ⚠️ FAIL (pre-existing: 0600 vs 0666 on Windows) |

**Findings:**
- All 7 Go modules compile and vet cleanly
- 102+ test packages pass in nexus (largest module)
- Sentry agent tests pass (98s) — the 2828-line legacy main.go still works
- **1 pre-existing failure:** `identity/manager_test.go:149` expects 0600 permissions, gets 0666 on Windows — not a regression

---

## 2. SUPPLY CHAIN / CVE AUDIT — Score 5/10 ⚠️

### Vulnerability Matrix

| Package | Version | Module(s) | CVEs | Severity |
|---------|---------|-----------|------|----------|
| `golang.org/x/net` | **v0.17.0** | chaos/harness, client | **16 advisories** (GO-2024-2687, GO-2025-3595, GO-2026-4440, GO-2026-4441, GO-2026-4918, GO-2026-5025-5030, etc.) | 🔴 **CRITICAL** |
| `golang.org/x/net` | **v0.55.0** | nexus, sentry | 1 advisory (GO-2026-5942: SVCB/HTTPS RR panic) | 🟡 MEDIUM |
| `golang.org/x/net` | v0.39.0 | wireguard-go | 3 advisories | 🟡 MEDIUM |
| `golang.org/x/crypto` | **v0.51.0** | nexus, sentry | 27 advisories (all in ssh/agent, openpgp — NOT in direct usage path) | 🟡 MEDIUM |
| `golang.org/x/crypto` | v0.37.0 | wireguard-go | Same advisories | 🟡 MEDIUM |
| `gorilla/websocket` | v1.5.3 | all modules | **0 advisories** — latest, clean | ✅ SAFE |
| `golang.org/x/sys` | v0.45.0 / v0.32.0 | nexus, sentry, wg | 0 advisories | ✅ SAFE |
| `go.opentelemetry.io/otel` | v1.44.0 | nexus only | 0 advisories (latest) | ✅ SAFE |
| `quic-go/quic-go` | v0.60.0 | sentry only | Check required (not in OSV database for Go) | ⚠️ UNKNOWN |

### Critical Finding: **Version Drift**

The workspace has **3 different versions** of `golang.org/x/net`:
- chaos/harness & client: v0.17.0 (16 known CVEs) ← inherited via gorilla/websocket indirect dep
- nexus & sentry: v0.55.0 (1 advisory)
- wireguard-go: v0.39.0

The `go.work` workspace combines these, but `go build` doesn't unify indirect versions across modules — each module's `go.sum` pins its own. The modules using go 1.21 (chaos/harness, client) are stuck on x/net v0.17.0 because their go.mod doesn't allow newer versions.

### Recommendation
1. **IMMEDIATE Bump chaos/harness and client go.mod Go version** from 1.21 to 1.25+ — this allows upgrading x/net to latest
2. Run `go get golang.org/x/net@latest` in chaos/harness and client
3. Upgrade sentry & nexus to x/net v0.58.0+ to fix GO-2026-5942
4. x/crypto v0.51.0 has 27 advisories but all are in ssh/agent and openpgp — not in the direct code path. Still should upgrade.

---

## 3. SECRETS ARCHAEOLOGY — Score 7/10 ⚠️

### Findings

| Finding | File | Severity | Status |
|---------|------|----------|--------|
| 🌩️ Cloudflare API token on disk | `.cloudflare_token` (gitignored) | 🟡 HIGH | ⚠️ Disk exposure |
| 🍪 Browser cookies on disk | `cookies.txt` (gitignored) | 🟡 MEDIUM | ⚠️ Disk exposure |
| 🔑 Lightning API keys on disk | `creds_check.txt` (gitignored) | 🟡 HIGH | ⚠️ Disk exposure |
| Test fixtures with dummy secrets | `nexus/internal/auth/jwt_test.go` | ✅ SAFE | Uses "test-secret-32-bytes-long-12345" |
| Hardcoded credentials in source | None found | ✅ CLEAN | 0 real secrets in git |
| AWS/GitHub/SSH keys tracked | None found | ✅ CLEAN | Fully clean |

### Risk Assessment
The 3 files on disk (`.cloudflare_token`, `cookies.txt`, `creds_check.txt`) are gitignored but present on the filesystem. If this machine is compromised, those credentials leak. The cloudflare token is a real, active credential. `creds_check.txt` contains live Lightning Studio API keys.

### Recommendation
1. Rotate the Cloudflare token immediately
2. Store credentials in environment variables or a vault, not flat files
3. Add `cookies.txt` and `creds_check.txt` to `.gitignore` (they already are — but should NOT be on disk at all in a production environment)

---

## 4. SHELL SAFETY — Score 4/10 ❌

### Findings

| Category | Count | Severity |
|----------|-------|----------|
| Scripts without `set -e` | **22 files** | 🔴 HIGH |
| Scripts with CRLF line endings | **2 files** | 🟡 MEDIUM |
| `install.sh` with CRLF on 46 lines | 1 file | 🟡 MEDIUM |
| `scripts/npm-deploy.sh` with CRLF on all lines | 1 file | 🟡 MEDIUM |
| Empty `else` clause in `omegavps.sh:750` | 1 file | 🟡 MEDIUM |
| `curl \| bash` patterns in scripts | **6 instances** | 🟡 MEDIUM |
| Scripts without shebang | `set_env.sh` (3 lines) | 🟡 MEDIUM |

### Critical Scripts Missing `set -e`

| Script | Lines | Impact |
|--------|-------|--------|
| `fabric.sh` | 350 | Silent failure on any command error |
| `install-fabric-cell.sh` | 105 | Silent failure during installation |
| `micro-cell.sh` | 100 | Silent failure during cell setup |
| `deploy-vps.sh` | 234 | Silent failure during VPS deployment |
| `deploy-lightning-studio.sh` | 115 | Silent failure during Studio setup |
| `omegavps.sh` | 1245 | ✅ HAS set -e (but has syntax error: empty else) |

### ShellCheck Errors

| Error | File | Details |
|-------|------|---------|
| SC1017 (CRLF) | `install.sh` | 46 errors — literal carriage returns |
| SC1017 (CRLF) | `scripts/npm-deploy.sh` | All lines — Windows line endings |
| SC1048 (empty else) | `omegavps.sh:750` | `else` block is empty after `fi` |
| SC1072 (syntax) | `omegavps.sh:751` | Unexpected keyword/token |
| SC1073 (parse) | `omegavps.sh:750` | Couldn't parse the else clause |

### `curl | bash` Patterns (Medium Risk)

Instances in CONNECT-COMMANDS.md, install.sh, omegavps.sh — these pipe remote code directly into bash. Standard for this project's install flow but should be documented.

### Recommendation
1. Add `set -euo pipefail` to all 22 scripts without it
2. Fix CRLF in install.sh and scripts/npm-deploy.sh (`tr -d '\r'`)
3. Fix empty else clause in omegavps.sh:750 (remove empty else or add `true`)
4. Shebang + set -euo pipefail to set_env.sh

---

## 5. ARCHITECTURE (MONOLITH DECOMPOSITION) — Score 5/10 ❌

### The 3 Monoliths

| File | Lines | Functions | Types | Global Vars | Testability |
|------|-------|-----------|-------|-------------|-------------|
| `nexus/cmd/server/main.go` | **7,174** | 65 | ~30 types | 10 global vars | ❌ |
| `nexus/cmd/fabric/main.go` | **4,472** | 99 | 8 types | 2 global vars | ⚠️ Partial |
| `sentry/cmd/agent/main.go` | **2,827** | 60 | 3 types | 0 global vars | ⚠️ Partial |

### nexus/cmd/server/main.go (7174 lines) — WORST OFFENDER

**Key issues:**
- **10+ global variables** (`allowedOrigins`, `apiRateLimiter`, `authTokens`, `bandwidthShares`, `downloadShares`, `bwProxy`, `microCells`, `connectCodes`, `upgrader`) — impossible to test in isolation
- **30+ inline route handlers** with business logic directly inside `func(w, r)` closures — cannot unit test
- **Inline middleware** (`corsMiddleware`, `apiAuthMiddleware`, `apiRateLimitMiddleware`, `apiLogMiddleware`) defined as closures inside main
- **Data stores** (`downloadShareStore`, `bandwidthShareStore`) defined as structs inside main.go — should be separate packages
- **WebSocket hub** (`microHub`) with inline connection management
- **No separation of concerns** — HTTP routing, WebSocket handling, business logic, data persistence all in one file

**Decomposition recommendation:**
```
nexus/cmd/server/           (thin: flag parsing + server start)
nexus/internal/handlers/    (route registration + handler objects)
nexus/internal/middleware/  (cors, auth, rate-limit, logging)
nexus/internal/websocket/   (microHub, connectCodeHub)
nexus/internal/stores/      (downloadShareStore, bandwidthShareStore)
```

### sentry/cmd/agent/main.go (2827 lines) — BETTER BUT STILL A MONOLITH

**Key issues:**
- **Executor struct** (24 methods, ~1400 lines) with inline doExec, doReadFile, doWriteFile, doSelfUpdate, doDeployWatchdog, data channel logic — should be in `internal/executor/`
- **Agent struct** (22 methods, ~1300 lines) with WebSocket connect loop, stream handling, heartbeat, storage server, proxy — should be in `internal/agent/`
- **Duplicate implementations** — the new modular `internal/transport/dialer.go` and `internal/executor/manager.go` exist but `main.go` doesn't use them

**Decomposition recommendation:**
Already partially done (28 new modules exist), but main.go bypasses them all. The `cmd/fabric-agent/main.go` is the clean entry point — just not wired to production yet.

### nexus/cmd/fabric/main.go (4472 lines) — MODERATE

Has subcommand pattern but each handler function is 50-200 lines. The bandwidth proxy (`bandwidthProxy` struct, ~400 lines) is inline rather than in its own package.

---

## 6. SENTRY 28-MODULE INTEGRATION — Score 6/10 ⚠️

### Bootstrap Analysis

The `internal/bootstrap/bootstrap.go` file successfully imports and wires **25 of 35+** internal packages. However, **10 new modules are NOT integrated**:

| Module | Directory | Status | In Bootstrap? |
|--------|-----------|--------|---------------|
| CLI Framework | `cli/` | ⚠️ Implemented | ❌ Not imported |
| SDK Foundation | `sdk/` | ⚠️ Implemented | ❌ Not imported |
| Compatibility | `compat/` | ⚠️ Implemented | ❌ Not imported |
| Extension Framework | `ext/` | ⚠️ Implemented | ❌ Not imported |
| Feature Flag Engine | `fflag/` | ⚠️ Implemented | ❌ Not imported |
| REST API | `api/rest/` | ⚠️ Implemented | ❌ Not imported |
| WebSocket API | `api/ws/` | ⚠️ Implemented | ❌ Not imported |
| Config API | `api/config/` | ⚠️ Implemented | ❌ Not imported |
| IPC Framework | `rpc/ipc/` | ⚠️ Implemented | ❌ Not imported |
| Connection Manager | `transport/connmgr/` | ⚠️ Implemented | ❌ Not imported |

These 10 modules compile but are **dangling** — they exist as standalone implementations that external code could use, but the runtime's `Initialize()` and `Run()` never start them.

### Main.go Bypasses Bootstrap Completely

The production entry point `cmd/agent/main.go` does NOT call `bootstrap.Initialize()` or `bootstrap.Run()`. It has its own inline Executor struct (with doExec, doSelfUpdate, doDeployWatchdog, data channels) that duplicates what the modular system provides.

The new `cmd/fabric-agent/main.go` calls `bootstrap.Run()` but is not the production entry point.

### Finding: Two Systems Co-Exist Without Bridge

- **System A (production):** `cmd/agent/main.go` — 2828 lines, inline everything, works, tested (98s pass)
- **System B (modular):** `cmd/fabric-agent/main.go` + 28 modules + bootstrap.go — clean, testable, but unused in production

### Recommendation
1. Add a bridge: have `cmd/agent/main.go` optionally call `bootstrap.Initialize()` (gated by env var `FABRIC_MODULAR=1`)
2. OR start migrating the inline Executor methods to use the modular executor/transport/session packages
3. Wire the 10 dangling modules into bootstrap.go with appropriate lifecycle hooks

---

## 7. TEST COVERAGE GAP — Score 3/10 ❌

### Per-Module Coverage

| Module | Packages | With Tests | % | Gap |
|--------|----------|------------|---|-----|
| **nexus** | 114 | 102 | **89%** | 12 packages without tests (mostly cmd/) |
| **sentry** | 44 | 5 | **11%** | **39/44 packages have zero tests** |
| client | 1 | 1 | 100% | — |
| chaos/harness | 2 | 2 | 100% | — |
| protocol | 1 | 1 | 100% | — |
| scale_test | 1 | 0 | 0% | Test harness needs its own tests |

### Nexus Packages Without Tests
`cmd/proxy`, `cmd/server/config`, `cmd/server/server`, `cmd/studio-client`, `cmd/studio-recovery`, `cmd/studio-router`, `cmd/tunnel-client`, `cmd/tunnel-server`, `cmd/vps-relay`, `internal/kernelbridge`, `internal/autoscaler`, `internal/bot`

### Sentry — Massive Gap

**39 of 44 packages have NO test files.** Only 5 have tests:
- `cmd/agent` ✅ (98s test suite)
- `internal/config` ✅
- `internal/events` ✅
- `internal/identity` ⚠️ (pre-existing failure)
- `internal/lifecycle` ✅

**28 new modules with ZERO tests:** auth, authz, capability, certs, secrets, session, transport, rpc, command, executor, filesystem, terminal, workload, recovery, logging, metrics, plugin, env, health, api, bootstrap, cli, sdk, compat, ext, fflag, api/rest, api/ws, api/config, rpc/ipc, transport/connmgr

### Quality Note
The 2,326 test functions across nexus are well-structured — 170 table-driven tests, no smoke tests, 11 justified skips. The issue is coverage gaps, not test quality.

---

## 8. PYTHON HYGIENE — Score 5/10 ⚠️

| Issue | Count | Example Files |
|-------|-------|---------------|
| No main guard | 29 files | `assess.py`, `deploy_daemon.py`, `final_deploy.py`, ml-engine/ scripts |
| No docstrings | 15 files | `bench_real_vps_temp.py`, `wstest_final.py`, `tunnel_test_vps.py` |
| Bare except: | 6 instances | `torch_train_micro.py:125`, `upgrade_model.py:104`, `soak_test_vps.py` |
| Throwaway scripts in root | 6 files | `bench_real_vps_temp.py`, `test_ws_*.py`, `wstest_final.py`, `tunnel_test_vps.py` |
| Hardcoded /tmp paths | 1 file | `bench_ceiling.py` (test, acceptable) |

### Recommendation
1. Delete `bench_real_vps_temp.py`, `test_ws_*.py`, `wstest_final.py`, `tunnel_test_vps.py`
2. Add `if __name__ == "__main__":` guards to 29 scripts
3. Add module docstrings to 15 files
4. Fix 6 bare `except:` to `except Exception:`

---

## 9. OWASP TOP 10 / STRIDE THREAT MODEL — Score 6/10 ⚠️

### OWASP Top 10 (2021)

| ID | Category | Coverage | Severity |
|----|----------|----------|----------|
| A01 | Broken Access Control | ✅ RBAC in sentry, jwt middleware in nexus | 🟡 |
| A02 | Cryptographic Failures | ✅ TOTP, JWT, TLS. ❌ No mTLS | 🟡 |
| A03 | Injection | ❌ shell=True in executor allows command injection (whitelist mitigates) | 🔴 |
| A04 | Insecure Design | ⚠️ Data channels bypass authorization | 🟡 |
| A05 | Security Misconfiguration | ⚠️ Debug endpoints unprotected, CORS permissive | 🟡 |
| A06 | Vulnerable Components | 🔴 x/net v0.17.0 has 16 CVEs | 🔴 |
| A07 | Identity & Auth Failures | ✅ TOTP-only, rate-limited, JWT 15min | ✅ |
| A08 | Data Integrity Failures | ❌ No signed releases for self-update | 🟡 |
| A09 | Logging Failures | ❌ No audit logging in sentry at all | 🔴 |
| A10 | SSRF | ⚠️ Proxy/turbo-fetch could be abused | 🟡 |

### STRIDE Threat Model

| Threat | Coverage | Details |
|--------|----------|---------|
| **Spoofing** | ✅ | Ed25519 node identity, TOTP user auth, JWT API tokens |
| **Tampering** | ✅ | TLS for transport, HMAC for token integrity |
| **Repudiation** | ❌ | **No audit log** — 28 sentry modules have zero audit/event logging |
| **Info Disclosure** | ⚠️ | Debug stats endpoints, studio-router IPv6 bug (address leak) |
| **DoS** | ⚠️ | Rate limiters in nexus only. Sentry has no rate limiting |
| **Elevation of Privilege** | ⚠️ | Exec whitelist, but `shell=True` + whitelist bypass via crafted args |

### Critical Security Gaps

1. **No audit logging in sentry** — STRIDE: Repudiation. Every module should emit audit events
2. **shell=True in executor** — A03: Injection. Even with whitelist, `ls; rm -rf /` would pass
3. **x/net v0.17.0** — A06: Vulnerable Components. 16 CVEs
4. **No mTLS** — A02: Cryptographic Failures. Internal communication is not mutually authenticated

---

## 10. PRIORITIZED FIX RECOMMENDATIONS

### 🔴 Immediate (fix this week)

| # | Finding | Effort | Impact |
|---|---------|--------|--------|
| 1 | Upgrade `golang.org/x/net` in chaos/harness and client from v0.17.0 | 15 min | Fixes 16 CVEs |
| 2 | Add `set -euo pipefail` to 22 shell scripts | 30 min | Prevents silent failures |
| 3 | Rotate `.cloudflare_token` and Lightning keys on disk | 5 min | Credential safety |
| 4 | Fix empty else clause in omegavps.sh:750 | 2 min | Fixes shell syntax error |
| 5 | Fix CRLF in install.sh and scripts/npm-deploy.sh | 5 min | Fixes CI/CD compat |

### 🟡 High (fix this sprint)

| # | Finding | Effort | Impact |
|---|---------|--------|--------|
| 6 | Wire 10 dangling sentry modules into bootstrap.go | 2 hours | Completes modular architecture |
| 7 | Create bridge from cmd/agent/main.go to bootstrap.Initialize() | 4 hours | Unifies two systems |
| 8 | Add sentry exec audit logging | 2 hours | Fixes STRIDE Repudiation gap |
| 9 | Add rate limiting to sentry modules | 1 hour | Fixes DoS gap |
| 10 | Add test files for 39 sentry packages | 8 hours | Fixes 11% test coverage |
| 11 | Decompose nexus/cmd/server/main.go into packages | 8 hours | Fixes 7K-line monolith |

### 🔵 Medium (fix this month)

| # | Finding | Effort | Impact |
|---|---------|--------|--------|
| 12 | Add main guards to 29 Python scripts | 1 hour | Script hygiene |
| 13 | Delete 6 throwaway Python scripts | 5 min | Root directory cleanup |
| 14 | Fix shell=True in sentry executor to use execve | 2 hours | Security hardening |
| 15 | Add mTLS for internal sentry ↔ nexus communication | 4 hours | Cryptographic completeness |
| 16 | Add tests for 12 nexus packages without coverage | 4 hours | Test coverage |
| 17 | Upgrade golang.org/x/crypto to latest in all modules | 15 min | Supply chain hygiene |
| 18 | Add module docstrings to 3 nexus packages | 30 min | Code documentation |

---

## 11. SCORE SUMMARY

```
╔══════════════════════════════════════════════════╗
║               SWARM AUDIT FINAL SCORES          ║
╠══════════════════════════════════════════════════╣
║  Build Health:          10/10  ✅               ║
║  Supply Chain / CVEs:    5/10  ⚠️               ║
║  Secrets Archaeology:    7/10  ⚠️               ║
║  Shell Safety:           4/10  ❌               ║
║  Architecture:           5/10  ❌               ║
║  Sentry Integration:     6/10  ⚠️               ║
║  Test Coverage:          3/10  ❌               ║
║  Python Hygiene:         5/10  ⚠️               ║
║  OWASP / STRIDE:         6/10  ⚠️               ║
╠══════════════════════════════════════════════════╣
║  OVERALL:               5.7/10  ⚠️              ║
║  CRITICAL FINDINGS:     6                        ║
║  HIGH FINDINGS:         12                       ║
║  MEDIUM FINDINGS:        8                       ║
║  LOW FINDINGS:           2                       ║
╚══════════════════════════════════════════════════╝
```

### Comparison with Previous Audits

| Previous Audit | Score | Coverage | Date | Key Difference |
|---------------|-------|----------|------|----------------|
| AUDIT_REPORT.md | 7.0/10 | 6 Go modules only | 2026-07-16 | Missed sentry new modules, shell scripts, Python |
| NOVEL_AUDIT_REPORT.md | 7.4/10 | Nexus internal only | 2026-07-24 | Focused on Go code quality, not security/ops |
| **This Report** | **5.7/10** | **Full monorepo** | **2026-07-28** | Includes 28 new sentry modules, 107 shell scripts, 110 Python files, threat model |

The lower score vs previous audits is not a regression — it's a wider net. The Go core (nexus/internal) remains strong (~8.5/10). The gaps are in the periphery: shell scripts, Python hygiene, test coverage, and the sentry integration bridge.
