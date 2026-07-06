# Fabric Passive Intelligence Architecture

Fabric by Fancide is not ML-native by default. It is **passive-intelligence native**.

The runtime uses scripts, probes, heuristics, bounded statistics, EWMA, traces, replayable scoring, and local historical profiles. It must run with zero LLM calls, zero model downloads, zero user API keys, and zero hidden cloud inference.

Optional AI assistance is allowed only through Hermes, only when the user supplies an API key or local model endpoint, and only after explicit permission for the specific task/data.

## Hard rule

```text
No API key + no Hermes permission = no AI path exists.
```

Fabric still optimizes placement, bandwidth, healing, scheduling, and execution in that mode.

## Runtime loop

```text
Probe -> Observe -> Score -> Plan -> Execute -> Validate -> Update local state
```

This replaces the ML-native loop:

```text
Observe -> Learn -> Predict -> Execute
```

Why: the passive loop is cheaper, debuggable, deterministic, replayable, and works in hostile reset-prone environments.

## Subsystem redesign

| Original ML-native subsystem | Fabric passive subsystem | Implementation strategy |
| --- | --- | --- |
| Execution Intelligence Engine | Execution Decision Engine | Reads workload profiles, Cell scores, policies, cost hints, failure history, and trace rules. Produces a ranked plan with reasons. |
| Neural Scheduler | Passive Plan Scheduler | Weighted deterministic scoring over cost, time, cache locality, reliability, data locality, and observed outcome history. No RL/GNN. |
| Living Capability Graph | Live Capability Ledger | Cell pulses update CPU, RAM, GPU, disk, bandwidth, uptime, failures, affinity, and compatibility records. |
| Execution Genome | Workload Behavior Profile | Persistent per-workload record: CPU, RAM, I/O, network, startup, cache, failures, cost, duration, and best Cells. |
| Knowledge Fabric | Structured Observation Fabric | Exchanges signed structured records, not raw telemetry and not model weights. Confidence comes from observation count, freshness, and source trust. |
| Adaptive Network Fabric | Probe-Driven Network Fabric | Measures RTT, jitter, loss, throughput, stalls, and congestion. Scores paths with EWMA and backoff rules. |
| Bandwidth Intelligence Engine | Bandwidth Scoring Engine | Tracks actual bytes/sec, success rate, latency penalty, Cell freshness, and load. Selects or chunks across Cells. |
| Latency Prediction Engine | Latency Forecast Engine | EWMA, rolling windows, trend slopes, and anomaly thresholds. No model dependency. |
| Execution Locality Engine | Locality Scorer | Moves work toward cached data/models/storage by calculating transfer cost and cache hit benefit. |
| Autonomous Runtime Optimizer | Runtime Tuner | Applies bounded safe tunings, records before/after, rolls back if validation probes fail. |
| Predictive Resource Futures | Resource Warmup Planner | Uses recurring patterns, explicit schedules, and queue state to preconnect, warm caches, or prepare storage. |
| Failure Prediction Engine | Failure Signal Engine | Trend and anomaly rules over memory growth, disk fill rate, heartbeat gaps, crash signatures, and provider TTL. |
| Autonomous Healing Engine | Healing Playbook Engine | Diagnoses via rule trees, runs repair scripts, verifies health, records outcome. No black-box repair. |
| Execution Graph Engine | Replayable Execution Graph | DAG, dependencies, checkpointing, retry, replay, speculative duplicate execution where safe. |
| Capability-Aware Runtime | Capability Matcher | Hard filters for CUDA, AVX, VRAM, libraries, bandwidth, storage class, ports, OS, and policy. |
| Economic Optimization Engine | Multi-Objective Cost Scorer | Weighted score for latency, throughput, reliability, monetary cost, energy hints, and quota burn. |
| Digital Twin Engine | Deterministic Simulator | Simulates placement and migration from current state and historical distributions. Results are explainable. |
| Continuous Learning Loop | Continuous Passive Update Loop | Every execution updates local bounded statistics and traceable weights. No external training job. |
| Execution Compiler | Script/Manifest Planner | Reads commands, manifests, dependencies, files, and constraints. Builds a plan without requiring app rewrites. |
| Universal Compute Fabric | Universal Execution Substrate | VPSs, notebooks, browsers, bare metal, local machines, edge devices, and future accelerators as Cells. |
| Fabric Turbo Engine | Turbo Transport Planner | QUIC/direct tunnel when available, reverse stream fallback, ranged chunk scheduling, congestion-aware Cell scoring, FEC later. |

## Why this can beat an AI-driven runtime

1. **Lower latency:** scoring happens in microseconds or milliseconds, not seconds.
2. **Lower cost:** no token/API bill for normal scheduling and healing.
3. **Higher reliability:** works offline and in reset-prone VPS/notebook shells.
4. **Traceability:** every decision can be replayed from inputs and weights.
5. **Safer operations:** scripts are bounded by policy and validation probes.
6. **Better cold start:** no model warmup required.
7. **No hallucinated actions:** runtime can only execute registered actions and playbooks.

## Hermes permission boundary

Hermes is an advisor, not the runtime.

Hermes may be used for:

- explaining traces in natural language
- suggesting new playbooks
- summarizing incidents
- generating draft optimization rules
- helping the user write Blueprints

Hermes may not silently:

- schedule workloads
- run commands
- change policies
- upload telemetry
- see secrets
- send source code or logs externally

Required gates:

```text
FABRIC_HERMES_ENABLED=1
FABRIC_HERMES_PROVIDER=<provider-or-local-endpoint>
FABRIC_HERMES_API_KEY=<user-owned-key>
FABRIC_HERMES_ALLOW_DATA=<explicit scopes>
```

If any gate is missing, Fabric continues in passive mode.

## Product language

Do not say:

- ML-native runtime
- neural scheduler
- reinforcement learning scheduler
- graph neural network optimizer
- AI-driven healing
- autonomous AI agent

Say:

- passive intelligence runtime
- probe-driven scheduler
- live capability ledger
- workload behavior profile
- structured observation fabric
- deterministic healing playbooks
- Hermes optional advisor

## Immediate engineering tasks

1. Remove AI/ML overclaims from comments and docs.
2. Keep legacy package names temporarily only for compatibility.
3. Add decision traces to every scorer.
4. Persist passive state to disk.
5. Add Turbo multi-Cell chunk scheduler as the high-throughput bandwidth path.
6. Add Hermes adapter behind the permission boundary above.
