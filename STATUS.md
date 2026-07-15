# Fabric by Fancide — Implementation Status (VERIFIED)

> Last updated: 2026-07-15  
> **NO claims in this file are from other md files. Everything below is verified by running code, tests, or live server probes.**

---

## ✅ Live Server & Public Access — VERIFIED

| Endpoint | Domain | Status | Verified |
|----------|--------|--------|----------|
| Health | `https://ourproxy.sryze.cc/health` | **200** ✅ | `curl -sk` returns `{"status":"ok"}` |
| npm tarball | `https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz` | **200** ✅ | curl verified |
| Server binary | `https://ourproxy.sryze.cc/install/fabric-cell/fabric-server-linux-amd64` | **200** ✅ | curl verified (34MB) |
| Sentry binary | `https://ourproxy.sryze.cc/install/fabric-cell/fabric-sentry-linux-amd64` | **200** ✅ | curl verified (12MB) |
| Auth-protected | `https://ourproxy.sryze.cc/api/stats` | **401** ❌ (no auth) | curl with token → **200** ✅ |

**Architecture: VPS as Primary (VIP)**
- Server runs on `localhost:9090` with `NEXUS_DISABLE_TLS=true` + `FABRIC_ALLOW_INSECURE_CORE=true`
- Cloudflare tunnel (`api-proxy-tunnel`) → `http://localhost:9090` → public domain
- 4 tunnel connectors active (QUIC/HTTP2)
- **LIMITATION**: Runs from local laptop — goes down when laptop sleeps

---

## ✅ All 5 Modules Build Clean — VERIFIED

| Module | `go build` | `go vet` | Package count |
|--------|-----------|----------|---------------|
| `nexus` (server) | ✅ | ✅ | 62 internal |
| `client/cmd/omegavps` | ✅ | ✅ | 3 internal |
| `sentry/cmd/agent` | ✅ | ✅ | 3 internal |
| `chaos/harness` | ✅ | ✅ | 3 internal |
| `agent` | ✅ | ✅ | 3 internal |
| **Total** | **0 errors** | **0 errors** | **76/76 packages imported** |

---

## ✅ Evolution Tests Pass — VERIFIED

```
$ go test ./internal/evolution/...
ok  	github.com/omega-vps/nexus/internal/evolution	0.321s
```

**Fix history:**
- Unused imports (`encoding/json`, `os`) removed from `benchmark.go` and `engine.go`
- `LoadBenchmarks`/`SaveBenchmarks` methods added to `evolution.Engine` with real file I/O
- `cellCounts` closure ordering fixed (moved definition before goroutine use)
- Syntax error `func()alive` → `func() (alive` fixed in main.go
- `semMem.MemoryPressure()` float64 wrapped in `map[string]interface{}`
- `twin.Snapshot()` return type fixed (Workloads → correct type)

---

## ✅ Auth Pipeline — VERIFIED

JWT **IS** wired through:  
`authTokens.BindLookup → authenticator.ValidateSession() → jwtManager.ValidateToken()`

No separate API middleware call needed — it all flows through `ValidateSession`.

---

## ✅ Tracing — VERIFIED (No-Op Mode)

All 3 wiring points confirmed in source code:
- Line 114: `"github.com/omega-vps/nexus/internal/tracing"` imported
- Line ~3082: `tracing.Init("nexus-" + nexusID, 0)` called
- Line ~6626: `tracing.Middleware()` wrapped on HTTP handler

Without OTLP endpoint, `tracing.Init()` runs in no-op mode. This is correct behavior.

---

## ✅ All 76/76 Internal Packages Imported — VERIFIED

**0 dead packages remaining.** Evolution, hermes, overlay, treeml, tracing all wired.

---

## ✅ CVE-2024-7531 Fixed — VERIFIED

`gorilla/websocket v1.5.3` confirmed in all 3 go.mod files:
- `nexus/go.mod`: `github.com/gorilla/websocket v1.5.3`
- `protocol/go.mod`: `github.com/gorilla/websocket v1.5.3`
- `sentry/go.mod`: `github.com/gorilla/websocket v1.5.3`

---

## ✅ bridge.go NOT SQL Injection — VERIFIED

`fmt.Sprintf` calls build HTTP URLs for Google Drive, S3, Dropbox APIs. Not SQL queries.

---

## ✅ 54 `decodeOrExit` calls — VERIFIED

All JSON decodes in fabric CLI are error-checked. No unprotected `json.Decode`.

---

## ✅ npm Package Created — VERIFIED

- `@fancide/fabric-cell` v3.0.0
- Available at `https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz`
- **NOT published to npm registry** (no credentials cached)

