# Review deployment gate

No production deployment is authorized or performed by this execution. This is a
reproduction guide for the bounded repair, not a claim that the full fabric is
production-ready. Keep existing credentials, registrations, databases and working
tree changes. Do not reset or replace the checkout with this patch.

## Current change boundary

- Fleet pending commands follow an explicit caller deadline rather than an
  unconditional 60-second cap. Callers without a deadline retain the fallback.
- Host metrics use a conservative shared observation timestamp anchored before
  later probes. Slow collection can produce an old/unknown sample, never a newly
  dated earlier observation.
- No storage listener, tenant policy, provider lifecycle, protocol encoding,
  dashboard styling or production architecture is replaced by these repairs.

## Validation inputs

The supplied offline Go distribution must support the workspace `go 1.26.3`
directive and `testing/synctest`. Source checks must use the exact `go.work`, module
files, existing tests and new regressions. Use offline read-only module mode. The
observed cached compiler is not independently attested; its hash is evidence of
identity only. Do not use results from that toolchain as security certification.

The cluster validation driver is `scripts/reality/mission_batch.py`. It takes a
fresh code-only archive, captured baseline patch and two-file HEAD archive from
`/tmp/omega-mission-20261208-upload`; it refuses an existing validation output.
It reconstructs the inherited dirty sources for negative controls, formats on the
cluster, hashes the resulting source and registers 20 one-attempt checks. Raw logs,
exact argument lists and returned evidence belong in `validation-v2/`. A missing,
blocked, failed or wrong-source job is not a pass. The initial launcher failure is
retained separately in `validation-launch-failure.json`.

The optional strict real-application driver is
`scripts/reality/mission_application.py`. It uses the source manifest registered
by the validation cohort, builds Nexus and Sentry afresh, then invokes the existing
namespace-isolated infrastructure probe. Missing namespace/build prerequisites
are blockers. No earlier binary may substitute for a failed build. This checks one
host's private processes, not independent physical machines or a public rollout.

## Requirements before a production rollout

1. Obtain and independently verify an authorized compiler and dependency supply
   chain. Retain failed hash/download attempts rather than weakening checks.
2. Complete fresh builds, race/regression results and actual application journeys;
   independently verify returned artifacts against their registered source.
3. Provision dedicated node identities and storage credentials. A storage bearer
   credential authorizes an entire export; it is not tenant isolation. Separate
   untrusted tenants by rooted backend/credential/listener or add reviewed policy.
4. Establish actual authorized node connectivity, resource reservation and quota
   enforcement; do not add advertised virtual cores or memory as dedicated capacity.
5. Verify backup/restore, failure recovery, replica-byte durability, data ownership,
   revocation and representative long-duration workloads on the intended topology.
6. Approve rollout scope, maintenance window and rollback plan explicitly. This
   execution does not commit, push, provision accounts, restart deployed services
   or alter billing/quota/provider suspension state.

The task ledger and final evidence index name checks not completed. No universal
onboarding, transparent SMP, WAN-speed RAM, global exactly-once external effects,
RDMA/GPU availability or provider recovery guarantee follows from this repair.
