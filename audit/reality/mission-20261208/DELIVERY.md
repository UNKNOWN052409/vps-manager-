# OMEGAVPS — evidence-gated repair milestone

**State: two bounded defects repaired and regression-tested; the full mission is
incomplete. Production readiness is not established.** No commit, push,
production rollout, destructive cleanup or credential/registration change was
performed.

## Preservation

The starting branch was dirty `master`, HEAD
`f4fd507c1ce907c4b2ea24d277fa52008f4d3d3f`. A successful authorized fetch found
the same upstream commit. Work is now on
`reality/mission-20261208-evidence-repairs`, retaining inherited modifications.

`baseline/tracked.patch` preserves all inherited tracked changes. The baseline
manifest records **209 selected untracked source files / 1,964,480 bytes** copied
before production edits. This is a scoped recovery point, not a complete backup
of ignored credentials, databases, node registrations or all historical audit
artifacts. Those were left in place.

The tested packet has **883 manifest entries / 7,806,360 bytes**, including the
selected source, two reconstructed inherited preimages and the distributor's
manifest. Its canonical source SHA-256 is:

`69691883b88b2e9e0b33e26f7de23d50b159054ca1497c6e8dd9243db41c882e`

## Production changes

### Caller-controlled command deadlines

`nexus/internal/fleet/registry.go` now uses the caller context as the pending
command's timeout authority when an explicit deadline exists. The 60-second
fallback remains for contexts without a deadline. Previously a two-minute task
could lose its waiter at 60 seconds despite a longer caller deadline.

Six new root tests exercise public WebSocket dispatch, longer/shorter deadlines,
the fallback, cancellation cleanup and exactly one accepted terminal result.
Virtual-time lifecycle tests use `testing/synctest`, not minute-long real sleeps.
Origin binding, duplicate-command rejection and queued-write cancellation remain.

### Conservative telemetry observation time

`sentry/internal/platform/stats.go` anchors the shared heartbeat observation time
at the network sample endpoint **before** later CPU/RAM/disk/host/GPU reads can
block. Later readings can be newer than the shared timestamp, but they cannot
rejuvenate earlier observations. Three root tests cover delayed probes, delayed
probe failures and failed-network recovery, preserving measured-zero semantics
and the last-good counter window.

Both changes received independent source reviews with no confirmed findings.
The two regression-control jobs then ran the new assertions on fixed and inherited
source. **Both controls were accepted:** fixed exit 0; inherited exit 1 with named
regression failures, not a compile/launcher failure. The fleet virtual-time test
helper inlines the exact inherited lifecycle block in its negative control because
the extracted production helper did not exist previously. These establish
**VERIFIED_LOCAL_ONLY**, not a real multi-node or production guarantee.

## Current execution results

The one source-bound validation cohort returned **20/20 receipts** from **20
distinct process hostnames**. **16/20 jobs were accepted; 4/20 were rejected.**
No missing job was converted to success. Failed command attempts are retained.

Accepted scopes include fresh Nexus, Sentry and client builds; protocol race
checks; executor/fabric/planner/capability checks; resource-runtime checks;
server/dashboard/auth tests; vet; module-cache verification; selected Python and
Node contracts; client tests; and the two regression controls.

| Rejected job | Observed evidence | Interpretation |
|---|---|---|
| `fleet-race` | `TestManagerConcurrentHeartbeats` cannot initialize SQLite: `unable to open database file: out of memory (14)` | Full package is not green. Cause is not attributed to the deadline repair without further evidence. |
| `platform-race` | Command exit 0; 92 named pass events, 0 fail, 1 skip; source manifest changed | Rejected by the immutable-source gate. A green test process is not an accepted job. Mutation cause remains unresolved. |
| `storage-agent-race` | Requests return 503 where tests expect usable storage; initial storage-mount frame ordering assertions fail | Integration is not verified. Authentication and isolation checks were not weakened to pass tests. |
| `architecture-prototype-contracts` | Staged packet lacks `audit/reality/experiments.json` | A staging-input failure, not an algorithm failure or passing architecture suite. |

Across Go-test jobs there are **1,666 pass / 26 fail / 11 skip named completion
events**, denominator **1,703**. These include subtests and rejected jobs; they
are not 1,703 independent product behaviors. Expected inherited-control failures
in command jobs are excluded. See `verification-matrix.json` and the raw logs.

The four local repair/test files compare without differences to the tested
cluster formatter outputs. `format.json` also records unchanged before/after
source hashes. This does not claim the rest of the evolving dirty tree equals
the scoped test packet.

### Actual application gate