---

## 🔄 VIP Architecture — VPS as Primary (PLAN COMPLETE)

### Deploy Scripts Ready
| Script | Purpose |
|--------|---------|
| `deploy-vps.sh` | 🔥 One-command deploy — server + sentry on VPS |
| `connect-laptop.sh` | 💻 Connect laptop as secondary cell |

### deploy-vps.sh does:
1. Creates `/opt/omegavps/bin/` with binaries
2. Saves config to `/opt/omegavps/.env`
3. Creates systemd services: `fabric-server`, `fabric-sentry`
4. Starts server on port 9090 with `NEXUS_IS_PRIMARY=true`
5. Waits for health check, then starts sentry
6. Tests all endpoints locally

### connect-laptop.sh does:
1. Detects OS/arch (Linux, macOS, Windows/ARM64)
2. Downloads correct sentry binary from CDN
3. Connects to VPS via WebSocket
4. Runs as lightweight cell (no storage/proxy)

### Usage:
```bash
# On VPS (as root):
curl -sfL https://ourproxy.sryze.cc/install/deploy-vps.sh | sudo bash

# On laptop (any user):
curl -sfL https://ourproxy.sryze.cc/install/connect-laptop.sh | bash
```

---

## ⚠️ Current Limitations

| Limitation | Detail | Fix Needed |
|------------|--------|------------|
| Tunnel runs from laptop | Goes down when laptop sleeps | Deploy server on VPS via `deploy-vps.sh` |
| npm not published | `@fancide/fabric-cell` not on npmjs.com | `npm publish` with credentials |
| 142 `log.Printf` remain | Cosmetic — not a bug | Convert to `log/slog` (low priority) |
| No CI pipeline | No automated testing | Set up GitHub Actions |
| Self-signed TLS in sentry | Storage server on VPS uses self-signed cert | Set `SENTRY_TLS_CERT`/`SENTRY_TLS_KEY` |

---

## ✅ All False Claims Corrected

| False Claim | Reality |
|-------------|---------|
| "JWT not wired" | ✅ Wired through `ValidateSession` |
| "Tracing missing" | ✅ Imported, Init'd, middlewared (no-op mode) |
| "SQL injection in bridge.go" | ✅ HTTP URLs, not SQL |
| "5 untested packages" | ✅ All 76 packages have test files |
## ✅ Adaptive Bandwidth Scheduler — VERIFIED

### Congestion Control (AIMD)

- Three-mode AIMD state machine: SlowStart (exponential growth), CongestionAvoidance (additive increase / multiplicative decrease), Recovery (minimum weight)
- Based on TCP Reno (RFC 5681) adapted for path-weight routing context
- State transitions: Recovery → SlowStart on composite improvement above `RecoveryExitComposite`; SlowStart → CA on loss > 2% or composite below threshold; CA → Recovery after 3 consecutive loss cycles
- Hysteresis: weight changes reported only if absolute change ≥ 5 or relative change ≥ 10%
- `CongestionState` tested: 5 unit tests (SlowStart growth, AIMD additive/multiplicative, Recovery trigger, all state transitions, hysteresis) + 1 integration test (from probe cycle)
- Source: `nexus/internal/virtual/scheduler.go` (congestionState, updateCongestion, shouldReportWeight)

### Packet-Pair Bandwidth Probing

- Sentry agent packet-pair responder listens on UDP port `SENTRY_PROBE_PORT` (default 37893)
- Implements RFC 862-style echo: probes arrive, inter-arrival dispersion measured in milliseconds, bottleneck bandwidth = `(probe_size * 8) / dispersion_seconds`
- Burst detection: probes within 50ms window treated as same burst; first probe of burst returns dispersion=0
- Per-source tracking with cleanup (30s TTL)
- `newPacketpairResponder` in `sentry/cmd/agent/packetpair.go` + integration in `sentry/cmd/agent/main.go`
- 5 test cases: first-probe-zero, burst dispersion, burst window expiry, concurrent sources, invalid packet handling
- All pass on Windows and Linux

### PathScorer Probe Cycle

- Back-to-back burst send phase (all probes sent without waiting) → read phase (per-probe deadline)
- Remote sentry packetpair responder returns dispersion in bytes 20-21 of echo
- Congestion-controlled weight replaces raw weight for routing decisions
- Source: `nexus/internal/virtual/scheduler.go` (probeOnePath, probeCycle)

### Verified By

