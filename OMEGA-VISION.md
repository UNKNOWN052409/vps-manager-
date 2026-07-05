# OmegaVPS — The Distributed Resource Mesh

> **Every machine contributes. The mesh orchestrates. You control it all from one terminal.**

---

## The Core Idea

Instead of managing 20 VPS individually, **pool them into a single resource mesh**.
Each VPS declares what it offers — CPU, GPU, bandwidth, storage — and the system
uses those resources as one unified pool.

Like pooling computers for a render farm, except it works across **any provider,
any tier, any OS** — Oracle Free, Render, DigitalOcean, your home PC, a Raspberry Pi.
Keep them alive, healthy, and connected. Diagnose problems. Adapt automatically.

**No Kubernetes. No pods. No containers. Just nodes contributing to a mesh.**

---

## Naming (Professional, Unique, Doesn't Exist Elsewhere)

| Concept | Old Name | New Name | Why |
|---|---|---|---|
| The whole system | VPS Manager | **The Mesh** | Interconnected fabric of nodes |
| One machine | VPS / Pod | **A Node** | Simple, universal |
| Node agent | Sentry Agent | **Sentinel** | Keeps watch, reports, executes |
| Control plane | Nexus | **The Core** | Central intelligence |
| Group of nodes | Group / Namespace | **A Circuit** | Nodes working together in a loop |
| Resource capability | — | **An Offering** | What a node contributes |
| Pooled resources | — | **The Reservoir** | Combined capacity of all nodes |
| Node-to-node links | — | **The Weave** | Encrypted mesh connections |
| Desired state | Desired Replicas | **Blueprint** | Design for what the mesh should be |
| Self-healing loop | Reconciler | **Harmonizer** | Keeps actual → blueprint aligned |
| Auto-scaling | AutoScaler | **Adapt** | Grows/shrinks based on demand |
| Load balancer | LB | **Distributor** | Routes work to right nodes |
| Health check | Heartbeat monitor | **Vigil** | Always watching |
| Capacity | — | **Headroom** | Available resource slack |
| Diagnosis | — | **Trace** | Follow the problem to its root |

---

## Architecture: The Resource Mesh

```
                        ┌─────────────────────┐
                        │     THE CORE         │
                        │  (Control Plane)     │
                        │                      │
                        │  • Harmonizer        │
                        │  • Adapt             │
                        │  • Vigil             │
                        │  • Distributor       │
                        │  • Blueprint Store   │
                        │  • Reservoir Ledger  │
                        └──────────┬───────────┘
                                   │
               ┌───────────────────┼───────────────────┐
               │                   │                   │
          ┌────▼────┐        ┌────▼────┐        ┌────▼────┐
          │Sentinel │◄──────►│Sentinel │◄──────►│Sentinel │
          │(Node-1) │ Weave  │(Node-2) │ Weave  │(Node-N) │
          │         │  mesh  │         │  mesh  │         │
          ├─────────┤        ├─────────┤        ├─────────┤
          │Offers:  │        │Offers:  │        │Offers:  │
          │  CPU    │        │  GPU    │        │  BW     │
          │  RAM    │        │  RAM    │        │  STOR   │
          │  STOR   │        │  STOR   │        │         │
          ├─────────┤        ├─────────┤        ├─────────┤
          │Provider:│        │Provider:│        │Provider:│
          │ Render  │        │ Oracle  │        │  DO     │
          └─────────┘        └─────────┘        └─────────┘
```

### How It Works

1. **Each Node runs a Sentinel** — a tiny binary that:
   - Connects to The Core via a lightweight encrypted channel
   - Declares its **Offering** (CPU cores, GPU model, bandwidth, storage)
   - Reports health every 10s (heartbeat)
   - Accepts work via The Core

2. **The Core tracks the Reservoir** — a live ledger of:
   - Total available CPU (cores × GHz)
   - Total available GPU (model × VRAM)
   - Total available bandwidth
   - Total available storage
   - Per-node: what's in use vs free

3. **Circuits** are logical groupings of nodes for specific purposes:
   - `web-circuit` → 3 nodes with web serving capability
   - `ml-circuit` → 2 nodes with GPU
   - `storage-circuit` → 5 nodes with large disk

4. **The Weave** is an encrypted mesh between Sentinels:
   - Nodes discover each other via The Core
   - Direct WireGuard/SSH tunnels between nodes
   - No central proxy for node-to-node traffic

---

## Node Offering (What Each VPS Contributes)

Every node declares its **Offering** — what resources it brings to the mesh.
The user can restrict what a node offers:

```
Offering:
  CPU:    4 cores @ 2.5 GHz     ← full compute
  GPU:    RTX 4090 24GB         ← optional
  RAM:    16 GB                 ← system memory
  Disk:   100 GB SSD            ← storage
  BW:     unmetered @ 1 Gbps    ← bandwidth
  TYPE:   full                  ← "full" | "cpu-only" | "gpu-only" | "bandwidth" | "storage"
```

