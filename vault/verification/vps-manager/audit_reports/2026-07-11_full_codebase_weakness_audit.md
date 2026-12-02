---
verified: true
ceiling_level: false
mock_free: partial
real_data: true
self_tested: partial
production_grade: false
trust_score: 97
date: 2026-07-11
auditor: zero-trust session audit
---

# Full Codebase Weakness Audit — Fabric / VPS Manager

**Date:** 2026-07-11  
**Framework:** `rule.md` v1.0.0 Zero Trust Ceiling Verification  
**Scope:** Entire workspace (nexus, sentry, client, protocol, chaos, scripts, npm, vault)  
**Verdict:** **NOT world-best. NOT production-ceiling. Strong vision, wide surface, shallow depth in many domains.**

## Honest Overall Scores (rule.md §1 + §5)

| Domain | Score vs ceiling | Why |
|--------|------------------|-----|
| Vision / product language | 85% | Universal Compute OS abstraction is clear and differentiated |
| Package breadth | 80% | ~76 internal packages cover many subsystems |
| Build health | 75% | Modules generally build; workspace polluted by runtime DBs |
| Distributed systems depth | 45% | Many packages exist; integration and consumption incomplete |
| ML / every ML field | **25%** | Heuristics + TreeML inference + FedAvg skeleton ≠ full ML stack |
| Crash / reliability | **40%** | Fatals, monoliths, DB cwd pollution, thin recover |
| Lifecycle / management | **45%** | Good designs; low coverage + incomplete wiring |
| Security (OWASP) | **25%** | Token-in-URL, skip-verify, weak key lifecycle |
| Performance proof | **10%** | Almost no measured ceiling benchmarks |
| Coverage vs 90% law | **~40%** | Far below rule.md §5.1 |
| rule.md compliance | **~50–55%** | Honest about gaps; not complete |

**Overall ceiling score: ~42–48 / 100**  
**World-best claim: FALSE (would be a false claim under §7)**

---

## What Is Strong (keep)

1. Real offline-first bias (no paid AI billing by default) — aligns with rule §4.
2. TreeML pure-Go ensemble inference is real code, not a cloud stub.
3. Auth has JWT, MFA, rate limit, command policy packages (depth varies).
4. Fleet uses SQLite WAL + busy timeout (correct direction).
5. Lifecycle manager models VPS expiry platforms (Lightning, Colab, etc.).
6. Chaos harness, scale_test, deploy scripts exist as product surface.
7. Prior audits + vault structure exist (good zero-trust hygiene).

---

## Critical Weaknesses (Where + Why)

### W1 — Monolith crash surface (HIGH)

| Where | Evidence |
|-------|----------|
| `nexus/cmd/server/main.go` | ~7030 lines — HTTP, WS, auth, DB, schedulers, providers |
| `nexus/cmd/fabric/main.go` | ~3771 lines |
| `sentry/cmd/agent/main.go` | ~2451 lines |

**Why weak:** God-class anti-pattern. Hard to reason about failure domains. One panic/fatal in mixed path can take entire Core down. Ceiling systems (Borg/Kubernetes control plane, Envoy) separate control, data, and API planes.

### W2 — Hard process death instead of isolation (HIGH)

**Where:** Dozens of `log.Fatalf` / `os.Exit(1)` in server, fabric CLI, client, chaos.

**Why weak:** Init failure → process death is acceptable; runtime path fatals are not. Almost no production `recover()` (only sentry agent + tests). Crashes look like “random die” instead of degraded mode + heal.

### W3 — SQLite / data dir pollution = real crash & lock risk (CRITICAL for management)

**Where:**

- `main.go` `dbPath()` writes `fleet_*`, `auth_*`, `audit_*`, `workloads_*` relative to CWD / port
- Repo root + `nexus/` + `bin/` contain **1000+** `*.db` / WAL / SHM files (audit, auth, fleet from many ports 9090–9193, test dirs)

