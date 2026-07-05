# Project OmegaVPS: Kubernetes for VPS

> **"VPS instances are containers. OmegaVPS is the Kubernetes that orchestrates them."**

---

## 1. Product Vision

A lightweight, distributed system that treats every VPS as a **container** in a
compute pool. The **OmegaVPS agent** manages everything — scheduling, health,
self-healing, scaling, load balancing, and optimization — across thousands of VPS
nodes from a single Telegram bot.

**One-line pitch:** *Kubernetes for the 99% — all the orchestration, none of the complexity.*

---

## 2. Architecture

```
┌─────────────────────────────────────────────────────────────────┐
│                    CONTROL PLANE (NEXUS)                         │
│                                                                  │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────────────┐   │
│  │ API Server   │  │ Scheduler    │  │ Controller Manager   │   │
│  │ (HTTP/WS)    │  │ (placement   │  │ (reaper, monitor,    │   │
│  │              │  │  + revival)  │  │  overload detection) │   │
│  └──────────────┘  └──────────────┘  └──────────────────────┘   │
│                                                                  │
│  ┌──────────────┐  ┌──────────────┐  ┌──────────────────────┐   │
│  │ State Store  │  │ LB Proxy     │  │ Telegram Bot         │   │
│  │ (SQLite)     │  │ (service     │  │ (kubectl equivalent) │   │
│  │              │  │  discovery)  │  │ /status, /exec, ...  │   │
│  └──────────────┘  └──────────────┘  └──────────────────────┘   │
│                                                                  │
│  Primary Nexus aggregates peers → unified cluster view           │
└──────────────────────────────────────────────────────────────────┘
                │                          │
          ┌─────▼──────┐            ┌──────▼──────┐
          │  Nexus-02  │◄──peer──►  │  Nexus-03   │  ... 10+ peers
          │ (etcd peer)│            │ (etcd peer) │
          └─────┬──────┘            └──────┬──────┘
                │                          │
          ┌─────▼──────────────────────────▼──────┐
          │           VPS NODE POOL                │
          │  (DO / Linode / Vultr / Render / PC)   │
          └─────┬──────────────────────────┬──────┘
                │                          │
          ┌─────▼──────┐            ┌──────▼──────┐
          │   Sentry   │──10s hb──▶ │   Sentry    │
          │  (kubelet) │            │  (kubelet)  │
          │   VPS-01   │            │   VPS-02    │
          │  web:8080  │            │  db:5432    │
          └────────────┘            └─────────────┘
```

### Kubernetes Concept → OmegaVPS

| Concept | OmegaVPS | Implementation |
|---|---|---|
| Pod | **VPS Instance** | A VPS with 1+ services (web:80, api:3000) |
| Container | **Service** | Named process on a port |
| Node | **Cloud Provider** | DO/Linode/Vultr API |
| kubelet | **Sentry Agent** | WebSocket client + executor |
| API Server | **Nexus API** | HTTP + WebSocket on `:9090` |
| State Store | **SQLite** | Embedded DB per Nexus instance |
| Controller | **Health Monitor** | Reaper, Overload Detector |
| Scheduler | **Reviver** | Auto-reboot/replace crashed VPS |
| Service / LB | **Load Balancer** | Routes to healthiest VPS |
| Namespace | **Group** | `web`, `db`, `worker` tags |
| kubectl | **Telegram Bot** | `/status`, `/exec`, `/revive` |
| livenessProbe | **Heartbeat** | 10-second pulse, 3-miss crash |
| ConfigMap | **Env Vars** | `update_config` command |
| HPA | **Scale Triggers** | CPU/RAM/load thresholds |

---

## 3. Components

### A. Sentry Agent (kubelet equivalent)

The Sentry is a tiny Go binary installed on every VPS.

- **Footprint:** < 10MB RSS, static binary, zero dependencies
- **Registration:** WebSocket connect to Nexus on startup
- **Heartbeat:** 10-second pulse with CPU/RAM/disk/load/net stats
- **DeathWatch:** Detects graceful shutdown vs crash
- **Executor:** Runs commands from Nexus (optimize, restart, exec, shutdown)
- **HealthCheck:** Monitors thresholds, auto-compacts on overload
- **Optimizer:** Flushes cache, rotates logs, cleans temp files
- **Service Advert:** Reports services running on this VPS

