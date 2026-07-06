# Changelog

## v3.1.0 — Command Policies, Invite Slots & Signed Releases (2026-07-06)

### ⚡ Command Policy per Role + Per-Cell Allowlists
- **`internal/auth/commandpolicy.go`** — Role-based command allow/deny lists
  - 3 built-in templates: admin (any), member (restricted), guest (read-only)
  - Glob-style pattern matching: `python*`, `rm -rf *`, `docker ps`
  - Enforced in `/api/nodes/exec` with context-based user role resolution
- **Per-Cell allowlists** — Each Cell can have its own command restrictions
  - `block_all` mode, allow lists, deny lists — all per Cell
  - Two-layer enforcement: role policy + cell allowlist (both must pass)
- **API endpoints**: `POST/GET /api/policies/commands`, `/api/policies/commands/cell`,
  `/api/policies/commands/check` (dry-run)

### 🎟️ Invite Max-Use & Slot-Based Resource Limits
- **`internal/auth/invite_slots.go`** — Resource slot manager with per-type quotas
  - Resource types: `free` (20), `ssh_vps` (10), `vps_small` (10), `vps_large` (10), `notebook` (5)
  - Same-company detection: max 2 slots per company, unlimited across different providers
  - `DetectCompany()` maps providers (render, oracle, hetzner, etc.) to company keys
- **API endpoints**: `/api/invites/slots`, `/api/invites/slots/usage`, `/api/invites/create`, `/api/invites/redeem-slot`
- **DB migration**: `max_uses`, `use_count` columns added to `invites` table; `invite_usage` + `slot_limits` tables

### 🔒 Signed Release Binaries
- **`scripts/release.sh`** — Cross-platform release builder
  - Builds 9 binaries across linux/darwin/windows + amd64/arm64
  - Generates SHA256 checksums (individual + combined)
  - Optional GPG signing via `--sign` flag
  - Full `--publish` mode: build + sign + git tag + push
- **`.github/workflows/release.yml`** — Auto-release on tag push
  - Pre-flight: `go vet ./...` zero-warnings check
  - Builds, signs, creates GitHub Release with all artifacts
- **Version injection**: `Version` + `BuildTime` embedded via `-ldflags` in `cmd/fabric/main.go`
- **`fabric --version`** now shows build timestamp

### 📖 Documentation
- **README.md** — New sections: Command Policies, Invite Slots, Signed Release Binaries
- **STATUS.md** — All 4 features marked DONE; "Baki Hai" section converted to "Sab Ho Gaya"
- **PLAN.md** — Security "Next" items moved to "Done" with file references
- **Go doc** — `go doc ./internal/auth/` covers both `commandpolicy.go` and `invite_slots.go`

---

## v3.0.0 — Zero-Touch + Federated + CLI (2026-07-06)

### 🚀 New: 6 More Packages — All 36 Concepts Complete

| Package | Concept | Description |
|---------|---------|-------------|
| `internal/federated/` | Federated Runtime Intelligence | Peer clusters exchange learning models via FedAvg |
| `internal/blueprint/` | Blueprint Registry | YAML-based reusable workflow definitions |
| `internal/output/` | Output Collector | Capture stdout/stderr/files with retention |
| `internal/ztp/` | Zero-Touch Operations | Self-healing, self-scaling, self-securing loop |
| `internal/traceui/` | Trace UI | Embedded HTML web UI + API for execution traces |
| `cmd/fabric/` | `fabric` CLI | `run`, `blueprint`, `intent`, `trace`, `ls` commands |

### ✨ New Features

- **`fabric run <cmd> --budget X --deadline Y`** — Intent-based CLI
- **`fabric blueprint create/list/get/delete`** — Blueprint management
- **`fabric trace list/get/ui`** — Full execution transparency
- **Zero-Touch auto-remediation** — Restart, migrate, quarantine, cleanup, backup
- **Federated learning** — Peer clusters exchange scheduling weights via FedAvg
- **Autonomous health loop** — ZTP evaluates 6 health dimensions every 30s
- **Trace UI** — Browse at `http://core:9191/trace/`
- **27 new API endpoints** — See STATUS.md for full list

---

## v2.0.0 — Fabric by Fancide Runtime (2026-07-06)

### 🚀 New: 20 Advanced Runtime Packages

