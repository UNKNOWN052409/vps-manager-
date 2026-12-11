# OMEGAVPS — full mission TODO

**Overall status: INCOMPLETE.** This checklist covers the original mission, not
just the current repair batch. A checked task needs linked evidence. A phase is
not complete merely because code exists, a report was written, or one test passed.

## Verification contract — “verified slop”

For every implemented capability, require a source-bound execution receipt, a
meaningful assertion, an adverse case, and an independent acceptance decision.
Where practical, show the assertion failing against the inherited implementation.
Keep missing, stale, failed, simulated and real-infrastructure evidence separate.
Do not relax authentication, isolation, source-integrity or durability checks to
make a result green. Unsupported claims remain UNKNOWN or BLOCKED.

## Now — close the rejected checks

- [ ] V01 Diagnose and repair the fleet SQLite failure without hiding persistence errors.
- [ ] V02 Stop platform/bootstrap tests from mutating the frozen source tree.
- [ ] V03 Repair storage request fixtures and initial-heartbeat integration; retain authentication.
- [ ] V04 Include the exact architecture registration file in the staged source.
- [ ] V05 Preserve the revised sources and run one fresh, bounded cluster cohort.
- [ ] V06 Compare broken and repaired behavior; keep all previous failed receipts.
- [ ] V07 Exercise the actual Nexus/Sentry journey with the full isolation contract.
- [ ] V08 Independently accept the returned receipts; record every unclosed gate.
- [ ] V09 Advance an actual fabric capability with a negative control and end-to-end evidence.

## Phase 1 — repository preservation [PARTIAL]

- [x] Preserve inherited tracked changes and selected untracked source before the first repair. [Baseline](mission-20261208/baseline/manifest.json)
- [x] Fetch authorized origin refs without reset or merge; the observed HEADs matched. [Delivery](mission-20261208/DELIVERY.md)
- [ ] Verify full recoverability of selected source changes against immutable source hashes.
- [ ] Inventory deployment state, user data, registrations and backup/restore boundaries without exposing secrets.

## Phase 2 — parallel forensic inventory [PARTIAL]

- [x] Trace bounded security, telemetry and execution surfaces. [Scopes](mission-20261208/claims-and-components.json)
- [ ] Enumerate every relevant current source/configuration/script/dependency and assign an owner and purpose.
- [ ] Establish runtime reachability, dependents, implementation status and test coverage for each component.
- [ ] Resolve unknown-purpose and duplicate components before proposing deletion.
- [ ] Record the exact examined/total denominator; hashing and lexical scans do not count as semantic review.

## Phase 3 — historical claim verification [OPEN]

- [ ] Reconcile historical claim IDs with current source and runnable behavior.
- [ ] Reproduce, measure and attempt to falsify each measurable claim in scope.
- [ ] Complete the outstanding historical claims; prior ledger provenance is not fresh verification of 933 behaviors.
- [ ] Publish verified/partial/contradicted/mock/simulated/failed/blocked counts with matching denominators.

## Phase 4 — fake-success detection [PARTIAL]

- [ ] Trace reachable command acknowledgements, completion events, status and metrics—not keywords alone.
- [ ] Register every confirmed production mock and replace it or expose an honest unsupported state.
- [ ] Keep simulations in explicit test-only environments.
- [ ] Add regression gates that fail on synthetic production success and swallowed errors.

## Phase 5 — security remediation [PARTIAL]

- [ ] Verify enrollment, persistent machine identity, authorization, tenant scope, revocation and reconnect boundaries.
- [ ] Resolve shared-storage credential/tenant isolation requirements.
- [ ] Validate command/result origin, cancellation, path confinement and hostile-input failures.
- [ ] Establish independently verified compiler/dependency provenance.
- [ ] Verify real deployment configuration; safe source does not attest an old running binary.

## Phase 6 — real implementation replacement [OPEN]

- [ ] Replace reachable production placeholders with real supported execution or explicit failure.
- [ ] Implement and verify resource discovery, contribution, reservation, leasing, quotas and withdrawal.
- [ ] Prove actual replica byte transfer, integrity, durable acknowledgement, recovery and accounting.
- [ ] Distinguish configured/advertised resources from measured eligible capacity; avoid double counting.

## Phase 7 — broken and unwired feature repair [PARTIAL]

