# OmegaVPS Design — "Kubernetes for VPS"

## The Core Insight

**VPS instances are containers. OmegaVPS is Kubernetes.**

Just as Kubernetes abstracts physical servers into a pool of compute resources and
orchestrates containers across them, OmegaVPS abstracts cloud VPS providers into a
pool and orchestrates VPS instances across them.

```
Kubernetes                          OmegaVPS
─────────────────                   ─────────────────
Pod (runs containers)               VPS (runs services)
Node (physical/virtual machine)     Cloud Provider (DO/Linode/Vultr)
kubelet (node agent)                Sentry Agent
kube-apiserver (control plane)      Nexus (primary)
Controller Manager                  Nexus Monitor + Reviver
Scheduler                           Nexus Auto-Revival + Placement
Service (network abstraction)       Load Balancer (internal/lb)
Namespace (logical grouping)        Groups (web, db, worker)
etcd (cluster state)                SQLite DB per Nexus peer
kubectl                             Telegram Bot
Horizontal Pod Autoscaler           Auto-Compact / Scale triggers
liveness/readiness probes           Heartbeat + 3-miss crash detection
ConfigMap / Secret                  update_config / env vars
Node cordon/drain                   shutdown / graceful stop
```

---

## Architecture Map

```
┌──────────────────────────────────────────────────────────────┐
│                     CONTROL PLANE (Nexus)                     │
│                                                              │
│  ┌──────────────┐  ┌───────────────┐  ┌───────────────────┐  │
│  │ API Server   │  │ Scheduler     │  │ Controller Mgr    │  │
│  │ (HTTP/WS)    │  │ (auto-revive  │  │ (reaper,monitor,  │  │
│  │              │  │  + placement) │  │  overload detect) │  │
│  └──────────────┘  └───────────────┘  └───────────────────┘  │
│                                                              │
│  ┌──────────────┐  ┌───────────────┐  ┌───────────────────┐  │
│  │ State Store  │  │ LB Controller│  │ Telegram CLI      │  │
│  │ (SQLite)     │  │ (service      │  │ (/status, /exec,  │  │
│  │              │  │  discovery)   │  │ /revive, ...)     │  │
│  └──────────────┘  └───────────────┘  └───────────────────┘  │
│                                                              │
│  Primary Nexus aggregates peers → single pane of glass       │
└──────────────────────────────────────────────────────────────┘
         │                        │
    ┌────▼────┐            ┌──────▼──────┐
    │ Nexus-02│◄───peer───►│  Nexus-03   │  ... 10+ peers
    │ (etcd   │            │  (etcd peer)│
    │  peer)  │            │             │
    └────┬────┘            └──────┬──────┘
         │                        │
    ┌────▼────────────────────────▼──────┐
    │         NODE POOL                   │
    │  (DigitalOcean / Linode / Vultr    │
    │   / Render / Home PCs / Any VPS)   │
    └────┬────────────────────────┬──────┘
         │                        │
    ┌────▼────┐              ┌────▼────┐
    │  Sentry │───10s hb───▶ │  Sentry │
    │(kubelet)│              │(kubelet)│
    │ VPS-01  │              │ VPS-02  │
    │ web:80  │              │ db:5432 │
    └─────────┘              └─────────┘
```

---

## Concept Mapping (Detailed)

### 1. VPS ≡ Pod

A VPS is the smallest deployable unit — it runs one or more services (like containers
in a pod) on a single public/private IP.

| K8s Pod | OmegaVPS VPS |
|---|---|
| Unique IP | VPS public IP |
| Containers inside | Services (web:80, api:3000, db:5432) |
| Resources (CPU/RAM) | VPS plan size |
| livenessProbe | Heartbeat every 10s |
| readinessProbe | Load average + RAM threshold |
| restartPolicy | Auto-revival via provider API |

**Future: PodSpec for VPS**
```yaml
apiVersion: omegavps.io/v1
kind: VPS
metadata:
  name: web-nyc-01
  labels:
    group: web
    tier: frontend
spec:
  provider: digitalocean
  region: nyc1
  plan: s-1vcpu-1gb
  services:
    - name: web
      port: 8080
      protocol: http
    - name: metrics
      port: 9090
  resources:
    cpuThreshold: 80
    ramThreshold: 85
  autoRevive: true
  readinessProbe:
    cpuLoad: 5.0
    ramPercent: 90
```

---

### 2. Sentry Agent ≡ kubelet

The Sentry runs on every VPS and is the node-level agent.

| kubelet | Sentry |
|---|---|
| Registers node with API server | Connects via WebSocket to Nexus |
| Reports node status (CPU/RAM/disk) | Heartbeat with full metrics |
| Executes pod lifecycle commands | Executor (optimize, restart, exec) |
| Liveness/readiness probes | Load average + RAM checks |
| Pod status to API server | Shutdown/crash events |

**Sentry responsibilities:**
- Register with Nexus on startup
- Send heartbeat every 10s with CPU/RAM/disk/load/net
- Detect graceful shutdown vs crash (DeathWatch)
- Execute remote commands (exec, restart, optimize, shutdown)
- Auto-compact on schedule (k8s garbage collection equivalent)
- Advertise running services (container → service discovery)

---

### 3. Nexus ≡ Control Plane

The Nexus is the brain. It can be scaled horizontally (multi-peer) with a
single primary acting as the aggregator.

| K8s Component | Nexus Equivalent |
|---|---|
| kube-apiserver | HTTP/WebSocket endpoint, state CRUD |
| etcd | SQLite (per-peer) + primary aggregation |
| kube-scheduler | Auto-revival placement (which provider/node) |
| kube-controller-manager | Reaper, Traffic Monitor, Overload Detector |
| kube-proxy | Load Balancer (internal/lb) |
| kubectl | Telegram Bot |