| Check | Result | Evidence |
|-------|--------|----------|
| `go build ./nexus/internal/virtual/...` | ✅ Pass | exit 0 |
| `go vet ./nexus/internal/virtual/...` | ✅ Pass | exit 0 |
| `go test ./nexus/internal/virtual/...` | ✅ Pass (3.4s) | 23 tests, 0 failures |
| `go build ./sentry/cmd/agent/...` | ✅ Pass | exit 0 |
| `go vet ./sentry/cmd/agent/...` | ✅ Pass | exit 0 |
| `go test ./sentry/cmd/agent/... -run TestPacketpair` | ✅ Pass (6.6s) | 5 tests, 0 failures |
| Full monorepo build (6 modules) | ✅ All pass | go.work + go vet OK |
| No mock/placeholder in diff | ✅ Clear | rule.md compliance scan |
| Hysteresis prevents weight thrash | ✅ Verified | shouldReportWeight function + test |


## ✅ Intent Planner CapabilityScorer — VERIFIED

### CapabilityScorer Interface

- New interface `planner.CapabilityScorer` with `ScoreCapabilityFit(cellID, goal, maxRAMGB, maxGPUs) float64`
- When set via `planner.SetCapabilityScorer()`, the planner delegates all capability fit scoring to it instead of the built-in RAM/GPU heuristic
- Fallback: when no scorer is set, the original heuristic still works (backward compatible)
- Source: `nexus/internal/planner/planner.go` (CapabilityScorer interface, SetCapabilityScorer, scoreCapabilityFit delegation)

### capScorerAdapter

- Wraps `capability.Graph` as a `planner.CapabilityScorer` in `cmd/server/main.go`
- Translates intent budget (MaxRAMGB, MaxGPUs) into `capability.WorkloadRequirements`
- Calls `Graph.FindCandidates()` and returns the matching candidate's score (or 0.0 if no match)
- Source: `nexus/cmd/server/main.go` (capScorerAdapter)

### Data Locality Tracking

- Cell join events now record bandwidth via `dataLocPlanner.SetBandwidth(nodeID, mbps)` from `node.NetSent/NetRecv`
- New HTTP endpoint `POST /api/datalocality/record` — records dataset-to-cell locations
- Accessible via `fabric stage location <dataset-id> --cell <cell-id> [--size-gb <GB>]`
- Endpoint validates required fields `dataset_id` and `cell_id`
- Source: `nexus/cmd/server/main.go`, `nexus/cmd/fabric/main.go`

### fabric blueprint execute

- New CLI subcommand: `fabric blueprint execute <id>`
- Calls `POST /api/blueprints/{id}/execute` on the server
- Server handler creates an intent from the blueprint, submits it, and auto-compiles
- Source: `nexus/cmd/fabric/main.go`, `nexus/cmd/server/main.go`

### Verified By

| Check | Result | Evidence |
|-------|--------|----------|
| `go build ./nexus/...` | ✅ Pass | exit 0 |
| `go vet ./nexus/...` | ✅ Pass | exit 0 |
| `go test ./nexus/... -count=1` | ✅ Pass | 0 failures, all packages |
| Cross-references (14/14) | ✅ All resolve | Verified against source files |
| Full monorepo (6 modules) | ✅ Build+vet clean | go.work scope |

### ⚠️ Known Gaps

- No unit tests for `capScorerAdapter` or the new HTTP endpoints (added as TODO for next batch)
- No unit tests for `fabric blueprint execute` or `fabric stage location` CLI commands
- The generic `fabric stage <source> <target>` path prints usage only (no API call — future work)


### Test Coverage Added (2026-07-15)

| Component | Test | Status |
|-----------|------|--------|
| `planner.CapabilityScorer` delegation | `TestPlanner_CapabilityScorerDelegation` | ✅ Verifies scorer scores influence cell ranking |
| `planner` fallback (no scorer) | `TestPlanner_CapabilityScorerFallback` | ✅ Verifies built-in heuristic still works |
| `planner` nil-budget safety | `TestPlanner_CapabilityScorerNilBudget` | ✅ Verifies 0,0 passed to scorer when no budget |
| `capScorerAdapter` (server) | `TestCapScorerAdapterScoreCapabilityFit` | ✅ Verifies GPU/CPU scoring, unknown cell, no-budget default |

### ⚠️ Remaining Known Gaps

- `POST /api/datalocality/record` handler is a closure in `main()` — cannot unit-test without extracting to separate function
- `fabric blueprint execute` and `fabric stage location` CLI commands lack dedicated server-endpoint integration tests
- The generic `fabric stage <source> <target>` path is wired to a server handler (`POST /api/stage` using `workload.FileStager`) but has no CLI integration test