**Scenarios:**

```
Node A (Render free)      Node B (Oracle free)     Node C (Home PC)
────────────────────      ────────────────────     ────────────────────
Offering:                 Offering:                Offering:
  TYPE: bandwidth-only       TYPE: cpu-only           TYPE: gpu-only
  BW: 512 GB/mo             CPU: 4 cores             GPU: RTX 3070 8GB
  STOR: 50 GB               RAM: 24 GB               RAM: 32 GB
                              STOR: 200 GB

Combined Reservoir:
  CPU:    4 cores
  GPU:    RTX 3070 8GB
  RAM:    56 GB
  STOR:   250 GB
  BW:     512 GB/mo
```

---

## Privacy — Like Blockchain, But Faster

No central auth server. No API tokens needed for the mesh.

```
1. Admin generates a mesh key on The Core:
   $ omegavps mesh init          → outputs a one-time "weave seed"

2. Each Sentinel connects via SSH with the weave seed:
   $ ssh user@vps-ip 'curl -fsSL https://get.omegavps.dev | bash -s join <weave-seed>'
   
3. The weave seed establishes a Noise Protocol encrypted channel:
   - Curve25519 key exchange (like WireGuard)
   - AES-256-GCM encrypted node-to-core communication
   - Node-to-node tunnels via WireGuard (kernel, zero-overhead)
   
4. No central database of nodes — The Core keeps a CRDT state:
   - Each node has its state
   - Nodes can verify each other's offerings
   - Mesh health is gossiped, not polled
```

This gives **blockchain-grade privacy** (no central trust, encrypted everything)
with **sub-millisecond latency** (direct WireGuard tunnels, no consensus overhead).

---

## The Harmonizer (Desired State Controller)

Like a ReplicaSet in spirit, but with resource awareness:

```
Blueprint "web-circuit":
  3 nodes × (CPU: 2 cores, RAM: 4 GB)
  → Harmonizer finds 3 nodes with ≥ 2 free cores + 4 GB free RAM
  → If a node crashes, Harmonizer picks another with matching headroom
  → If no node has headroom, it alerts: "need more CPU in the mesh"
```

---

## The Distributor (Resource-Aware Load Balancer)

Instead of round-robin, the Distributor routes work based on **current headroom**:

```
Request: "run this ML inference"
  → Distributor checks Reservoir for nodes with GPU offering + free VRAM
  → Routes to best-fit node
  → If no GPU available, falls back to CPU node

Request: "serve this video"
  → Distributor checks for nodes with bandwidth offering
  → Routes to node with most headroom
```

---

## Trace (Self-Diagnosis)

When something breaks, the user runs `Trace`:

```
$ omegavps trace node-3
  → Shows:
    - Last 10 heartbeats (timing, metrics)
    - Offering status (what it declared vs what's actually available)
    - Weave connections (which nodes it's connected to)
    - Recent errors (resource exhaustion, connection drops)
    - Suggested fix: "Node-3 is out of disk. Run: ssh node-3 'docker system prune'"
```

---

## Implementation Plan

### Phase 1 — Resource Mesh Foundation
- [ ] Add **Offering** declaration to Sentinel (CPU/GPU/RAM/Disk/BW/Type)
- [ ] Add **Reservoir** tracking to Core (aggregate all offerings)
- [ ] Add **Offering-based routing** to Distributor
- [ ] Add **Weave seed** generation and mesh setup
- [ ] Add **`/offer`** command to set per-node offering type
- [ ] Replace all "group" terminology with "circuit"

### Phase 2 — Privacy & Mesh Networking
- [ ] WireGuard tunnel setup between Sentinels
- [ ] Noise Protocol for Core↔Sentinel
- [ ] CRDT-based mesh state
- [ ] No-auth SSH setup

### Phase 3 — Trace & Self-Diagnosis
- [ ] `/trace` command in Telegram bot
- [ ] Error suggestion engine
- [ ] Historical state replay

---

## Command Reference (New Naming)

```
/mesh             → Show mesh health (Reservoir + node count)
/circuits         → List all circuits and their nodes
/circuit create   → Create a new circuit with blueprint
/nodes            → List all nodes and their offerings
/node <id>        → Show node details + trace
/offer <id> <type> → Set node offering type (full, cpu, gpu, bw, storage)
/distribute       → Show how Distributor is routing work
/adapt <circuit>  → Show Adapt status (auto-scaling)
/blueprint <c>    → Show desired blueprint for a circuit
/trace <node>     → Run diagnosis on a node
/vigil            → Show health status
/harmonize        → Trigger manual harmonization (reconcile)
```

---

*No Kubernetes. No pods. No containers. Just nodes contributing to a mesh.*
