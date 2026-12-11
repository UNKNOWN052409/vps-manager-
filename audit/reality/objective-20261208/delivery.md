# OMEGAVPS evidence delivery — December 8, 2026

This delivery repairs the existing repository and supplies bounded experiments;
it does not establish the attachment's universal, production-grade fabric. The
repository is `UNKNOWN052409/vps-manager-` at
`f4fd507c1ce907c4b2ea24d277fa52008f4d3d3f`, with inherited working-tree changes
preserved. No production deployment, repository reset, broad deletion or push
was performed. The latest authorized fetch found the same upstream commit.

## Evidence and preservation

`baseline.json` records the original branch, origin and working-tree state.
`existing-tracked-changes.patch` preserves the inherited tracked changes as a
binary Git patch. Storage and telemetry subdirectories retain exact preimages
for the files changed by this run. The independent preservation checkpoint
examined 6,375 historical backups: 6,323 unchanged and 52 intentionally modified
paths, with no missing backups or historical backup hash mismatches. That
checkpoint is a historical comparison, not a substitute for this run's final
source manifest or a backup of credentials.

`reconciliation/independent-700ecb18/reconciliation.v2.json` independently
reconciles source boundaries and historical ledgers. The original detailed
ledgers remain in `../claim-adjudication-03.json`, `../component-register.json`,
`../inventory.json`, `../coverage-ledger.json` and `../verification-matrix.json`.
They have distinct scopes and must not be added into one coverage percentage.

The lexical ledger has **933 unique finalized claim IDs**: 362 nonassertive,
291 historical/unreproduced, 78 contradicted and 202 unknown. None is classified
test-supported in that ledger. These are independently checked ledger
dispositions; this run did not reproduce all 933 claims. The documentation
inventory contains 410 paths and 32,932 block occurrences, including 7,727
structural/nonclaim blocks and 25,205 claim blocks. Of the latter, 370 carry
human review labels and 40 source inspection labels; 24,795 remain heuristic
classifications. Those labels do not certify every document or claim.

The component register has nine groups and 34 surfaces. The independent review
examined selected boundaries across all nine groups, not every one of the 34
surfaces. The baseline source inventory has 1,375 paths; the coverage ledger has
1,455 associated paths and 1,035 events, including 25 full-review events.
Hashing, citations and authored changes do not count as complete semantic
reviews. Exhaustive source and historical-claim verification remains incomplete.
Unsupported completion language is classified as unsupported or contradicted;
deliberate fabrication has not been established by this run.

## Changes delivered

Sentry storage requires a separate bearer credential, defaults to loopback and
requires verified TLS for remote use. Its namespace uses confined filesystem
operations. Private staging, complete-body checks, file synchronization and
directory synchronization precede successful publication. A persistence error
cannot silently become a durable-success receipt. Strict Windows directory
synchronization remains unsupported; the named unsafe override explicitly
weakens the guarantee. Storage agent reports and preimages state the exact
scope of each change.

Nexus dashboard and reservoir responses separate reported inventory from
available, independently proved capacity. Missing, stale, disconnected,
conflicting or invalid metrics remain unknown; valid measured zero stays zero.
The fabric CLI preserves that distinction instead of converting null metrics
to zero. No live provider or shared resource becomes available solely because
an adapter is registered or a capacity field is advertised.

New validation tooling binds jobs to a canonical source manifest, records raw
logs and exact argument vectors, enforces deadlines and output bounds, and
rejects changed source and incomplete receipts. Visible cgroup v1/v2 limits are
resolved through mount mappings; inaccessible ancestors remain unknown.
`objective_cluster.py` uses existing unprivileged worker accounts and is
explicitly **not a sandbox**. `objective_validate.py` separately requires
rootless namespaces, zero capabilities, read-only inputs, two-CPU affinity and
a private network before its selected job or application probe may pass.

## Architecture measurements

See `architecture-review.md` and the raw plan, events and summaries under
`evidence/`. H1 uses a central RPC for each task. H2 amortizes coordination with
bounded leased chunks. H3 adds input locality and queue stealing. All execute
pure, independently checkable SHA workloads. They do not implement remote SMP,
shared-address-space RAM, durable external effects or a provider control plane.

The fresh comparison used four SSH execution namespaces, three workloads,
three rotated replicates and three architectures: **27 of 27 eligible runs**,
**4,320 verified task results**, zero reported oracle mismatches and confirmed
worker cleanup. The independent v3 reconciliation checked the plan binding,
run ordering, task observation counts and selection arithmetic; it did not
recompute the SHA oracle or establish independent physical hosts.

| Workload | H1 median verified tasks/s | H2 median | H3 median | H2/H1 | H3/H1 |
|---|---:|---:|---:|---:|---:|
| CPU | 12.7241 | 29.2089 | 27.4862 | 2.2955 | 2.1602 |
| RPC overhead | 16.8886 | 83.5643 | 76.6863 | 4.9480 | 4.5407 |
| Locality | 12.9411 | 37.0861 | 44.3540 | 2.8658 | 3.4274 |

Both alternatives meet the preregistered acceptance rules. The registration
does not contain a tiebreak for this case, so its preferred architecture is
null. No unique winner or general production speedup is claimed. Fourteen
additional fault cases passed, including bounded retries, cancellation,
duplicate results and invalid input. These are controlled prototype faults;
they do not prove crash-durable exactly-once side effects or provider recovery.

The model explains the bounded result: chunking amortizes coordination cost
over more completed tasks, while cached inputs avoid repeated transfer.
Network latency, contention, loss and data placement can reverse a result.
The experiments do not include a representative application workload, an
independent WAN topology or a serial optimized application baseline.

Official Ray, Linux cgroup and Go filesystem-confinement prior art was
retrieved and hashed on the cluster. Failed retrievals are retained. This is
engineering informed by prior art, with no unsupported novelty claim.

## Capacity and trust boundaries

The scheduler exposed one head and 20 usable worker registrations; one further
registration was unavailable. Advertised affinities totaled 52 logical CPU
slots before per-job limits. These are guest-visible logical slots, not 52
dedicated physical cores. Shared host identity, ownership, reservation,
oversubscription and hidden ancestor quotas remain unestablished. Jobs use at
most two visible CPUs per active worker and one scheduler slot per node.

The offline Go module cache passed `go mod verify` against the available module
hashes. The supplied Go 1.26.3 archive did not match the published official
archive, and official compiler retrieval was unavailable. Compiler authenticity
therefore remains unverified. Dependency verification and passing test outputs
cannot repair that trust gap. The cached Node executable is similarly recorded
by hash and observed version without claiming an independently attested supply
chain. No security certification follows from these tools.

The strict application probe is one host with private application namespaces.
The SSH architecture comparison uses multiple registered execution namespaces.
Neither proves independent physical ownership, public Internet topology,
provider lifecycle recovery or a production rollout. Long-duration operation,
GPU, RDMA, bare-metal control, hundreds of accounts, transparent WAN RAM,
global resource reservation and universal recovery remain unverified or absent.

## Deployment gate

Use `deployment.md` to reproduce the bounded validation and configure a review
environment. Resolve compiler provenance, credential provisioning, actual
provider connectivity, independent host topology, resource reservations,
backups and a representative long-duration workload before describing a
deployment as production verified. Existing historical passes are not current
source acceptance. Final validation receipts and the machine-readable
verification matrix are the authority for what actually ran in this delivery.
