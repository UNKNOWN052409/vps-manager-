# OMEGAVPS objective execution — December 8, 2026

Owner: master orchestrator. Source objective: `goal-objective.md`, attachment 700ecb18-c251-482d-8cb9-f9a4578d4e03.

## Intended outcome

Preserve the existing implementation and evidence, repair confirmed defects, validate the current composition on authorized compute, and deliver source-bound evidence and deployment instructions. Classify unavailable capabilities explicitly. The requested universal production system is not established merely by a passing local test.

## Architecture and execution method

This is architectural work. Preserve the existing Go Core/Cell architecture, authenticated telemetry ingestion, capability admission and Python task-graph/SSH prototypes. Complete bounded security repairs before integration. Compare existing H1/H2/H3 prototypes using measured receipts; require an application runtime before promoting prototype evidence. User explicitly authorizes implementation and parallel agent work; no additional skill approval ceremony is needed.

Use disjoint agent write scopes. Main owns integration tooling and this run directory; storage agent owns Sentry storage; telemetry agent owns the telemetry boundary; evidence agent owns its new evidence report. Read and execute substantial work on ms-cluster. Batch independent checks through one `msc rs batch --tasks-file` invocation. No retries of a failed offload. Subsequent changed experiments preserve prior failure evidence.

## Tasks

| ID | Owner | Dependencies | Scope | Artifact and acceptance | Budget |
|---|---|---|---|---|---|
| OMEGA-01 | main | none | this directory; Git read/fetch | baseline and existing tracked patch; no user changes overwritten | 1 tiny local baseline |
| OMEGA-02 | main | 01 | cluster discovery and new run tools | capacity, toolchains, limits and real source snapshot hashes | 1 discovery batch |
| OMEGA-03 | storage agent | 01 | sentry/internal/storage only | secure listener and honest durable writes; negative and failure regressions | 1 bounded implementation |
| OMEGA-04 | telemetry agent | 01 | telemetry-specific bounded files only | stale/disconnected metrics and capability provenance checked; repair proven gap | 1 bounded implementation |
| OMEGA-05 | evidence agent | 01 | new report under this directory | reconcile claims, components and architecture with actual artifact references; explicit denominators and gaps | bounded review |
| OMEGA-06 | main | 02 | integration scripts/new fixtures | source-bound offloaded build/test/race/security cohort and actual application probe | concurrency capped by actual allocation |
| OMEGA-07 | main | 02,05 | existing prototype entry points | three falsifiable competing architectures compared with raw results | bounded benchmark |
| OMEGA-08 | independent review | 03,04,06,07 | read-only | inspect changes, receipts, source binding and remaining failure cases | one review |
| OMEGA-09 | main | 08 | this directory/operator instructions | final source index, verification matrix, blockers, preservation and deployment instructions | one reconciliation |

## Progress

- [x] Located correct repository and attachment; original supplied attachment path is absent on this host.
- [x] Captured baseline metadata and binary Git patch without changing existing source.
- [ ] Discover current usable capacity/toolchains and snapshot current source.
- [ ] Integrate bounded storage and telemetry repairs.
- [ ] Reproduce current-source checks, application probe and architecture experiments.
- [ ] Reconcile independent findings and deliver final evidence.

## Known limits and errors

- Existing evidence explicitly leaves the original mission incomplete. Latest records identify missing current-source runtime receipts, storage listener authentication/durability defects and incomplete whole-source semantic review.
- `msc rs --help` is unsupported; no help-command retry. Use installed command implementation to determine batch syntax.
- Head cgroups use a different layout from `/sys/fs/cgroup/cpu.max`; missing files must be UNKNOWN, not a zero/unlimited capacity claim.
- Worktree attachment API rejected the existing primary checkout as not a registered linked worktree; repository remains at its original path.

## Next Step

Discover the actual batch contract and toolchain on the cluster while disjoint workers implement bounded repairs.
