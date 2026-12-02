# Code Reuse Analysis

Survey of shared packages, import dependency chains, duplicated code, and recommended reuse practices across all 6 modules.

---

## 1. Module Dependency Graph

```
            ┌──────────┐
            │ protocol │◄──── shared message types, validation, TLS config
            └────┬─────┘
         ┌───────┼───────────┐
         ▼       ▼           ▼
     ┌──────┐ ┌──────┐ ┌──────────┐
     │nexus │ │sentry│ │chaos/    │
     │(core)│ │(cell)│ │harness   │
     └──┬───┘ └──────┘ └──────────┘
        │                          ┌───────────┐
        └──────────────────────────► scale_test│
                                   └───────────┘
     ┌────────┐
     │ client │◄──── standalone CLI, imports protocol
     └────────┘
```

### Import Counts (cross-module)

| Imported Package | Import Count | Imported By |
|-----------------|-------------|-------------|
| `github.com/omega-vps/protocol` | **37** | nexus (18 pkg), sentry (2), chaos/harness (1), client (1), scale_test |
| `github.com/omega-vps/nexus/internal/fleet` | **27** | nexus internal packages |
| `github.com/omega-vps/nexus/internal/deca` | **14** | nexus internal packages |
| `github.com/omega-vps/nexus/internal/optimizer` | **11** | nexus internal packages |

**Key observation:** `protocol` is the **only true shared module** — every other module imports it. No module outside `nexus/` imports any `nexus/internal/...` package. This is a healthy separation boundary.

---

## 2. The Shared Module: `protocol/`

The `protocol/` module (3 source files) is the single shared library:

| File | Contents | Used By |
|------|----------|---------|
| `message.go` | `Envelope`, `Heartbeat`, `Command`, `CommandResult`, `VPSLifespan`, `StateEvent`, `StreamFrame`, `DataChannelOffer`, `WorkloadSpec` — all with `RoundTrip` serialization tests | Every module |
| `tlsconfig.go` | `TLSConfig()` — secure TLS configuration with `InsecureSkipVerify` opt-in | nexus, sentry, client |
| `validation.go` | `ValidateWorkloadID()`, `ValidateCommand()`, `ValidateActionCap()` | nexus, sentry |

**20 packages** across 5 modules import `protocol`:
- `nexus/cmd/fabric`, `nexus/cmd/server`, `nexus/cmd/server/server`
- `nexus/internal/adapter` (all 10 adapters)
- `nexus/internal/controller`, `nexus/internal/executor`, `nexus/internal/fleet`
- `nexus/internal/lifecycle`, `nexus/internal/mount`, `nexus/internal/objectfabric`
- `nexus/internal/overlay`, `nexus/internal/reverse`, `nexus/internal/security`
- `nexus/internal/storage`, `nexus/internal/turbo`, `nexus/internal/workload`
- `nexus/internal/bot`
- `sentry/cmd/agent`, `sentry/cmd/client`
- `chaos/harness/harness`
- `client/cmd/omegavps`
- `scale_test/`

---

## 3. Most Shared Internal Packages (Nexus)

Top packages by internal import count within `nexus/`:

| Package | Imports | Key Exports |
|---------|---------|-------------|
| `internal/fleet` | **27** | `Manager`, `Node`, `CellProfile`, health tracking, circuit breaker |
| `internal/deca` | **14** | `Engine` interface, all 10 engine types, `SlotManager`, `Pool`, `Credentials` |
| `internal/optimizer` | **11** | `Predictor`, cost optimization, pricing models |
| `internal/workload` | 4 | `Manager`, workload lifecycle |
| `internal/provider` | 4 | `AutoReviver`, `Reviver`/`Creator` interfaces |
| `internal/controller` | 4 | Reconciliation, auto-scaling |
| `internal/audit` | 4 | `Logger`, audit event types |
| `internal/auth` | 3 | `Authenticator`, JWT, TOTP, session management |
| `internal/lifecycle` | 3 | `Manager`, node lifecycle, TTL pre-drain |
| `internal/intent` | 3 | Intent execution, budget/deadline |
| `internal/dashboard` | 3 | REST API handlers, DecaHandler |
| `internal/bond` | 3 | Bandwidth bonding, peer management |

