# Fabric Passive Runtime Architecture

Fabric is passive-intelligence native: AI-ready, not AI-dependent.

Full subsystem map: see `PASSIVE-INTELLIGENCE-ARCHITECTURE.md`.

The core runtime must work with zero LLM calls, zero API keys, and zero hosted model dependencies. Every subsystem that sounds “intelligent” is implemented first as passive deterministic machinery: probes, scripts, counters, EWMA, scoring, bounded history, replayable decisions, and explicit policies.

Optional Hermes/LLM integration is a user-permissioned advisor layer. It can read Fabric signals and suggest actions only when a user supplies credentials and enables it. It is never required for scheduling, bandwidth, healing, failover, connection, or recovery.

## Principle

```text
Observe -> Score -> Decide -> Execute -> Validate -> Learn
```

No hidden AI. No silent remote inference. No “model said so.”

## Passive subsystem mapping

| Product name | Runtime implementation |
| --- | --- |
| Execution Intelligence Engine | Deterministic planner using workload history, Cell scores, failure history, and policy weights. |
| Neural Scheduler | Passive scheduler: EWMA, bandit-style scores, capability filters, replayable ranking. |
| Living Capability Graph | Continuously updated Cell profiles from heartbeat, probes, transfer results, failures, and workload outcomes. |
| Execution Genome | Persistent workload profile from actual runs: CPU, RAM, I/O, network, startup, failures, cell affinity. |
| Knowledge Fabric | Structured knowledge records exchanged between Cores, not raw telemetry or model weights. |
| Adaptive Network Fabric | Path metrics, RTT/jitter/loss estimates, congestion scoring, transport choice. |
| Bandwidth Intelligence Engine | Passive throughput scoring, transfer success rates, chunk timing, Cell ranking. |
| Latency Prediction Engine | EWMA and anomaly detection over measured latency, no model dependency. |
| Execution Locality Engine | Rule-based data affinity and cache locality scoring. |
| Autonomous Runtime Optimizer | Scripted tuners and bounded safe changes with validation. |
| Predictive Resource Futures | Warmups and preconnects triggered by observed recurring patterns. |
| Failure Prediction Engine | Trend and anomaly detection over memory, disk, network, uptime, crash events. |
| Autonomous Healing Engine | Root-cause rules, repair playbooks, validation probes, learning from outcomes. |
| Execution Graph Engine | DAG execution, checkpointing, replay, and retry policies. |
| Capability-Aware Runtime | Capability filters for CUDA, AVX, bandwidth, storage, libraries, provider limits. |
| Economic Optimization Engine | Multi-objective scoring over cost, latency, throughput, reliability, energy hints. |
| Digital Twin Engine | Simulation from current state and historical distributions, no AI required. |
| Continuous Learning Loop | Local bounded statistics updated after every action. |
| Execution Compiler | Script and manifest analyzer that builds execution plans from observed requirements. |
| Universal Compute Fabric | One substrate for VPS, notebooks, browsers, bare metal, edge, and local machines. |
| Fabric Turbo Engine | Multi-Cell ranged downloader now; QUIC/direct-tunnel/TUN transport next. Uses passive congestion and throughput scoring. |

## Hermes permission boundary

Hermes or any LLM agent may be added as an advisor only if all are true:

1. User supplies an API key or local model endpoint.
2. User explicitly enables advisor mode with `FABRIC_HERMES_ENABLED=1`.
3. User scopes what data can be used with `FABRIC_HERMES_ALLOW_DATA`.
4. Fabric keeps deterministic fallback behavior.
5. Runtime decisions remain explainable and replayable without the advisor.

Concrete env gate:

```text
FABRIC_HERMES_ENABLED=1
FABRIC_HERMES_PROVIDER=<provider-or-local-endpoint>
FABRIC_HERMES_API_KEY=<user-owned-key>
FABRIC_HERMES_ALLOW_DATA=trace,incident_summary,blueprint_draft
```

If any gate is missing, Hermes is disabled and Fabric stays passive.

## Current first code slice

`nexus/internal/passive` implements the passive scoring engine.

The reverse bandwidth proxy records actual transfer throughput and uses it to choose the next egress Cell. Turbo v2 (`nexus/internal/turbo`) now splits ranged HTTP downloads across multiple Cells, schedules chunks by passive bandwidth score, retries failed chunks on alternate Cells, and feeds per-Cell success/throughput back into the passive engine.

Passive state persists by default at `${FABRIC_STATE_DIR:-~/.fabric}/core/<nexus-id>/passive-state.json` and can be overridden with `FABRIC_PASSIVE_STATE_PATH`. Set `NEXUS_MEMORY_ONLY=true` to disable disk writes.

Direct VPN/TUN has a real WireGuard gateway path for capable Linux VPS Cells with root and public UDP. It generates and can apply a WireGuard gateway config on the Cell, then returns a laptop client config. Non-routable Modal/gVisor/notebook Cells still need QUIC-over-Fabric transport; current fallback remains Turbo v2 plus reverse HTTP/CONNECT proxy.

## Next slices

1. Expose richer decision traces: why this Cell/path/transport was chosen.
2. Add QUIC-over-Fabric transport for laptop-wide routing on non-public/outbound-only Cells.
3. Feed Cell heartbeats into Living Capability Graph and Passive Engine.
4. Move heavy chunk payloads fully into binary stream frames for legacy Cells.
5. Add optional Hermes advisor adapter behind explicit permission.