A separate strict namespace build produced fresh host-compatible Nexus and Sentry
ELFs from the registered source. The strict application probe returned
**BLOCKED / exit 3 before application startup**: the kernel denied the required
nested unprivileged user namespace. No old binary was substituted, no namespace
check was relaxed, and no end-to-end journey or Reticle pass is claimed.

The supplied Go distribution is hash-observed but **not independently attested**.
Passing builds/tests cannot resolve compiler provenance. Worker tests run under
cooperative unprivileged accounts, not an asserted security sandbox; the separate
strict build/probe records its own namespace guarantees and blocker.

## Actual capacity and orchestration

The Windows machine reports 16 logical CPUs. A fresh head observation has 12 CPUs
in process affinity, 16,851,772 KiB available RAM and about 2.98 GB free in `/tmp`.
Scheduler status reports **21/22 eligible registrations**, with **52 advertised
guest logical slots**. That is not evidence of 50 or 52 dedicated physical cores,
independent physical hosts, reserved capacity, global quotas or provider/API limits.

The initial 20-job resource probe failed: one receipt returned and nineteen
workers hit an unhandled permission error probing below `/root`. It was not
relabelled or rerun as a successful capacity survey. Validation preflight handles
inaccessible candidates explicitly.

The source validation cohort took **173.173 seconds** including its recorded
staging/coordination path; worker wall times sum to **1,363.238 seconds**. There is
no matched serial control, so **no swarm speedup is claimed**. Each scheduler
node was limited to one job and each job to two affinity CPUs. Per-job cgroups,
RAM, rlimits and child CPU/RSS observations are retained. RSS high-water marks
must not be summed as simultaneous cluster memory usage.

Heavy computation, formatting, hashing and compression ran on the authorized
cluster. Local actions were Windows filesystem preservation/transport and tiny
Git checks. Agent failure and the unexpected reviewer skill-triggered fork are
recorded rather than counted as clean orchestration successes.

## Claims, source inventory and security

Three completed source lanes examine 10 security questions, 8 telemetry trace
claims, and 9 at-least-partially examined fabric claims from an 11-claim catalogue.
Their scopes overlap and are not a repository coverage percentage. One planned
evidence lane failed upstream before producing a report.

The historical lexical ledger reports 933 IDs: 362 nonassertive, 291 historical
and unreproduced, 78 source-contradicted and 202 unknown. Its prior provenance
validator is not 933 current runtime reproductions. This execution does not claim
an exhaustive source audit, complete new claim ledger, or deliberate fabrication.
See `claims-and-components.json` for classifications and exact limits.

The claimed unauthenticated remote plaintext storage listener was **not present
in the examined current source path**: a dedicated credential is required,
loopback is the default and remote TLS configuration is enforced. This does not
attest a deployed binary. A shared bearer credential still grants full export
access and is not a tenant isolation boundary. Replica peer selection also does
not prove transfer and durable acknowledgement of remote bytes.

## Architecture decision

Three existing executable hypotheses were examined rather than invented anew:

- **H1:** central per-task RPC, the control.
- **H2:** leased chunks amortizing coordination cost over up to eight pure tasks.
- **H3:** data-local chunks, bounded digest-addressed caches and centrally mediated
  queue stealing.

`architecture.json` records execution primitives, equations, requirements,
permissions, trust boundaries, falsifiable predictions, controls, prior art and
failure conditions. It interprets prior-run records only; no fresh comparative
benchmark ran in this milestone. Manual arithmetic supports both H2 and H3 meeting
the old threshold, but no tiebreak was preregistered. **No production architecture
winner is selected or integrated.** No transparent SMP, motherboard-speed WAN RAM,
durable exactly-once external effects or novelty claim is made.

## Independent acceptance state

Both production source reviews completed. The final independent returned-receipt
review in `final-acceptance.json` gives **PARTIAL_ACCEPTANCE**: it supports 16/20
accepted jobs and both fixed-versus-inherited controls, retains all four rejected
jobs, classifies the whole suite as FAIL, and the application journey as BLOCKED.
It inspected primary terminal events and receipt fields; it did not independently
recompute all hashes or attest the compiler. Two earlier evidence-review agents
failed upstream and remain recorded as missing static-review gates in
`independent-review-blockers.json`.

## Remaining gates

`blockers.json` and `DEPLOYMENT.md` record the current failures and rollout gates:
fresh full integration, compiler trust, required application isolation, actual
provider connectivity/limits, physical topology, reservations, storage tenancy and
replica durability, long-duration stability, and the unimplemented/unverified
universal-resource requirements. The full primary mission remains incomplete.