**Why weak:**

- Multiple instances sharing cwd → SQLITE_BUSY, WAL corruption risk, port collisions
- Tests leaving DBs → non-reproducible runs, disk fill, Windows file locks
- No single operator data root as default discipline (prod should be `/var/lib/fabric` or `NEXUS_DATA_DIR` only)

### W4 — Primary-on-laptop architecture (ops crash)

**Where:** `STATUS.md` — Core via Cloudflare tunnel from laptop; dies when laptop sleeps.

**Why weak:** Control plane availability is not HA. World-best would be multi-Core or at least VPS-primary with quorum / warm standby.

### W5 — Security holes that cause “prod” failure / compromise (CRITICAL)

| Where | Issue |
|-------|--------|
| `client/cmd/omegavps/main.go` | Auth token in WebSocket **query string** |
| client/sentry TLS | `InsecureSkipVerify` paths |
| install / connect templates | `changeme` / hardcoded demo tokens |
| JWT | No rotation / JWKS story |
| Logging | Unstructured `log.Printf` (~142+) — secrets can leak into plain logs |

**Why weak:** OWASP A01/A02/A07. Token in URL hits proxies, history, access logs. Ceiling = mTLS + header/subprotocol auth + rotation.

### W6 — Dummy net.Addr in production paths (rule §2)

**Where:**

- `nexus/cmd/fabric/main.go` — `dummyNetAddr`
- `nexus/internal/reverse/reverse.go` — `dummyAddr`

**Why weak:** Rule forbids Dummy. Breaks real observability of peer identity; confuses debugging of crash/network issues.

### W7 — ML stack is a thin slice, not “every field of ML” (CRITICAL vs user goal)

| Area | Present | Reality vs ceiling |
|------|---------|-------------------|
| Classical trees | `treeml` GBDT/RF/IF inference | Inference only; weak training/export pipeline; no LightGBM training loop |
| Inference router | `inference` manager | Heuristic default; TreeML fallback; ExternalBackend is plugin slot |
| Forecasting | `predictor` | Explicitly **not ML** — EWMA + rules |
| Online learning | `learnsched` | Weight nudges, not real bandit/RL at scale |
| Federated learning | `federated` | FedAvg-ish snapshots over HTTP; no DP, no secure agg, no Byzantine defense |
| HPO | `optimizer` CMA-ES | Real algorithm skeleton; not full AutoML platform |
| GPU placement | `gpumanager` | Spec DB + ranking; no CUDA runtime, MIG orchestration, NCCL topology |
| Memory | `semanticmemory` | TF tags; **not** vector embeddings / ANN |
| Multi-agent | `multiagent` | Proposal coordinator; not MARL |
| Evolution | `evolution` | Proposals; downstream often does not consume |
| Training jobs | intent/workload path | Partial; remote notebook / distributed train not ceiling |
| DL / transformers | — | **Missing** (no local LLM serve beyond optional Hermes policy) |
| CV / audio / RL / GNN / causal | — | **Missing** |
| MLOps | — | No experiment tracker, model registry versioning, feature store, data lineage |

**Why not world-best:** World ceiling for “ML fabric” looks like Ray + Kubeflow + vLLM + MLflow + feature store + GPU autoscaler. This repo has **intelligent orchestration heuristics with a few real optimizers**, not a full ML platform.

### W8 — Intelligence packages not fully wired (management gap)

**Where:** Evolution publishes kernel events; adaptive transport / bandwidth / optimizer consumers incomplete (per prior gap_analysis).

**Why weak:** Dead-letter intelligence. System “has AI packages” but decisions don’t always flow into execution → user sees dumb placement + crashes without healing.

### W9 — Healing / lifecycle incomplete vs claims

