# Fabric by Fancide — Vision

> **The operating system for internet-scale compute.**

Fabric by Fancide turns scattered compute into one programmable runtime. A user can
bring Render, Zo Computer, a home PC, Raspberry Pi, Google Colab, Kaggle, AWS Spot,
Azure, or an old laptop. Fabric discovers what each surface can do and creates a live
capability graph.

The user should not think about providers, IPs, regions, SSH, containers, schedulers,
or infrastructure primitives. The user should express an outcome:

```bash
fabric run train.py --budget 8 --deadline "8 AM"
```

Fabric decides where, how, and when to execute.

---

## Core Abstraction

```
Resources
   ↓
Capability Graph
   ↓
Intent
   ↓
Execution
```

That is the product. Not manual server control. Not provider dashboards. Not legacy
orchestration vocabulary. Fabric is the layer above those systems.

---

## Product Language

| Fabric term | Meaning |
|---|---|
| **Fabric** | The full universal compute environment |
| **Core** | The control brain and invite gate |
| **Cell** | Any joined compute surface |
| **Weave** | A trusted set of Cells |
| **Reservoir** | Pooled resources across a Weave |
| **Pulse** | Live health and capability signal from a Cell |
| **Intent** | Desired outcome plus constraints |
| **Blueprint** | Reusable work definition |
| **Thread** | Running execution created from an Intent |
| **Trace** | Explanation of placement, execution, recovery, and result |

---

## Example User Story

Tomorrow I have:

- Render
- Zo Computer
- Home PC
- Raspberry Pi
- Google Colab
- Kaggle
- AWS Spot
- Azure
- Old laptop

I install one binary. Fabric discovers everything automatically. Then I type:

```bash
fabric run train.py
```

I never mention provider, IP, region, SSH, Docker, scheduler, or runtime details.

---

## Capability Discovery

Each Cell emits a Pulse:

```json
{
  "cell": "cell-home-4090",
  "cpu": 16,
  "ram_gb": 64,
  "gpu": "RTX 4090",
  "vram_gb": 24,
  "disk_gb": 900,
  "bandwidth_gb": 5000,
  "capabilities": ["python", "cuda", "notebook", "web"],
  "cost_per_hour": 0.0
}
```

The Core builds the live capability graph and solves Intents against it with the
passive decision engine: scripts, probes, heuristics, bounded statistics, and
replayable traces. Hermes/LLM assistance is optional and user-permissioned only.

---

## Intent Examples

```bash
fabric run train.py --budget 8 --deadline "8 AM"
fabric open notebook --gpu best --max-cost 2/hr
fabric publish api ./server --latency low
fabric backup ./data --durability high
```

Fabric turns each Intent into a Thread and records a Trace explaining every decision.

---

## Security Direction

- Signed invite claims
- No credentials embedded in invite codes
- One-time invite redemption
- Persistent redeemed-invite ledger
- Fresh recovery invite minted after join
- Policy per Weave and role
- Audit Trace for execution decisions

---

## Roadmap

### Foundation

- [x] Core + Cell outbound connection
- [x] Live Pulse reporting
- [x] Remote execution path
- [x] Signed invite redemption
- [x] Repo-less join through Core-served installer
- [x] Recovery invite for wipe-prone platforms

### Fabric Layer

- [ ] `fabric run` Intent CLI
- [ ] Passive decision engine and traceable scoring
- [ ] Capability graph scoring
- [ ] Budget/deadline planner
- [ ] File staging and output collection
- [ ] Trace UI explaining placement and recovery
- [ ] Policy/RBAC per Weave

### Compute OS Layer

- [ ] Blueprint registry
- [ ] Notebook launch and migration
- [ ] GPU-aware training execution
- [ ] Data locality planner
- [ ] Multi-provider cost optimizer
- [ ] Pluggable runtime adapters for existing systems

---

## Brand Promise

Fabric by Fancide is not a provider dashboard and not a clone of legacy orchestration
systems. It is an intent-driven compute OS that can use those systems as substrates.

**Final line:** Fabric by Fancide — the operating system for internet-scale compute.
