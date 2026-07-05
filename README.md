# OmegaVPS — The Distributed Resource Mesh

**Pool VPS instances from any provider into one unified resource mesh.**
**Keep them alive, healthy, and connected. Diagnose anything.**

```
                        ┌──────────────────────────────┐
                        │         THE CORE              │
                        │  (Control Plane)              │
                        │  • Harmonizer  • Adapt        │
                        │  • Vigil      • Distributor   │
                        │  • Reservoir Ledger           │
                        └──────┬───────────────┬───────┘
                               │               │
                      ┌────────▼────────┐  ┌───▼────┐
                      │   Core Prime    │  │  Core  │  ... 10+ Core
                      │  (primary)      │  │ (peer) │       instances
                      │  • Bot          │  │        │       each 2GB RAM
                      │  • Dashboard    │  │        │       handles ~1K nodes
                      │  • Aggregator   │  └───┬────┘
                      └────────┬────────┘      │
                               │                │
          ┌────────────────────┼────────────────┼──────────────────┐
          ▼                    ▼                ▼                  ▼
     ┌────────┐          ┌────────┐       ┌────────┐        ┌────────┐
     │Sentinel│───10s───▶│Sentinel│───▶   │Sentinel│───▶    │Sentinel│
     │(Node1) │  hb      │(Node2) │       │(Node-N)│        │(10K+)  │
     │CPU+GPU │          │BW-only │       │Storage │        │Any     │
     │ Render │          │Oracle  │       │  DO    │        │Platform│
     └────────┘          └────────┘       └────────┘        └────────┘
```

---

## What is OmegaVPS?

It's a lightweight system that turns scattered VPS instances into a **single resource mesh**.

Every machine runs a **Sentinel** — a tiny binary that reports health, declares what resources it offers (CPU, GPU, bandwidth, storage), and waits for instructions. The **Core** tracks everything and keeps the mesh healthy.

**No Kubernetes. No pods. No containers.** Just nodes contributing to a mesh.

---

## The Big Ideas

### 🧩 Every Node is a Resource

Each VPS declares its **Offering** — what it brings to the mesh:

| Offering | What It Means | Example |
|---|---|---|
| `full` | CPU + RAM + optionally GPU + BW | General purpose VPS |
| `cpu` | Compute only | A cheap CPU box |
| `gpu` | GPU horsepower | ML inference node |
| `bandwidth` | Network throughput | Proxy / CDN node |
| `storage` | Disk capacity | Backup / file server |

### 🗺️ The Reservoir

The Core tracks a **Reservoir** — the combined capacity of every node:

```
Mesh Reservoir
  CPU:    24 cores
  RAM:    64 GB
  Disk:   1,200 GB
  GPU:    2 × RTX 4090 (48 GB VRAM)
  BW:     2,000 GB/mo
  Nodes:  12 (8 alive, 2 crashed, 2 drained)
```

### 🔄 Self-Healing (The Harmonizer)

The Core runs a loop that checks: **"Is the mesh healthy?"**

- Missed 3 heartbeats? → Mark CRASHED → Try auto-revival
- Node overloaded? → Mark OVERLOADED → Optimize it
- Desired count mismatch? → Revive or replace nodes

### 📊 Self-Diagnosis (Trace)

When something breaks:

```
/trace node-3
  → Status: CRASHED (last seen 2 min ago)
  → Offering: cpu (4 cores @ 2.5 GHz)
  → Issues:
    ❌ Node is CRASHED — try /revive node-3
    ❌ Disk was at 95% before crash — consider cleaning up
  → Suggested fix: ssh node-3 'journalctl --vacuum-time=3d'
```

---

## Architecture

### The Sentinel (Node Agent)

A tiny Go binary on every VPS. **< 10 MB RSS, zero dependencies.**

| Sentinel Feature | What It Does |
|---|---|
| Heartbeat | Reports CPU/RAM/Disk/Net every 10s |
| Offering | Declares what resources this node contributes |
| Executor | Runs remote commands (optimize, exec, restart) |
| Vigil | Monitors local health, triggers auto-compact |
| DeathWatch | Detects graceful shutdown vs crash |

