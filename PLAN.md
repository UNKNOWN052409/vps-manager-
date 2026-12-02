<!-- /autoplan restore point: ~/.gstack/projects/vps-manager/master-autoplan-restore-20260715-153932.md -->
# Fabric by Fancide — Execution Plan

## 1. Product Direction

Fabric by Fancide is a **Universal Compute OS**.

The product should be understood as an intent-driven runtime for all available compute,
not as a server manager. The user brings any compute surface, Fabric discovers its
capabilities, and the user expresses the desired outcome.

```bash
fabric run train.py --budget 8 --deadline "8 AM"
```

The runtime decides placement, execution, recovery, and output collection.

---

## 2. North-Star Abstraction

```
Resources
   ↓
Capability Graph
   ↓
Passive Decision Engine
   ↓
Intent
   ↓
Execution
   ↓
Trace + Passive Update
```

Everything in the system should move toward this model.

Runtime rule: Fabric is passive-intelligence native. It uses scripts, probes,
heuristics, bounded statistics, EWMA, and replayable decision traces. AI/LLM support
is optional through Hermes only when the user supplies an API key and grants explicit
permission. No key means no AI path.

---

## 3. Vocabulary

| Term | Definition |
|---|---|
| **Core** | Control brain, invite gate, state, capability graph, execution broker |
| **Cell** | Joined compute surface |
| **Weave** | Trusted group of Cells |
| **Reservoir** | Pooled resources across a Weave |
| **Pulse** | Live capability/health signal from a Cell |
| **Intent** | Desired outcome plus constraints |
| **Blueprint** | Reusable work definition |
| **Thread** | Active execution |
| **Trace** | Auditable explanation of runtime choices |

Compatibility note: internal package names and legacy command names can remain until a
safe migration is planned, but product-facing language should use Fabric vocabulary.

---

## 4. Current Architecture

```
┌──────────────────────────────────────────────────────────────┐
│                            CORE                               │
│                                                              │
│  Invite Gate  →  Weave State  →  Capability Graph             │
│       ↓              ↓               ↓                       │
│  Auth/Policy  →  Reservoir     →  Intent Resolver             │
│                                      ↓                       │
│                              Execution Broker                 │
└──────────────────────────────┬───────────────────────────────┘
                               │ outbound HTTPS/WebSocket
         ┌─────────────────────┼────────────────────┐
         │                     │                    │
   ┌─────▼─────┐         ┌─────▼─────┐        ┌─────▼─────┐
   │   Cell    │         │   Cell    │        │   Cell    │
   │  Render   │         │ Home PC   │        │ Notebook  │
   │ Pulse+Run │         │ Pulse+Run │        │ Pulse+Run │
   └───────────┘         └───────────┘        └───────────┘
```

---

## 5. Implemented Foundation

- Core server with HTTP/WebSocket transport
- Cell agent connection and Pulse reporting
- CLI/TUI for connected compute
- Remote command execution
- Signed invite codes
- Invite payloads without embedded join credentials
- One-time invite redemption
- Persistent redeemed-invite ledger
- Core-served repo-less join installer
- Recovery invite minted after redemption
- Startup recovery path for wipe-prone platforms

---

## 6. Security Plan

### Verified Done

- Invites are signed claims
- Unsigned invites rejected
- Legacy credential-bearing invites rejected
- Join token is returned only during redemption
- Redeemed invite IDs persist on disk
- Core refuses to run without authentication token
- Role-based permissions data model for Weaves
- Signed release local build script creates binaries and checksums (`scripts/release.sh`)

### Partial / Not Done Under `rule.md`

- Command policy per role exists; guest deny precedence is fixed; session bearer-token requests bind to user labels/roles; role/cell policy edits persist. Remaining gap: full non-admin API E2E.
- Per-Cell command allowlists exist in the enforcer and persist in SQLite; still need running-Core E2E before production claims.
- Invite max-use and scoped per-invite slot capabilities are persisted/enforced with tests. Remaining gap: multi-Core/cluster redemption verification if horizontally scaled.
- Audit Trace exists for intent execution path, but not every execution/control-plane action.
- GitHub release signing exists as workflow intent, but GPG key import/signature artifact naming must be verified before claiming complete.

---

## 7. Intent Runtime Roadmap

### Phase A — Capability Graph

- Normalize Pulse data into capability records
- Track CPU/RAM/GPU/disk/network/cost/locality
- Score Cells by fit, cost, speed, and reliability
- Store passive observation history for each Cell
- Expose `fabric inspect reservoir`

### Phase B — Intent CLI

```bash
fabric run train.py
fabric run train.py --budget 8 --deadline "8 AM"
fabric open notebook --gpu best
fabric publish api ./server --latency low
```

Required pieces:

- Intent parser
- Constraint model
- Planner
- Execution broker
- Output collector
- Trace writer

### Phase C — Blueprints

```yaml
name: llama-finetune
entry: train.py
constraints:
  budget_usd: 8
  deadline: "8 AM"
  gpu: preferred
  min_vram_gb: 16
outputs:
  - ./runs/latest
```

### Phase D — Trace UI

Trace should answer:

- Why was this Cell selected?
- What alternatives existed?
- What did it cost?
- What failed?
- How did Fabric recover?
- Where are the outputs?

---

## 8. Product Rule

Do not describe Fabric by Fancide as a variant of any legacy orchestration category.

Correct positioning:

> **Fabric by Fancide is the operating system for internet-scale compute.**

Existing systems can be substrates or adapters. Fabric is the intent layer above them.