### B. Nexus Control Plane (API Server + Controllers)

The central Go server managing the fleet.

- **State Engine:** SQLite DB + in-memory node registry
- **Node Registry:** Maps NodeID → Status (Alive/Crashed/Overloaded/UserShutdown)
- **Health Controller:** 3 missed heartbeats = CRASHED
- **Revival Controller:** Auto-reboot via provider API
- **Traffic Controller:** Network delta tracking per node
- **Load Balancer Controller:** Routes to healthiest VPS backend
- **Peer Aggregator:** Primary polls all peers for unified view
- **Telegram Bot:** Single command center for entire fleet

### C. Protocol (Wire Format)

JSON envelopes over WebSocket:

- `heartbeat` — Sentry → Nexus: node stats every 10s
- `shutdown` — Sentry → Nexus: graceful shutdown notice
- `command` — Nexus → Sentry: optimize, restart, exec, shutdown
- `cmd_result` — Sentry → Nexus: command output

---

## 4. Self-Healing Engine (Controller Loop)

```
Desired State: 5 web nodes ALIVE
     │
     ▼
┌─────────────────────┐
│  Reconciler         │  runs every 30s
│  ┌───────────────┐  │
│  │ Count ALIVE   │  │
│  │ in each group │  │
│  └───────┬───────┘  │
│          ▼          │
│  ┌───────────────┐  │
│  │ Actual vs     │  │
│  │ Desired diff  │  │
│  └───────┬───────┘  │
│          ▼          │
│  ┌───────────────┐  │
│  │ Action plan   │  │
│  │ - Revive      │  │
│  │ - Replace     │  │
│  │ - Scale up    │  │
│  └───────────────┘  │
└─────────────────────┘
     │
     ▼
Actual State: Reconciling toward 5 web nodes ALIVE
```

---

## 5. Roadmap

### Phase 1 (Current) — MVP
- ✅ Heartbeat protocol + WebSocket transport
- ✅ Sentry agent with stats collection
- ✅ Nexus control plane + SQLite persistence
- ✅ Crash detection (3-miss rule)
- ✅ Auto-revival via DO/Linode/Vultr API
- ✅ Groups (K8s namespace equivalent)
- ✅ Load balancer (K8s service equivalent)
- ✅ Telegram bot (kubectl equivalent)
- ✅ Horizontal scaling (multi-peer aggregation)
- ✅ Cross-platform (Linux, Windows, macOS)

### Phase 2 — Declarative + Intelligent
- [ ] **Declarative VPS Spec** — YAML/JSON fleet definitions
- [ ] **Desired State Reconciliation** — converge actual → desired
- [ ] **Auto-Scaling** — horizontal scaling based on CPU/RAM/load
- [ ] **Rolling Updates** — zero-downtime service upgrades
- [ ] **VPS Scheduling** — intelligent placement across providers
- [ ] **Resource Quotas** — per-group CPU/RAM limits
- [ ] **Service Mesh** — encrypted tunnels between group members

### Phase 3 — Enterprise
- [ ] Web UI dashboard (React)
- [ ] RBAC (multi-team access)
- [ ] Audit logging
- [ ] Billing/showback per group
- [ ] VPS image registry (pre-built templates)
- [ ] Provider marketplace (one-click VPS creation)
- [ ] SLA monitoring + uptime guarantees

---

## 6. Getting Started

```bash
# Install Nexus (control plane)
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash -s nexus

# Install Sentry (kubelet) on each VPS
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash
export SENTRY_NODE_ID="web-nyc-01"
export NEXUS_ADDR="nexus-primary:9090"
export NEXUS_AUTH_TOKEN="secret"
export SENTRY_GROUP="web"
sentry_agent
```

Then use Telegram bot to manage the fleet like kubectl:

```
/status           → kubectl get nodes
/nodes web        → kubectl get pods -n web
/revive vps-01    → kubectl delete pod vps-01 (recreated by controller)
/scale web 10     → kubectl scale deployment web --replicas=10
/exec vps-01 cmd  → kubectl exec vps-01 -- cmd
/groups           → kubectl get namespaces
/optimize all     → kubectl annotate ... (trigger GC)
```

---

*"Containers are VPS. Kubernetes is our agent who manages everything."*
