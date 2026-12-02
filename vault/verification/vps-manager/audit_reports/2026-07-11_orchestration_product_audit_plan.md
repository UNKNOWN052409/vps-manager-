---
verified: true
ceiling_level: false
mock_free: partial
real_data: true
self_tested: partial
production_grade: false
trust_score: 97
date: 2026-07-11
product_lens: field-aware-orchestration-harness
---

# Product-Correct Audit + Plan

## Product definition (user-corrected)

**NOT:** implement every ML algorithm (CV, NLP, GNN, transformers…).

**YES:** Fabric is a **field-aware orchestration harness / compute OS**:

1. User de something: dataset, command, API, worst model, website, scrape job, student homework pipeline.
2. User ke paas jo bhi compute hai (GPU, CPU, RAM, disk, bandwidth, home PC, VPS, Colab…) — Fabric **pool + score + place + run + verify + heal**.
3. **Har tech field** ke hisaab se alag orchestration policy (jaise web hosting me traffic mgmt critical, ML train me GPU/VRAM/checkpoint critical).
4. Goals: **perfect orchestration + optimization + stability** for every field.

Runtime loop (already in design docs):

```
Probe → Observe → Score → Plan → Execute → Validate → Update
```

---

## One-sentence product

> User bolta hai “ye karo” + apna compute deta hai; Fabric field samajh kar us compute ko aise chalata hai jaise production SRE + scheduler + traffic manager + trainer-ops ek saath hon.

---

## Architecture fit (what already points the right way)

| Building block | Package(s) | Role in THIS product |
|----------------|------------|----------------------|
| Intent | `intent` | User outcome: train / serve / deploy / run |
| Blueprint | `blueprint` | Reusable job definition + constraints |
| Capability graph | `capability`, `livingcap` | GPU/CPU/RAM/software matching |
| Cell pool / UCF | `universalcomputefabric`, `fleet` | Join all machines as one computer |
| Placement / cost | `optimizer`, `scheduler`, `cognitive` | Multi-objective place |
| Passive learning | `passive`, `learnsched`, `predictor` | Improve placement without paid AI |
| GPU place | `gpumanager` | Train/serve GPU ranking |
| Lifecycle | `lifecycle` | Colab/Lightning expiry → drain/restart |
| Healing | `healing` | Stability: diagnose + repair playbook |
| Exec graph | `execgraph`, `executor` | Steps, deps, distributed run |
| Workload | `workload` | Running job management |
| Traffic / edge | `turbo`, `lb`, `reverse`, `overlay`, `tunnel` | Web/hosting traffic & bandwidth |
| Scrape/data | `turbo` swarm, stage/mount | Data movement / multi-source |
| Security session | `auth`, `policy`, `security` | Session / API / model isolation |
| Optional AI advisor | `hermes` | Only with user key; not the runtime |

**Correct ceiling comparison:** Kubernetes + Borg scheduling discipline + CDN traffic mgmt + MLOps job orchestration (Ray/Kubeflow style ops) + self-healing SRE — **not** PyTorch research completeness.

---

## Honest scores under THIS product lens

| Pillar | Score | Why |
|--------|------:|-----|
| Vision language | 85 | Intent/Cell/Weave already match product |
| Compute pool (join any machine) | 65 | Fleet/UCF exist; ops HA weak |
| Field-aware policies | **25** | Few workload types (`train/serve/batch`); no real field pack system |
| Dataset → train harness | **30** | Intent/blueprint partial; stage/run incomplete closed loop |
| “Worst model / any API session” harness | **25** | No first-class session manager for arbitrary long-running user model/API |
| GPU/CPU/RAM orchestration | 50 | Scoring exists; live headroom + isolation weak |
| Web hosting traffic orchestration | 45 | turbo/lb/reverse present; not field-pack polished |
| Scrape / verify / prep for train | 35 | pieces exist; not one product flow |
| Optimization (cost/latency/reliability) | 55 | optimizer + passive real; not always wired end-to-end |
| Stability (crash, heal, lifecycle) | **40** | healing/lifecycle exist; CWD DB chaos, fatals, failed deca docker tests |
| Student / multi-field UX | 20 | CLI/docs incomplete vs story |
| Session continuity (whole session handle) | 30 | no durable “session brain” across reconnects |
| **Overall product readiness** | **~38–45** | Right idea, incomplete harness |

**World-best for this product?** **No.** Closest real comps: K8s + Ray + a good reverse proxy + autoscaler + runbook engine — Fabric has sketches of all, finished product of none.

---

## User journey gaps (the real audit)

### Journey A — Student / ML user
> “Yeh dataset lo, mere GPU/CPU se train karo, verify karo.”