### The Core (Control Plane)

The central brain. **Horizontal scaling via peer aggregation.**

| Core Component | Works Like |
|---|---|
| API Server | WebSocket for Sentinels, HTTP for bot/dashboard |
| Reservoir Ledger | Aggregates all node offerings into one resource view |
| Harmonizer | Desired-state controller (keeps mesh healthy) |
| Vigil | Health monitor (detects crashes, alerts) |
| Adapt | Auto-scaling based on CPU/RAM/load |
| Distributor | Routes work to the healthiest node for the job |
| Telegram Bot | One command center for the entire mesh |

### Circuits (Logical Groups)

Group nodes into **Circuits** for specific jobs:

```
web-circuit      → 3 nodes with web serving
ml-circuit      → 2 nodes with GPU offering
storage-circuit → 5 nodes with large disk
```

---

## Quick Start

```bash
# Install The Core (control plane)
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash -s nexus

# Install Sentinel on each VPS
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash

# Configure what each node offers (on the VPS):
export SENTRY_OFFERING="type=gpu,gpu=1:RTX4090:24,cpu=16:3.5,ram=64,disk=500"
export SENTRY_NODE_ID="ml-node-01"
export NEXUS_ADDR="core.omegavps:9090"
sentry_agent
```

---

## The Core Commands (via Telegram)

```
/mesh             — Show mesh health + Reservoir
/nodes            — List all nodes and their offerings
/node <id>        — Show node details
/offer <id> <type> — Set a node's offering type
/reservoir        — Show combined resource pool
/circuits         — List circuits and their nodes
/describe <circuit> — Show full circuit details

/scale <circuit> <N>   — Set desired nodes in a circuit
/adapt <circuit> ...    — Configure auto-scaling
/trace <node>          — Diagnose a node and get fixes

/revive <id>      — Reboot a crashed node
/shutdown <id>    — Graceful shutdown
/exec <id> <cmd>  — Run command on a node
/optimize [circuit] — Auto-compact nodes
```

---

## Privacy Model

No central auth server. No API tokens. Just SSH and a **Weave Seed**:

```
1. Core generates a weave seed
2. Each Sentinel joins using SSH + the seed
3. Curve25519 key exchange → encrypted channel
4. WireGuard tunnels between Sentinels (direct P2P)
5. No central point of trust — like blockchain, but faster
```

**No one can see your mesh. Not us, not your VPS provider, not a third party.**

---

## Platform Support

| Platform | Sentinel | Core |
|---|---|---|
| Linux (any distro) | ✅ | ✅ |
| Windows (7/10/11/Server) | ✅ | ✅ |
| macOS | ✅ | ✅ |
| Oracle Cloud Free Tier | ✅ | ✅ |
| Render.com Free | ✅ | ❌ (too small for DB) |
| Fly.io Free | ✅ | ✅ |
| Raspberry Pi | ✅ | ❌ |
| Any VPS (DO/Linode/Vultr/Hetzner/AWS/GCP) | ✅ | ✅ |

---

## Capacity

| Core Instances | RAM per Instance | Nodes Supported |
|---|---|---|
| 1 | 2 GB | 1,000 |
| 3 | 2 GB each | 3,000 |
| 10 | 2 GB each | 10,000+ |
| 20 | 4 GB each | 50,000+ |

---

## Telemetry Example

```
/mesh
─────────────────────────────────
🟢 8 alive  |  🔴 2 crashed  |  ⚪ 2 unknown

Reservoir:
  CPU:    24 cores
  RAM:    64 GB
  Disk:   1.2 TB
  GPU:    2 × RTX 4090
  BW:     2 TB/mo

Circuits:
  web:      3 alive / 5 desired
  ml:       2 alive / 2 desired (GPU nodes)
  storage:  3 alive / 3 desired
```

---

*No Kubernetes. No pods. No containers. Just nodes contributing to a mesh.*