---

## 4. Duplicated Code

### 4a. `envOrDefault()` — 2 copies

| File | Location |
|------|----------|
| `nexus/internal/provider/provider.go:222` | Original definition |
| `nexus/internal/tracing/tracing.go:224` | Identical reimplementation |

```go
func envOrDefault(key, def string) string {
    if v := os.Getenv(key); v != "" {
        return v
    }
    return def
}
```

**Recommendation:** Extract to a shared utility package like `nexus/internal/util/` or re-export from provider.

### 4b. `validWorkloadID` regex — 2+ definitions

| File | Pattern |
|------|---------|
| `protocol/validation.go:45` | `^[a-zA-Z0-9][a-zA-Z0-9_-]*$` |
| `sentry/cmd/agent/main.go:121` | `^[a-zA-Z0-9_\-\.]+$` (different — allows dots and leading special chars) |

**Risk:** Inconsistent validation. The sentry pattern is more permissive (allows `.` and `_` at start). A workload ID valid in sentry may be rejected by protocol validation.

**Recommendation:** Use only `protocol.ValidateWorkloadID()` everywhere. Remove sentry's local copy.

### 4c. `regexp.MustCompile` — 7 sites across 5 files

| File | Pattern |
|------|---------|
| `nexus/internal/validate/validate.go` | Email regex, hex color regex |
| `protocol/validation.go` | Workload ID regex |
| `sentry/cmd/agent/main.go` | Workload ID regex (2x), safe directory regex |
| `vault/audit/scanner_v2.go` | Test variable pattern |

Not technically duplication since each regex is unique, but the pattern of defining regexp at package level via `MustCompile` is consistent.

---

## 5. Third-Party Dependency Reuse

| Dependency | Used By | Version |
|-----------|---------|---------|
| `gorilla/websocket` | client, nexus, sentry, chaos/harness | v1.5.3 |
| `golang.org/x/net` | client, sentry, chaos/harness | v0.17.0 (indirect) |
| `google/uuid` | nexus | (in go.sum) |
| `mattn/go-sqlite3` | nexus | (in go.sum) |
| `golang-jwt/jwt/v5` | nexus | (in go.sum) |
| `x/crypto` | nexus | (in go.sum) |
| `x/term` | nexus | (in go.sum) |
| `pion/webrtc/v3` | nexus | (in go.sum) |
| `prometheus/client_golang` | nexus | (in go.sum) |

**Key observation:** `gorilla/websocket` is the only dependency shared across modules. All other heavy dependencies (sqlite3, JWT, WebRTC, Prometheus) are nexus-only.

---

## 6. Module Independence

| Module | imports protocol? | imports nexus? | imports sentry? | imports client? |
|--------|-----------------|----------------|-----------------|-----------------|
| **nexus** | ✅ (18 packages) | — | ❌ | ❌ |
| **sentry** | ✅ (2 packages) | ❌ | — | ❌ |
| **client** | ✅ (1 package) | ❌ | ❌ | — |
| **chaos/harness** | ✅ (1 package) | ❌ | ❌ | ❌ |
| **scale_test** | ✅ | ❌ | ❌ | ❌ |
| **protocol** | — | ❌ | ❌ | ❌ |

**All modules are fully independent** — no circular dependencies. Each only depends on the shared `protocol` module. This is a clean architecture.

---

## 7. Recommendations

| Priority | Action | Effort | Benefit |
|----------|--------|--------|---------|
| P1 | Remove duplicate `validWorkloadID` in sentry; use `protocol.ValidateWorkloadID()` instead | 15 min | Fixes inconsistent validation |
| P2 | Extract `envOrDefault` to shared utility package | 5 min | Eliminates duplication |
| P2 | Add `nexus/internal/util/` package for shared helpers (envOrDefault, common regexes) | 30 min | DRY for utility code |
| P3 | Audit 7 `regexp.MustCompile` sites for potential panics (all are safe at init time) | 15 min | Risk reduction |
| P3 | Move validation logic from `sentry/cmd/agent/main.go` inline regex to `protocol` package | 30 min | Centralizes validation |

---

*Generated from import graph analysis, grep for duplicated patterns, and module dependency inspection.*