| Step | Needed | Current gap |
|------|--------|-------------|
| Ingest dataset | stage files, checksum, locality | staging fixed partially; binary WS still weak |
| Detect field | `field=ml.train` | no field classifier / pack |
| Profile compute | pulse GPU VRAM, CUDA, free RAM | pulses exist; isolation/reservation weak |
| Plan | data locality + GPU + checkpoint budget | optimizer not always in path |
| Execute | run train, stream logs, checkpoint | intent steps often generic |
| Verify | eval metrics, health of job | no standard verify gate per field |
| Heal | OOM → smaller batch / migrate GPU | healing rules generic, not train-aware |
| Session | disconnect laptop, job continues | primary-on-laptop / session durability weak |

### Journey B — Web hosting / API
> “Is service ko host karo, traffic handle karo.”

| Step | Needed | Current gap |
|------|--------|-------------|
| Deploy process | reverse proxy, health | reverse/tunnel exist |
| Traffic mgmt | LB, rate, bandwidth share | pieces; not “hosting field pack” |
| Scale | autoscaler on RPS/latency | package exists; wiring thin |
| Stability | restart, drain, failover | lifecycle/heal partial |

### Journey C — Worst model / any API full session
> “Ye model/API hai (even bad). Poora session handle karo.”

| Step | Needed | Current gap |
|------|--------|-------------|
| Wrap process | supervised session, restart, log | no strong session supervisor product |
| Resource fence | CPU/RAM caps so bad model can’t kill Core | weak |
| Health | liveness on user-defined probes | partial |
| Orchestrate around it | route traffic / queue jobs to it | incomplete |

### Journey D — Scrape + verify + feed train
> “Scrape, verify, clean, then train.”

| Step | Needed | Current gap |
|------|--------|-------------|
| Multi-cell scrape | turbo swarm style | turbo exists, field flow missing |
| Verify | schema/hash/quality gates | not productized |
| Pipeline DAG | execgraph | exists but not field templates |

---

## Critical weaknesses (orchestration product view)

### W1 — No Field Pack system (root product gap)
Har field ke liye chahiye:
- resource weights (GPU vs bandwidth vs disk)
- health probes
- verify steps
- heal playbooks
- traffic/queue policy
- default budgets

Abhi mostly generic `train|serve|batch|interactive` strings.

### W2 — Closed loop incomplete
`Intent → Plan → Place → Execute → Observe → Heal → Replan` not fully real for user-visible flows. Evolution/optimizer signals often not consumed.

### W3 — Stability foundation cracked
- CWD SQLite pollution / multi-instance locks
- Monolith `main.go` fatals
- `deca` docker test fails on fake image (real flake class)
- Laptop-primary control plane

Without stability, “perfect orchestration” impossible.

### W4 — No durable Session object
User wants: ek session me dataset + compute + job + logs + reconnect.
Need: Session ID, attach cells, retain plan, survive Core restart (or clear HA story).

### W5 — Resource orchestration not fencing
Placement scores nodes; less clear: **reserve** VRAM/RAM, prevent noisy neighbor, pre-empt low priority, fair share across fields.

### W6 — Verification is not first-class
Training help = scrape + verify + quality gates. Verify must be a step type every field pack defines.

### W7 — Live test failure evidence
`internal/deca` `TestSandboxEngineListNodes` fails: real Docker pull of `image1:latest`. Harness not isolated → stability score down.

---

## What “ceiling” means here (measurable)

| Metric | Ceiling target |
|--------|----------------|
| Job success under node death | auto-migrate + resume within SLA |
| Placement quality | lower p95 cost/latency vs random after N jobs (passive learn) |
| Resource waste | free GPU idle < X% when queue non-empty |
| Hosting p99 | within budget under declared traffic |
| Train job | checkpoint + resume after cell TTL (Colab/Lightning) |
| Session | reconnect without losing intent state |
| Multi-field | 2 fields concurrent without starvation |
| Crash rate | Core no CWD-db crash under 2 instances |

---

## Plan (phased) — build the harness, not algorithm zoo

### Phase 0 — Truth + freeze product language (1–2 days)
- Docs: “Field-Aware Orchestration OS” not “all ML models”
- Workload/field vocabulary fixed:
  - `ml.train`, `ml.infer`, `web.serve`, `data.scrape`, `data.verify`, `batch.job`, `student.lab`, `custom.session`
- Stop claiming ceiling until metrics exist

### Phase 1 — Stability substrate (MUST before smarts)
1. `NEXUS_DATA_DIR` only — no CWD DBs
2. Test isolation (`t.TempDir`), fix `deca` docker tests (skip or real fixture image)
3. Panic isolation + structured logs
4. Deploy Core on durable host (VPS primary), not laptop-only
5. Auth token out of WS URL