**Nexus services:**
- **API Server** — WebSocket endpoint for Sentry connections, HTTP for dashboard/bot
- **Node Registry** — maps nodeID → status, group, platform, metrics
- **Health Controller** — monitors heartbeats, marks CRASHED after 3 misses
- **Revival Controller** — calls provider API (DO/Linode/Vultr) to reboot crashed VPS
- **Traffic Controller** — tracks per-node network deltas, detects overload
- **Scheduler** — decides where to re-create VPS (provider selection)
- **Load Balancer Controller** — routes traffic to healthiest backend
- **Peer Aggregator** — primary polls all peers for unified view

---

### 4. Groups ≡ Namespaces

Groups logically isolate VPS pools the way K8s namespaces isolate resources.

```
/status web          → only nodes in group "web"
/status db           → only nodes in group "db"
/optimize worker     → compact all worker nodes
```

---

### 5. Load Balancer ≡ Service

The built-in load balancer routes external traffic to the healthiest VPS backend.
This is analogous to a K8s `Service` of type `LoadBalancer`.

```
                        ┌──────────┐
                        │  LB      │
                        │  :8080   │
                        └──┬────┬──┘
                           │    │
                     ┌─────▼┐ ┌─▼──────┐
                     │web-01│ │web-02  │
                     │:8080 │ │:8080   │
                     └──────┘ └────────┘
```

Backend selection is based on:
- Lowest CPU usage
- Lowest RAM usage  
- Lowest load average
- Health status (ALIVE only)

---

### 6. Auto-Revival ≡ Controller

When a node misses 3 heartbeats (≈30s), the reaper marks it CRASHED.
The revival controller then:

1. Checks if a graceful shutdown was received → if so, no action
2. If no shutdown → tries to reboot via provider API
3. Optionally creates a replacement VPS if the node doesn't come back

This is the K8s **ReplicaSet / StatefulSet** behavior — desired state reconciliation.

```
Desired: 5 web nodes alive
Actual:  3 alive, 2 crashed
Action:  Revive 2 crashed nodes
```

---

## The Kubernetes Wishlist (Phase 2)

### Declarative VPS Spec

Users define VPS fleets in YAML (or via Telegram), and OmegaVPS converges to
the desired state — just like `kubectl apply -f deployment.yaml`:

```yaml
# fleet.yaml
apiVersion: omegavps.io/v1
kind: Fleet
metadata:
  name: production-web
spec:
  replicas: 5
  group: web
  provider:
    name: digitalocean
    region: nyc1
    plan: s-1vcpu-1gb
  template:
    services:
      - name: web
        port: 8080
    env:
      - NODE_ENV=production
    autoRevive: true
    autoOptimize: true
    readiness:
      maxCPU: 80
      maxRAM: 85
```

### Scaling

```bash
# Manual
/scale web 10     → set desired replicas for group "web" to 10

# Auto
/set-autoscale web --min=3 --max=20 --target-cpu=70
```

### Rolling Updates

```bash
/update web --image=myapp:v2    # deploy new image to all web VPS
/rollout status web             # check progress
/rollback web                   # revert to previous state
```

### Service Mesh

```bash
/ mesh-web          # enable encrypted mesh between web VPS
/ traffic-policy web --retries=3 --timeout=5s
```

---

## Implementation Roadmap

### Phase 1 (Current) — MVP
- ✅ WebSocket heartbeat protocol
- ✅ Sentry agent with stats collection
- ✅ Nexus control plane with SQLite
- ✅ Crash detection + auto-revival
- ✅ Groups (namespaces)
- ✅ Load balancer (service proxy)
- ✅ Telegram bot (kubectl analog)
- ✅ Peer aggregation (horizontal scaling)
- ✅ Provider API (DO, Linode, Vultr)
- ✅ Platform support (Linux, Windows, macOS)

### Phase 2 — Kubernetes-Inspired
- [ ] **Declarative VPS spec** — YAML/JSON fleet definitions
- [ ] **Desired state reconciliation** — converge actual → desired
- [ ] **Auto-scaling** — scale groups based on CPU/RAM/load
- [ ] **Rolling updates** — zero-downtime service updates
- [ ] **Service mesh** — encrypted tunnels between VPS
- [ ] **VPS scheduling** — intelligent placement across providers
- [ ] **Resource quotas** — per-group CPU/RAM limits
- [ ] **Multi-cluster federation** — Nexus → SuperNexus hierarchy

### Phase 3 — Enterprise
- [ ] Web UI dashboard (React/Vue)
- [ ] RBAC (multi-team access)
- [ ] Audit logging
- [ ] Billing/showback per group
- [ ] Provider marketplace (one-click VPS from any provider)
- [ ] VPS image registry (pre-built templates)
- [ ] SLA monitoring + uptime guarantees

---

## The Pitch

> **"Kubernetes for the 99%."**
>
> K8s is overkill for a startup with 20 VPS. But managing 20 VPS by hand is also
> painful. OmegaVPS gives you the *one good idea* Kubernetes has — **desired state
> reconciliation** — without the complexity of containers, service meshes, CNI, CSI,
> RBAC, OPA, or any of the 47 other things that make K8s a 500-page manual.
>
> Your VPS fleet becomes a single pool of compute. Tell the system what you want
> ("5 web nodes, 2 db nodes, 1 worker node") and it keeps them alive, healthy,
> and optimized. That's it. That's the whole product.
>
> **One Telegram bot to rule them all.**

---

*"Containers are VPS. Kubernetes is our agent who manages everything."*