| Package | Description |
|---------|-------------|
| `internal/capability/` | Capability Graph — semantic workload-to-node matching |
| `internal/kgraph/` | Global Resource Knowledge Graph — relationships, locality, history |
| `internal/dkm/` | Distributed Memory Fabric — L1-L4 hierarchical caching |
| `internal/intent/` | Intent Engine — users specify outcomes, runtime decides execution |
| `internal/execgraph/` | DAG Execution Graph — checkpointing, replay, speculative execution |
| `internal/capsule/` | Execution Capsules — portable deployable units |
| `internal/hypervisor/` | Cross-Provider Hypervisor — VPS, local, extensible providers |
| `internal/optimizer/` | Economic Optimizer — latency, cost, reliability, energy trade-offs |
| `internal/autoscaler/` | Predictive Autoscaling — regression-based load forecasting |
| `internal/predictor/` | Failure & Latency Prediction — anomaly detection, EWMA smoothing |
| `internal/policy/` | Policy Intelligence Engine — business rules → runtime decisions |
| `internal/secegn/` | Autonomous Security Engine — trust scoring, anomaly baselines |
| `internal/healing/` | Self-Healing Engine — root cause diagnosis, autonomous repair |
| `internal/multiagent/` | Multi-Agent Runtime — 5 agents under coordinator |
| `internal/hybridstate/` | CRDT + Raft Hybrid State — GCounter, PNCounter, ORSet |
| `internal/netfabric/` | Adaptive Network Fabric — Dijkstra routing, path quality |
| `internal/digitaltwin/` | Digital Twin Cluster — simulate before applying changes |
| `internal/objectfabric/` | Distributed Object Fabric — replication, erasure coding |
| `internal/market/` | Execution Marketplace — listings, bids, deals, spot pricing |
| `internal/learnsched/` | Continuous Learning Scheduler — online weight adjustment |

### 🧹 Repository Cleanup

Removed all stale artifacts to keep the repo lean:

| Removed | Details |
|---------|---------|
| `.exe` binaries | `omegavps.exe`, `server.exe`, `agent.exe`, `client.exe`, `watchdog.exe`, `scale_test.exe` |
| Linux binaries | `nexus/sentry-agent-linux`, `sentry-agent-linux`, `omegavps-linux`, `scale_sim` |
| Old databases | `audit_nexus-9090.*`, `auth_nexus-9090.*`, `fleet_nexus-9090.*`, `workloads_nexus-9090.*` |
| Stale data dir | `data_nexus-9199/` (auto-generated TLS certs + keys) |
| Test scripts | `test_graceful.sh`, `test_loop.sh`, `test_robustness.sh`, `watchdog-linux-build.sh` |
| Windows artifact | `nul` (accidental file) |
| Agent state | `.omc/` (private per-machine cache) |
| `.gitignore` | Consolidated with broader binary/DB/TLS patterns |

### ✅ Build Status
- `go build ./cmd/server/` → Clean
- `go vet ./...` → Zero warnings (all packages)
- `NEXUS_MEMORY_ONLY=true` → Stateless mode supported

### 📡 New API Endpoints (50+)

**Advanced Runtime (v2.0.0):**
```
/api/capabilities/nodes      /api/capabilities/find
/api/kgraph/stats            /api/kgraph/nodes
/api/memory/stats            /api/intents
/api/intents/                /api/execgraph
/api/capsules                /api/hypervisor/instances
/api/hypervisor/providers    /api/optimizer/objectives
/api/autoscaler/status       /api/autoscaler/decisions
/api/predictor/failures      /api/policies
/api/security/trust          /api/healing/health
/api/healing/repairs         /api/agents/proposals
/api/agents/history          /api/state
/api/network/paths           /api/network/stats
/api/twin/stats              /api/objects
/api/objects/stats           /api/market/spot
/api/market/listings         /api/market/deals
/api/learnsched/weights      /api/learnsched/stats
```

**New (v3.0.0):**
```
/api/blueprints              /api/blueprints/{id}
/api/blueprints/{id}/execute
/api/federated/exchange      /api/federated/peers
/api/federated/stats
/api/outputs                 /api/outputs/{id}
/api/outputs/stats
/api/ztp/status              /api/ztp/health
/api/ztp/events              /api/ztp/policies
/api/trace                   /api/trace/stats
/trace/                      (embedded web UI)
```

---

## v1.0.0 — Initial Omega VPS (Previous)

- Multi-user permission system with device-level granularity
- 6 tunnel providers (Cloudflare, ngrok, Serveo, Nginx, Tailscale, Direct)
- VNC proxy with view-only and full-control modes
- Event sourcing audit logger
- SWIM gossip protocol for peer-to-peer node discovery
- Multi-dimensional scheduler scorer (CPU, RAM, disk, latency, etc.)
- Deca Engine system (10 connection methods)
- Raft consensus with fallback to legacy isPrimary mode
- Workload manager with SQLite persistence
- Lifecycle manager for pre-emptive VPS restart
- Controller system (reconciler, autoscaler, rollout)
- Telegram bot integration
- Prometheus metrics exporter
- Chaos testing harness with graceful degradation mode
