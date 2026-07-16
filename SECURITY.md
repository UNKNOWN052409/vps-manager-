# Security Architecture

> **File:** `SECURITY.md` — covers authentication, authorization, encryption, rate limiting, threat detection, quarantine, and reliability.
> **Scope:** All 6 modules across the Fabric/VPS Manager codebase.

---

## Table of Contents

1. [Authentication](#1-authentication)
2. [Authorization & Permissions](#2-authorization--permissions)
3. [TLS & Transport Security](#3-tls--transport-security)
4. [Rate Limiting & DoS Protection](#4-rate-limiting--dos-protection)
5. [Threat Detection & Quarantine](#5-threat-detection--quarantine)
6. [Bandwidth Merger Security Layer](#6-bandwidth-merger-security-layer)
7. [Gossip Protocol & Cluster Safety](#7-gossip-protocol--cluster-security)
8. [Self-Healing Reliability](#8-self-healing-reliability)
9. [Chunk-Level Integrity](#9-chunk-level-integrity)
10. [Secrets Management](#10-secrets-management)
11. [Threat Model Summary](#11-threat-model-summary)
12. [Recommendations](#12-recommendations)

---

## 1. Authentication

### Location
`nexus/internal/auth/auth.go`, `nexus/internal/auth/jwt.go`

### Design
- **TOTP-only** (RFC 6238) — no passwords, no external auth providers
- Compatible with Google Authenticator, Authy, any TOTP app
- Invite-token flow: admin generates invite → user visits `/invite/<token>` → sets up TOTP
- **JWT** for API auth: access tokens (15 min) + refresh tokens (7 days)
- Two signing modes: **HS256** (HMAC-SHA256, symmetric) and **RS256** (RSA-SHA256, asymmetric)

### Key Implementations

| Component | File | Description |
|-----------|------|-------------|
| `JWTManager` | `jwt.go` | Token generation, validation, refresh, revocation |
| `loginRateLimiter` | `auth.go` | Per-IP brute-force protection (5 attempts → exponential backoff) |
| `TokenRevocationList` | `jwt.go` | In-memory JTI-based revocation with cleanup |
| `getOrGenerateHMACSecret` | `jwt.go` | Load from env `JWT_HMAC_SECRET` or generate ephemeral |
| `getRS256KeyPair` | `jwt.go` | Load from env `JWT_RSA_PRIVATE_KEY` / `JWT_RSA_PUBLIC_KEY` |

### Auth Flow
```
User → /login → TOTP code → session cookie → /vnc
       → /api/* → Bearer JWT (access/refresh) → middleware validates
```

### Security Properties
- **No stored passwords** — single-factor TOTP only
- **Short-lived access tokens** (15 min) limit exposure window
- **Refresh token rotation** on each use
- **JTI-based revocation** supports immediate invalidation
- **Algorithm binding** in validation prevents algorithm confusion attacks

### Missing / Risks
- **No MFA orchestration** — only TOTP, no backup codes or recovery workflow in auth.go (backup codes exist in mfa.go but are commented-out / incomplete)
- **No session persistence across restarts** without env var
- **loginRateLimiter** is per-process only — resets on restart

---

## 2. Authorization & Permissions

### Location
`nexus/internal/auth/permissions.go`, `nexus/internal/auth/commandpolicy.go`

### Permission Model
```
Users (admin / member / guest)
  │
  ├── Device Permissions (per-device access rules)
  │     ├── screen.view
  │     ├── screen.control
  │     ├── exec
  │     ├── file.upload
  │     ├── file.download
  │     ├── tunnel.access
  │     └── app.install
  │
  └── Global Permissions (apply to all devices unless overridden)
```

### Built-in Templates
| Template | Permissions |
|----------|-------------|
| `full-control` | All 7 permissions |
| `view-only` | screen.view only |
| `operator` | screen.view + screen.control + exec |
| `developer` | exec + file.upload + file.download + app.install |
| `no-access` | All false (default for new devices) |

### Command Policy (commandpolicy.go)
- Whitelist-based command execution sandbox
- Per-user/device command allowlists
- Glob-style patterns for path restrictions

### Missing / Risks
- **No RBAC in middleware** — middleware checks `UserFor(bearer)` but doesn't enforce permission scopes on individual API endpoints
- **Permissions are in-memory** — no SQL persistence layer wired up despite imports

---

## 3. TLS & Transport Security

### Location
`protocol/tlsconfig.go`

### Implementation
```go
func TLSConfig(serverName string) *tls.Config {
    insecure := os.Getenv("FABRIC_TLS_INSECURE")
    if insecure == "" {
        insecure = os.Getenv("OMEGAVPS_TLS_INSECURE")  // legacy fallback
    }
    cfg := &tls.Config{InsecureSkipVerify: insecure == "1"}
    if serverName != "" {
        cfg.ServerName = serverName
    }
    return cfg
}
```

### Security Properties
- **Full certificate verification by default** (prod-safe)
- **Dev override**: `FABRIC_TLS_INSECURE=1` skips verification
- Dual env var name for backward compatibility (`OMEGAVPS_TLS_INSECURE`)

### Missing / Risks
- **No cipher suite enforcement** — leaves Go defaults, which may include weak ciphers
- **No TLS 1.3 minimum** — Go's `crypto/tls` defaults to TLS 1.2+, but no explicit `MinVersion` set
- **No client certificate authentication** (mTLS)
- **Env-var-based configuration only** — no config file or runtime-reloadable TLS

---

## 4. Rate Limiting & DoS Protection

### Location
`nexus/internal/auth/ratelimit.go`, `nexus/cmd/server/middleware/middleware.go`

### Implementations

| Layer | Algorithm | Key | Scope |
|-------|-----------|-----|-------|
| Login (`loginRateLimiter`) | Fixed window + exponential backoff | IP address | 5 failures → lockout |
| API (`GCRA`) | Generic Cell Rate Algorithm (token bucket) | Per-client key | Configurable rate/burst |
| HTTP middleware (`RateLimit`) | Delegates to `m.rateLimiter.Allow(ip)` | IP or X-Forwarded-For | All /api/* requests |
| Bandwidth merger security | Fixed limits: 100 req/s per IP, 500 req/s per user | Per-IP / Per-user | Connection establishment |

### GCRA Properties
- **O(1)** per `Allow()` call
- No background goroutines or GC
- Token bucket formulation (same algorithm as Cloudflare, AWS API Gateway)
- Burst support configurable independently of sustained rate

### Missing / Risks
- **No distributed rate limiting** — in-memory only, resets on restart
- **No per-endpoint granularity** — single global rate for all API
- **X-Forwarded-For trust** — trusts first value without validation (spoofable)

---

## 5. Threat Detection & Quarantine

### Location
`nexus/internal/security/quarantine.go` (466+ lines)

### Architecture
Zero-trust model:
```
suspicious node → threat scoring → quarantine isolation → file rollback → recovery
```

### Threat Levels
| Level | Value | Trigger |
|-------|-------|---------|
| None | 0 | Clean |
| Low | 1 | Unusual file changes |
| Medium | 2 | Unknown processes |
| High | 3 | Known malware signature |
| Critical | 4 | Actively spreading |

### Detection Methods
- **Statistical baselines** per node: bandwidth EWMA, heartbeat timing, handshake age, connection counts
- **MAD-based anomaly detection** to identify outliers
- **File integrity monitoring** with hash comparison
- **Rollback** of files from quarantined nodes

### Missing / Risks
- **Quarantine actions are mostly logged, not executed** — many paths are stubs/warnings
- **No automated recovery** from quarantine (currently requires manual intervention)
- **No persistence** of threat events across restarts

---

## 6. Bandwidth Merger Security Layer

### Location
`nexus/internal/bandwidth_merger/security/security.go` (958 lines)

### Architecture
```
Client → Authenticator → Session Manager → Security Context
           │                  │                  │
           ↓                  ↓                  ↓
    Token Auth          Session ID         Immutable Context
    Rate Limiting       Expiry              Capabilities
    Replay Protection   Resume Token        Trust Level
```

### Trust Levels
| Level | Description |
|-------|-------------|
| None | Unauthenticated |
| Low | Token-authenticated, low confidence |
| Medium | Authenticated, normal operation |
| High | Authenticated + known device profile |
| Critical | Admin/manual override |

### Capability Bitmap
Negotiated features via `CapabilityFlags` (uint64 bitmap):
- `CapCompression`, `CapMigration`, `CapResume`, `CapECN`
- Intersection of client + server capabilities → enabled features

### Key Security Properties
- **Nonce tracking** for replay protection
- **Session TTL** with automatic expiry (1 hour default)
- **Anti-amplification** via `MaxPendingHandshakes = 50`
- **Max concurrent sessions** per user = 10
- **Immutable Security Context** — created once, validated once, never modified

---

## 7. Gossip Protocol & Cluster Safety

### Location
`nexus/internal/gossip/gossip.go` (803 lines)

### Protocol
SWIM-style:
```
1. Each node maintains member list: Alive / Suspect / Dead
2. Every cycle (1s), ping random member
3. If ping fails → mark Suspect → gossip
4. Suspect timeout (5s) → Dead → gossip
5. Dead members removed after cleanup interval (30s)
```

### Security Properties
- **Incarnation numbers** prevent stale state propagation (anti-entropy)
- **Suspect → Dead timeout** provides eventual consistency
- **Gossip fanout** (default 3) limits propagation overhead

### Missing / Risks
- **No message authentication** between gossip peers (no HMAC/signing)
- **No encryption** of gossip wire traffic
- **No peer identity verification** — trusts node ID claims
- **Seed peers** are plain addresses in config, no authentication

---

## 8. Self-Healing Reliability

### Location
`nexus/internal/healing/engine.go`

### Architecture
```
Node health → Diagnose (rule-based expert system) → Repair → Monitor → Escalate
```

### Diagnosis Rules
| Condition | Root Cause | Suggested Action | Confidence |
|-----------|-----------|-----------------|------------|
| CPU > 95% | cpu_exhaustion | scale_up | 0.9 |
| RAM > 95% | memory_exhaustion | scale_up_or_migrate | 0.85 |
| Disk > 95% | disk_full | cleanup_or_attach_storage | 0.95 |
| LastSeen > 30s | node_unreachable | restart_or_reprovision | 0.8 |
| Degraded, no threshold | unknown_degradation | investigate_logs | 0.5 |

### Reviver Integration
- `healing.Engine` → `provider.AutoReviver` for actual power-cycling
- Exponential backoff: 30s base, 2x factor, 30m max, 20% jitter
- Backoff resets after 10 minutes of stability
- Per-attempt timeout: 15s per provider API call
- Circuit breaker via `ErrBackoff`

### Missing / Risks
- **`restart_or_reprovision` only revives** — no actual reprovisioning logic
- **`scale_up` and `cleanup_disk` are no-ops** (log only)
- **No escalation to human** after N failed revive attempts
- **No recovery orchestration** (drain → migrate → restart)

---

## 9. Chunk-Level Integrity

### Location
`nexus/internal/bandwidth_merger/reliability/reliability.go`

### Architecture
```
File → Chunk Manager → Manifest Manager → Resume Engine → Transport
```

### Chunk States
```
NEW → QUEUED → SENDING → SENT → VERIFIED → COMPLETED
                                                 → FAILED
```

### Integrity
- Every chunk individually verifiable via **SHA-256 hash**
- `Chunk.Verify(data) bool` — compares hash of received data against stored hash
- `ChunkManager` tracks state transitions, retries, and completion

### Resume Engine
- Manifests remain tiny (metadata only)
- Never restart if resume is possible
- Restart is always the last option

---

## 10. Secrets Management

### Current State

| Secret | Source | Storage | Risk |
|--------|--------|---------|------|
| JWT HMAC secret | Env `JWT_HMAC_SECRET` | In-memory hex-decoded from env var | Ephemeral if not set |
| JWT RSA keys | Env `JWT_RSA_PRIVATE_KEY` / `JWT_RSA_PUBLIC_KEY` | In-memory PEM-decoded | Ephemeral if not set |
| DigitalOcean token | Env `DIGITALOCEAN_TOKEN` | In-memory string | Plaintext env var |
| Linode token | Env `LINODE_TOKEN` | In-memory string | Plaintext env var |
| Vultr API key | Env `VULTR_API_KEY` | In-memory string | Plaintext env var |
| Bandwidth merger tokens | Runtime-generated | In-memory SecureStore | No persistence |

### Missing / Risks
- **No secrets vault** — all secrets come from environment variables
- **No secret rotation** mechanism
- **No encryption at rest** for any stored secret
- **Provider tokens in env vars** are visible to any process that can read `/proc/self/environ`

---

## 11. Threat Model Summary

### Assets
| Asset | Sensitivity | Protection |
|-------|-------------|------------|
| VPS credentials | Critical | Env vars only |
| JWT signing keys | Critical | In-memory, no disk |
| User sessions | High | JWT + TOTP |
| Node-to-node gossip | Medium | None (plaintext) |
| Client ↔ Server API | High | JWT + optional TLS |
| File transfer data | Medium | SHA-256 chunks |

### Attack Surface
| Vector | Severity | Mitigation |
|--------|----------|------------|
| JWT secret theft | Critical | Env var exposure |
| Gossip spoofing | Medium | None |
| Rate limit bypass | Low | IP tracking |
| Quarantine evasion | Medium | File hash only |
| Provider API token leak | Critical | Env var exposure |
| TLS downgrade | Medium | No MinVersion set |

### Trust Boundaries
```
[Internet] ──TLS──→ [Nexus server] ──JWT──→ [Internal API]
                       │
                       ├──gossip (plaintext)──→ [Peers]
                       ├──provider API (HTTPS)──→ [DO/Linode/Vultr]
                       └──sentry (WebSocket)──→ [Agent nodes]
```

---

## 12. Recommendations

### Immediate (P0)
1. **Set TLS `MinVersion: tls.VersionTLS13`** in `protocol/tlsconfig.go`
2. **Add explicit cipher suite order** — remove weak ciphers from default Go set
3. **Validate `X-Forwarded-For`** — add IP validation or strip external values

### Short-term (P1)
4. **Implement gossip message signing** (HMAC with shared cluster secret)
5. **Add secrets vault integration** (Hashicorp Vault or env-file with restricted permissions)
6. **Persist JWK key set** for rotation without downtime
7. **Add distributed rate limiting** (Redis-backed GCRA)

### Medium-term (P2)
8. **Complete quarantine auto-recovery** — automated node re-integration after threat clearance
9. **Implement mTLS** for gossip and sentry-agent connections
10. **Add audit logging** for all auth decisions, permission checks, and quarantine actions

### Architecture
11. **Migrate from env-var secrets to a sealed secrets file** with `0600` permissions
12. **Add rate-limit key normalization** (handle IPv4-mapped IPv6, proxy chains)
13. **Implement session persistence** across server restarts (SQLite-backed JWT revocation)