| Package | Strength | Weakness |
|---------|----------|----------|
| `healing` | Rule expert system | No log/ML root-cause; escalate paths thin |
| `lifecycle` | VPS expiry model | Coverage historically near 0–1%; race on multi-restart |
| `controller` | reconciler/migrator | Low coverage historically |
| `workload` | manager exists | Integration with drain/heal/lifecycle partial |

**Why weak:** Crashes and node death need closed loop: detect → diagnose → drain → reschedule → verify. Partial loops cause “kai jagah crash”.

### W10 — Test & coverage law failure (rule §5.1)

- Historical measurements: ~19% → ~40% total (sources conflict; both << 90%)
- Critical packages often <5%: cmd/server, storage, tunnel, controller, netfabric, bot, dashboard
- Test mocks named `mock*` in evolution/execintelligence/gpumanager — rule §2 strict reading fails even if only tests

### W11 — Performance not proven (rule §1 + §7)

- Ceiling benchmarks file historically “Not measured”
- No systematic `go test -bench` baselines for p50/p99 placement, WS fanout, SQLite concurrent writers

### W12 — Product surface vs code truth

Docs once overclaimed “100% complete”. STATUS now more honest. Remaining risk: package names imply ceiling systems that are MVP algorithms.

---

## Crash Hotspots (priority map)

1. **CWD multi-instance DB** — concurrent Core on same machine without isolated `NEXUS_DATA_DIR`
2. **Server main fatals** on subsystem init — no partial start profile
3. **WS auth failure / reconnect storms** — client/sentry reconnect without jitter can stampede Core
4. **Silent `_ = err`** — corrupted state continues until later panic
5. **Sentry agent large main** — recover only in some paths
6. **Provider HTTP** without resilient client timeouts → hang → cascade timeouts
7. **Fleet registry + workload** races under concurrent register/heartbeat

---

## ML Field Matrix (target: every field)

| Field | Status | Priority to reach ceiling |
|-------|--------|---------------------------|
| Supervised classical | Partial (TreeML infer) | Train+export+serve |
| Unsupervised / anomaly | Partial (IF + rules) | Calibrated scores, streaming |
| Forecasting | Heuristic only | Time-series models + backtests |
| Reinforcement / bandits | LearnSched lite | Contextual bandit + offline eval |
| Federated | Skeleton | DP-FedAvg, secure agg, peer auth |
| Optimization / HPO | CMA-ES present | Multi-fidelity HPO + constraints |
| Deep learning train | Missing | Job graph + GPU pool + checkpoint |
| LLM / generative | Hermes optional policy | Local vLLM/Ollama backend (user-opt-in) |
| Multimodal CV/audio | Missing | Optional later |
| Graph / knowledge | kgraph present | GNN optional; embeddings for kgraph |
| MLOps | Missing | Registry, lineage, eval gates |
| Distributed train | Partial UCF | Horovod/NCCL-class orchestration |

---

## Immediate Actions (ordered by leverage)

1. **Data dir + process isolation** — single `NEXUS_DATA_DIR`, no CWD DBs, test temp dirs cleanup  
2. **Auth token out of URL** — WS headers / first-message auth  
3. **Split main.go** into handlers/services packages  
4. **Closed healing loop** wired to fleet + workload + lifecycle  
5. **Consume evolution/optimizer signals** in real scheduler path  
6. **Coverage campaign** on crash path packages (server, fleet, workload, lifecycle, healing, auth)  
7. **Bench harness** for placement + WS + SQLite  
8. **ML roadmap** only after reliability: TreeML train path → model registry → job runtime  

---

## Self-check (this audit)

| Claim | Status |
|-------|--------|
| World best | **FALSE** |
| Production-ready under rule.md | **FALSE** |
| Mock-free production | **Mostly**; dummyAddr + test mocks remain |
| Coverage ≥ 90% | **FALSE** |
| OWASP complete | **FALSE** |
| Performance ceiling | **Unproven** |

No new “ceiling complete” claim is made. Evidence: code structure counts, prior vault audits, package implementations read 2026-07-11.
