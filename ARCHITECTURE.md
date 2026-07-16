# Fabric by Fancide — Architecture

> **Fabric** is a Universal Compute Operating System that transforms globally distributed resources into a single intelligent execution environment.

## System Overview

Fabric consists of a **Cognitive Fabric Kernel** and **5 autonomous engines**, each owning a domain of responsibility. All engines communicate through the kernel — no engine talks directly to another.

```
                 ┌─────────────────────────────────┐
                 │     Cognitive Fabric Kernel      │
                 │  global state / event bus /      │
                 │  policy arbitration / lifecycle  │
                 └──────┬──────────┬──────────┬─────┘
                        │          │          │
              ┌─────────┘  ┌───────┴───────┐  └─────────┐
              ▼            ▼               ▼            ▼
     Execution      Adaptive        Distributed     Knowledge
     Cognition      Transport       Memory          Fabric
     Engine         Engine          Engine          Engine
              └─────────┐            ┌──────────────┘
                        ▼            ▼
                    Evolution Engine
                 (continuously optimizes
                  all other engines)
```

## Go Module Workspace

The monorepo uses Go workspaces via `go.work`:

```
go.work (go 1.26.3)
├── nexus/          — Core server (62 internal packages)
├── client/         — CLI tool (omegavps)
├── sentry/         — Cell agent (runs on each compute node)
├── protocol/       — Shared wire types (JSON + binary envelopes)
├── chaos/harness/  — Chaos testing framework
└── scale_test/     — Scale/load testing
```

## Package Map

### nexus/ — Core Server (~80 packages)

```
nexus/
├── cmd/
│   ├── server/        — HTTP/WS server main + handlers
│   └── fabric/        — CLI tool binary (fabric commands)
└── internal/
    ├── adapter/       — Runtime adapters (10 types: ssh, wsagent, docker, etc.)
    ├── auth/          — JWT, command policy, invites, roles
    ├── cognitive/     — Scheduler (cost/time/cache scoring)
    ├── planner/       — Intent planner (constraint-based)
    ├── evolution/     — Self-optimization engine (LOOP 9)
    ├── executioncognition/ — Execution graph compiler + planner
    ├── fleet/         — Node management, rate limiting, conn registry
    ├── lb/            — Load balancer with 3-layer DDoS protection
    ├── workload/      — Workload manager (deploy, lifecycle)
    ├── capability/    — Capability graph (normalized Cell resources)
    ├── rfc/           — RFC Wire Spec (frame format, TLV, FSM)
    ├── health/        — Health score engine
    ├── mpool/         — Memory pool (buffer reuse)
    ├── platform/      — Platform abstraction layer
    ├── math/          — Formal math model functions
    ├── virtual/       — Virtual network scheduler + packetpair probing
    ├── wireguard/     — WireGuard bonding
    ├── tunnel/        — Tunnel management
    ├── security/      — Anti-amplification guard, connection security
    ├── semanticmemory/ — Distributed memory engine
    ├── digitaltwin/   — Digital twin simulation
    ├── predictor/     — EWMA-based forecasting
    ├── inference/     — Offline rule engine (TreeML)
    ├── gossip/        — Node state gossip protocol
    ├── healing/       — Self-healing auto-assignment
    ├── deca/          — Deca engine wrappers (SSH, Render, Colab, etc.)
    ├── events/        — Event bus + publish/subscribe
    ├── tracing/       — Distributed tracing (OTLP, no-op default)
    ├── lifecycle/     — Node/workload lifecycle management
    ├── netfabric/     — Network fabric abstraction
    ├── objectfabric/  — Object storage fabric
    ├── knowledgefabric/ — Knowledge graph engine
    ├── adaptiveTransport/ — Multi-path transport
    … and ~30 more packages
    └── provider/      — Cloud provider integrations (DigitalOcean, etc.)
```

### sentry/ — Cell Agent

```
sentry/
├── cmd/
│   └── agent/       — Sentry agent binary
└── internal/
    └── platform/    — OS detection, distro info, resource collection
```

### client/ — CLI Tool

```
client/
└── cmd/
    └── omegavps/    — CLI: fabric run, exec, runtime, stage, bandwidth, blueprint
```

### protocol/ — Shared Wire Types

```
protocol/
└── protocol/
    ├── message.go    — All wire types: Envelope, Command, Heartbeat, etc.
    ├── validation.go — Command validation, action capability levels
    └── validation_test.go
```