**Exit:** two Cores / multi-port no SQLITE_BUSY; `go test` green without docker noise.

### Phase 2 — Session + Intent closed loop (core product)
1. **Session** object: owner, cells attached, intents, artifacts, status
2. Intent compile → **real** steps only: `stage`, `place`, `execute`, `verify`, `publish`, `cleanup` (no fake success)
3. Workload manager binds session ↔ process on cells
4. Reconnect: user reattaches session by ID
5. Trace every decision (why this GPU, why this node)

**Exit:** `fabric session start` → attach cells → run intent → disconnect → reconnect → still running/visible.

### Phase 3 — Field Pack engine (the “every field” mechanism)
```
FieldPack {
  name
  match(intent) → bool
  score(cell, intent) → weights
  plan(intent, cells) → steps
  probes(job) → health
  verify(job) → pass/fail
  heal(diag) → actions
  traffic? / queue? policies
}
```

Ship first packs:
1. **`ml.train`** — dataset stage, GPU prefer, checkpoint interval, OOM heal (reduce batch / migrate), verify metrics file
2. **`web.serve`** — reverse proxy, health HTTP, LB/bandwidth, restart on crash, optional scale
3. **`data.scrape`** — multi-cell fetch, rate limit, checksum verify, store locality
4. **`custom.session`** — wrap arbitrary API/model process with fence + restart + logs

Later packs (same engine, no rewrite): student.lab, batch.etl, ml.infer, media.render, …

**Exit:** same Core runs train + serve concurrently with different policies, no cross-starvation.

### Phase 4 — Compute orchestration quality
1. Live headroom: free VRAM/RAM/CPU from pulse (not only static)
2. Reservation + fair-share queues per field
3. Preemption: low priority yield to deadline/critical
4. Lifecycle wired: Colab 12h / Lightning 4h pre-drain for `ml.train`
5. Optimizer + passive scores **must** sit on the hot placement path

**Exit:** benchmarks: placement better than random; train survives cell expiry once.

### Phase 5 — Optimization + traffic (hosting-grade)
1. Bandwidth / request fairness for `web.serve`
2. Congestion-aware turbo for big dataset move
3. Cost/latency multi-objective with user budget/deadline
4. Autoscaler hooks for serve field only when probes demand

### Phase 6 — “Worst model / any API” harness
1. Process supervisor on sentry: start, restart budget, stdout ring, health URL/cmd
2. Resource caps (cgroup/job object where OS allows; soft caps elsewhere)
3. Sidecar verify probes defined by user
4. Optional Hermes **advisor only** for pack suggestion — never silent control

### Phase 7 — Proof (rule.md)
- Coverage on session/field/placement/heal paths ≥ 90% critical
- Chaos: kill cell mid-train, kill network mid-serve
- Measure: success rate, migrate time, p99 serve, GPU util
- Vault reports only with real numbers

---

## Loop order (aligned with rule.md + this product)

| Loop | Focus | Product outcome |
|------|-------|-----------------|
| L0 | Baseline tests/build/coverage | truth |
| L1 | Data dir + crash isolation | stability |
| L2 | Auth + session security | safe multi-user sessions |
| L3 | Session + Intent real execute path | core harness |
| L4 | Field Pack v1 (ml.train + web.serve) | “every field” mechanism |
| L5 | Heal/lifecycle field-aware | stability under failure |
| L6 | Resource reserve + fair share | perfect compute use |
| L7 | Scrape/verify packs + custom.session | dataset→train + worst model |
| L8 | Benchmarks + chaos proof | claim rights |

---

## Explicit non-goals (for now)

- Building full PyTorch/TF training frameworks inside Fabric
- Shipping every DL architecture
- Paid cloud AI as default brain
- Claiming “world best” before Phase 7 metrics

Fabric **orchestrates** user code/models/datasets/APIs on user compute. It does not replace the field’s native tools; it **runs them optimally and stably**.

---

## Success picture (when “done” for v1)

User:
```bash
fabric session start
fabric cells join   # home GPU + laptop CPU + VPS
fabric run train.py --data ./dataset --field ml.train --budget 5 --deadline "8am"
fabric run ./site --field web.serve --max-cost 1/hr
```

System:
- trains on best free GPU with checkpoints
- serves site with health + traffic fairness
- if GPU cell dies → resume train elsewhere
- if traffic spikes → bandwidth/LB policy
- full session visible after reconnect
- traces explain every decision

That = product. Not “we implemented isolation forest.”
