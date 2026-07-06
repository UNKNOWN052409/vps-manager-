# Changelog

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

### 📡 New API Endpoints (30+)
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