- [x] Repair caller deadline truncation with fixed-versus-inherited regression evidence. [Acceptance](mission-20261208/final-acceptance.json)
- [ ] Close the fleet, storage and source-mutating test/integration failures in V01–V08.
- [ ] Trace CLI, API, dashboard and authorized SSH paths to real backend operations.
- [ ] Verify disconnected nodes, task retries, duplicate prevention and checkpoint recovery.

## Phase 8 — streaming telemetry [PARTIAL]

- [x] Repair collection timestamp rejuvenation with fixed-versus-inherited evidence. [Acceptance](mission-20261208/final-acceptance.json)
- [ ] Verify CPU steal/quota/throttle/pressure and workload-specific effective capacity.
- [ ] Verify memory, swap, I/O, goodput, RTT/jitter/loss and thermal capability boundaries.
- [ ] Require source, timestamp, unit, freshness, method and scope per supported metric.
- [ ] Prove stale/disconnected invalidation, incremental streaming, bounded queues and backpressure.

## Phase 9 — independent real-world verification [BLOCKED/PARTIAL]

- [ ] Complete an actual application journey under the strict isolation contract.
- [ ] Run black-box authenticated multi-node work, data transfer and failure/reconnect cases.
- [ ] Separate same-host processes, containers, emulation and independently established failure domains.
- [ ] Validate critical invariants with properties, fault injection, fuzzing and mutation controls.
- [ ] Resolve rejected or missing receipts; never infer a pass from command exit alone.

## Phase 10 — performance profiling [OPEN]

- [ ] Establish representative useful-work baselines before optimizing.
- [ ] Measure p50/p95/p99, throughput, CPU, RAM, goodput, scheduling overhead and recovery time.
- [ ] Measure coordination overhead and swarm speedup against an equivalent serial control.
- [ ] Respect measured node budgets, shared bottlenecks, hidden quotas and provider/API limits.

## Phase 11 — competing architecture prototypes [PARTIAL]

- [x] Document three existing executable hypotheses, predictions, limitations and prior art. [Architecture](mission-20261208/architecture.json)
- [ ] Revalidate current prototype source and preregister a meaningful application workload.
- [ ] Compare CPU chunking, compute-near-memory and transfer/locality strategies within actual permissions.
- [ ] State hardware/cgroup/kernel/hypervisor boundaries without claiming remote SMP or motherboard-speed WAN RAM.

## Phase 12 — comparative experiments [OPEN]

- [ ] Run fresh source-pinned, rotated architecture comparisons with negative/fault controls.
- [ ] Add transfer/locality ablations and an optimized serial/application baseline.
- [ ] Reject invalid outputs, unbounded retries, missing cleanup and unproved topology claims.
- [ ] Apply preregistered acceptance and tiebreak rules; retain an honest no-winner outcome.

## Phase 13 — integrate the verified winner [NOT STARTED]

- [ ] Select an architecture only after the experiment gate passes.
- [ ] Integrate incrementally through existing runtime/scheduler interfaces.
- [ ] Preserve useful functionality, security boundaries, cancellation and rollback behavior.
- [ ] Prove locality, effective completed work and failure recovery in the integrated path.

## Phase 14 — regression and production validation [NOT COMPLETE]

- [ ] Run current-source build, unit, race, integration, property, fuzz, fault and security cohorts.
- [ ] Validate authorized onboarding, startup/OOM recovery, failover, revocation and workload replacement.
- [ ] Run representative long-duration stability and progressively larger real-node trials.
- [ ] Verify backup/restore, rollout/rollback, secrets, quotas and operational observability.
- [ ] Obtain explicit approval before production rollout; never bypass provider suspension, billing or isolation.
- [ ] Publish final source, reproducible evidence, deployment instructions and remaining blockers.

## Standing constraints

No blind rewrite, no overwriting inherited changes, no ambiguous deletion, no
invented agent/core count, no fake completion. Full builds/tests/hash scans and
parallel computation run on the authorized cluster. Windows filesystem/GUI
contracts stay local. A failed offload is retained and is not loop-retried.

The live execution ledger is `mission-20261208-next/tasks.json`. The original
milestone remains preserved in `mission-20261208/`; new results do not overwrite
its failures. The full mission stays open until its gates are actually met.
