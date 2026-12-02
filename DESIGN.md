# Fabric by Fancide — Universal Compute OS

## Positioning

Fabric by Fancide is **the operating system for internet-scale compute**.

It does not ask users to think in providers, machines, SSH, IPs, regions, clusters,
containers, or orchestration primitives. The user states an **Intent**:

```bash
fabric run train.py --budget 8 --deadline "8 AM"
```

Fabric discovers the available capability graph, selects the right resources, moves
work to the right place, executes it, observes it, recovers it, and returns the result.

The product category is **Universal Compute OS**: a runtime layer above every
compute source you can reach — cloud servers, managed sandboxes, home machines,
laptops, Raspberry Pis, research notebooks, spot instances, and future AI runtimes.

---

## Core Thesis

The internet already contains enormous idle compute. The missing layer is a universal
runtime that can turn that scattered capacity into one programmable computer.

Fabric creates that layer.

```
Resources
   ↓
Capability Graph
   ↓
Intent
   ↓
Execution
```

This is the central abstraction shift:

- Old model: pick machine → connect → configure → schedule → monitor
- Fabric model: declare outcome → runtime resolves everything else

---

## Product Vocabulary

Fabric owns its own language. These words are intentionally not borrowed from legacy
orchestration systems.

| Term | Meaning |
|---|---|
| **Fabric** | The whole universal compute environment |
| **Cell** | Any joined compute surface: server, laptop, sandbox, notebook, GPU host, edge device |
| **Weave** | A trusted collection of Cells that can execute Intents together |
| **Reservoir** | The pooled CPU, RAM, GPU, disk, bandwidth, and locality capacity exposed by a Weave |
| **Pulse** | A live health/capability signal emitted by each Cell |
| **Core** | The control brain that verifies invites, tracks capability, brokers execution, and coordinates recovery |
| **Blueprint** | A reusable description of desired work, constraints, files, secrets, and outputs |
| **Intent** | A user request expressed as an outcome plus constraints |
| **Thread** | A running execution derived from an Intent |
| **Trace** | The audit trail of why Fabric chose a resource and what happened during execution |

Internal code may still contain legacy terms for compatibility, but all product-facing
language should use Fabric vocabulary.

---

## User Experience Goal

The user should never need to say:

- provider
- VPS
- IP
- SSH
- region
- cluster
- scheduler
- Docker
- low-level runtime categories

The user should be able to say:

```bash
fabric run train.py
fabric run "fine tune llama" --budget 8 --deadline "8 AM"
fabric open notebook --gpu best --max-cost 2/hr
fabric publish api ./server --latency low
fabric backup ./data --durability high
```

Fabric translates that Intent into a plan using the live capability graph.

---

## Architecture

```
┌──────────────────────────────────────────────────────────────┐
│                         CORE                                  │
│                                                              │
│  ┌──────────────┐  ┌────────────────┐  ┌──────────────────┐ │
│  │ Invite Gate  │  │ Capability Map │  │ Intent Resolver  │ │
│  │ signed join  │  │ live Pulses    │  │ budget/deadline  │ │
│  └──────┬───────┘  └───────┬────────┘  └────────┬─────────┘ │
│         │                  │                    │           │
│  ┌──────▼───────┐  ┌───────▼────────┐  ┌────────▼─────────┐ │
│  │ Weave State  │  │ Reservoir      │  │ Execution Broker │ │
│  │ membership   │  │ pooled capacity│  │ command/workload │ │
│  └──────┬───────┘  └───────┬────────┘  └────────┬─────────┘ │
│         │                  │                    │           │
│  ┌──────▼──────────────────▼────────────────────▼─────────┐ │
│  │ Trace + Recovery + Policy                               │ │
│  └─────────────────────────────────────────────────────────┘ │
└──────────────────────────────┬───────────────────────────────┘
                               │ outbound WebSocket / HTTPS
        ┌──────────────────────┼──────────────────────┐
        │                      │                      │
┌───────▼──────┐       ┌───────▼──────┐       ┌───────▼──────┐
│ Cell         │       │ Cell         │       │ Cell         │
│ Render       │       │ Home PC      │       │ Colab/Kaggle │
│ Pulse + Exec │       │ Pulse + Exec │       │ Pulse + Exec │
└──────────────┘       └──────────────┘       └──────────────┘
```

---

## Capability Graph

Every Cell advertises capability, not identity. Fabric cares less about “where is the
machine?” and more about “what can it do right now?”

Example Pulse data:

```json
{
  "cell_id": "cell-a1f9",
  "cpu_cores": 8,
  "ram_gb": 32,
  "gpu": { "count": 1, "model": "RTX 4090", "vram_gb": 24 },
  "disk_gb": 900,
  "bandwidth_gb": 5000,
  "latency_ms": { "us-west": 22, "eu": 140 },
  "cost_per_hour": 0.42,
  "capabilities": ["python", "cuda", "docker", "notebook", "web"],
  "policy": { "max_budget": 10, "allowed_work": ["training", "batch", "web"] }
}
```

The Core turns Pulses into a capability graph. Intents are solved against that graph.

---

## Intent Resolution

An Intent is an outcome plus constraints.

```yaml
intent: train
entry: train.py
constraints:
  budget_usd: 8
  deadline: "2026-07-06T08:00:00"
  gpu: preferred
  min_vram_gb: 16
  checkpoint: true
outputs:
  - ./runs/latest
```

The resolver decides:

1. Which Cells are eligible
2. Whether to split or colocate work
3. What data must move
4. What command/env must run
5. How to monitor progress
6. When to fail over
7. Where outputs should land

The user does not choose a provider unless they explicitly want to.

---

## Security Model

Fabric invite codes are signed claims, not credentials.

Invite format:

```text
ovps1.<base64url(claim)>.<base64url(hmac_sha256(claim))>
```

Claim fields:

```text
nexus=<core-address>|group=<weave>|role=<role>|expires=<unix>|uid=<random>
```

Important properties:

- No join token is embedded in the invite.
- Unsigned invites are rejected.
- Token-bearing legacy invites are rejected.
- Invite redemption is one-time.
- Redeemed invite IDs are persisted by the Core.
- The join token is returned only during redemption over the Core connection.
- A fresh recovery invite is minted for provider reset scenarios.

---

## Recovery Model

Some platforms wipe local disk periodically. Fabric handles this by separating three
things:

1. **Runtime credentials** — stored locally for normal reboot recovery
2. **One-time join invite** — consumed during initial join
3. **Recovery invite** — minted by the Core after redemption and stored in provider startup/user-data

Normal reboot uses local credentials. Full wipe uses provider startup command with the
unused recovery invite.

```bash
curl -fsSL https://core.example.com/i/ovps1... | bash
```

After recovery, the Core mints a new recovery invite, so the system rolls forward.

---

## Execution Roadmap

### Current Foundation

- Cells connect outbound over WebSocket/HTTPS
- Core tracks live Pulses
- CLI/TUI can list connected compute and execute commands
- Signed invite redemption flow
- Repo-less join via Core-served installer
- Recovery invite path for wipe-prone platforms

### Next Layer

- Intent CLI: `fabric run`, `fabric train`, `fabric notebook`
- Capability scoring engine
- Budget/deadline planner
- File staging and output collection
- Policy/RBAC per Weave
- Trace view explaining execution decisions

---

## Brand Rule

Position Fabric as a new category: an intent-driven operating layer for internet-scale compute.

Correct framing:

> Fabric by Fancide is the operating system for internet-scale compute.

It coordinates servers, notebooks, AI runtimes, and future compute substrates from
above them as an intent-driven compute fabric.