## Key Interfaces

These interfaces cross module boundaries and are the primary extension points:

| Interface | Package | Purpose |
|-----------|---------|---------|
| `planner.CapabilityScorer` | `planner` | Scores Cell fitness for workload placement |
| `evolution.PolicyApplier` | `evolution` | Applies runtime policy changes (LOOP 9) |
| `adapter.RuntimeAdapter` | `adapter` | Bridges a deca engine to the workload manager |
| `platform.PlatformDetector` | `platform` | Detects OS, CPU features, GPU, container |
| `workload.Manager` | `workload` | Deploys/manages workloads on Cells |
| `events.Kernel` | `events` | Event bus for cross-engine communication |
| `capability.Graph` | `capability` | Normalized capability graph for all Cells |
| `gossip.Gossiper` | `gossip` | Node state propagation |

## Data Flow: Intent Execution

```
User CLI (fabric run train.py --budget 8)
    │
    ▼
fabric/main.go → POST /api/intent
    │
    ▼
planner.Planner.ParseIntent()
    │  - Parse constraints (budget, deadline, GPU min)
    │  - Convert to Intent struct
    ▼
planner.Planner.Plan()
    │  - Decompose into execution steps
    │  - Build dependency graph
    ▼
cognitive.Scheduler.Schedule()
    │  - Score candidate Cells via CapabilityScorer
    │  - Rank by cost/time/reliability/locality
    ▼
executioncognition.Engine.Compile()
    │  - Generate execution plan
    │  - Create execution genome
    ▼
workload.Manager.DeployWorkload()
    │  - Adapter hook (optional local dispatch)
    │  - Fallback: send to Cell via sentry
    ▼
sentry/cmd/agent doDeployWorkload()
    │  - Execute on remote Cell
    ▼
output collector → trace writer
```

## Engine Architecture

### 1. Execution Cognition Engine
- **Location:** `nexus/internal/executioncognition/`
- **Responsibility:** Intent → globally optimal execution plan
- **Key components:** Intent compiler, execution graph, dependency intelligence, capability reasoning, execution genome, predictive checkpointing

### 2. Adaptive Transport Engine
- **Location:** `nexus/internal/adaptivetransport/` + `nexus/internal/virtual/scheduler.go`
- **Responsibility:** Heterogeneous networks → one adaptive transport fabric
- **Key components:** Multipath, congestion control (AIMD), packet-pair bandwidth probing, path scoring

### 3. Distributed Memory Engine
- **Location:** `nexus/internal/semanticmemory/` + `nexus/internal/objectfabric/`
- **Responsibility:** Distributed storage → one intelligent object fabric
- **Key components:** Semantic memory graph, predictive cache, tiered memory, locality engine

### 4. Knowledge Fabric
- **Location:** `nexus/internal/knowledgefabric/` + `nexus/internal/genome/`
- **Responsibility:** Distributed brain — every execution improves future decisions
- **Key components:** Knowledge graph, execution genome store, resource graph, trust graph

### 5. Evolution Engine
- **Location:** `nexus/internal/evolution/`
- **Responsibility:** Continuously evolve every subsystem without human tuning
- **Key components:** LOOP 9 policy evolution, twin-gated changes, applied policy ledger, rollback on score degradation

## Reliability Model

Recovery order (preferred):
```
Observe → Predict → Prevent → Migrate → Repair → Validate → Learn
    → Restart only if recovery is impossible
```

A missing heartbeat is classified as `RECOVERING` first, escalated to `CRASHED` after the recovery window expires.

## Scheduling Model

Every scheduling decision considers:
- Execution genome (historical workload signatures)
- Capability graph (normalized Cell resources)
- Data locality (dataset proximity)
- Provider reliability (EWMA-smoothed uptime)
- Migration cost (estimated downtime + bandwidth)
- Cache affinity
- Transport cost (RTT, bandwidth, jitter)

All decisions are traced and explainable.

## Security Model

- Zero-trust: no node trusts any other node by default
- Signed invite codes for enrollment
- JWT-based session tokens (HS256 or RS256)
- Role-based access (admin, member, guest)
- Per-Cell command allowlists
- Action capability matrix (read/write/admin levels on sentry)
- Anti-amplification guard (3x response/request ratio limit)
- Ephemeral HMAC secret detection (production hard-fail)
