# Fresh Linux objective validation

`scripts/reality/objective_validate.py` is an independent, single-attempt Linux
orchestrator. The current user request authorizes fresh rootless validation on
the named cluster. It never imports or executes the old SOURCE10 authorization
runner, and does not inherit authorization environment variables.

Three commands are provided: `job`, `build`, and `probe`. Source, toolchain,
module cache, plans, and runtime helpers are mounted read-only; only a fresh
per-job work directory and private temporary files are writable. A dedicated
launcher drops UID/GID, groups and capabilities, sets no-new-privileges and an
affinity of at most two CPUs **before** executing bubblewrap. The worker verifies
the resulting UID, capabilities, namespace identities, loopback-only network,
CPU affinity and read-only mounts before starting the selected command.
The installed bwrap executable path is hash-checked and retained for the outer
launch, preserving host executable-path namespace policy. The helper packet
includes `objective_probe.py` adjacent to `objective_run.py`, with before/after
hashes, so dynamic cgroup v1/v2 resource discovery works inside the sandbox.
The canonical source closure is copied to an accessible temporary snapshot,
hash-checked against the runner's canonical algorithm, and mounted read-only.
This supports supplied snapshots beneath `/root` without changing their host
permissions. Toolchain and module-cache paths must already be traversable by
the selected UID; the orchestrator does not change their permissions.

`job` requires a plan's `source_manifest_sha256`, using the canonical manifest
from the supplied, hash-recorded `objective_run.py`. A staged plan also supplies
the older `source_sha256` spelling for compatible runners; conflicting values
are rejected. Each selected plan job and generated build job executes through
`objective_run.py`; `probe` executes the actual infrastructure probe.

`build` generates pinned plans for the Nexus and Sentry packages and requires
actual executable Linux ELF outputs. Its binary manifest matches the existing
`infrastructure_probe.py` schema and also references the full source manifest,
compiler hash, runner hashes, command receipts and supplied-toolchain trust
limitation. A supplied Go distribution is never called independently verified.

`probe` invokes the actual infrastructure probe inside the verified outer
sandbox. Its own nested namespace must also succeed. PASS requires exactly the
21 declared checks, three cleaned-up application processes, verified persisted
process logs, and removal of the probe's temporary state. This is one host with
one private application namespace, not evidence of physical multi-host capacity.

Each fresh output directory retains original and staged plans, complete source
manifests before/after, exact argument vectors, raw supervisor logs before/after
cleanup, privilege/resource observations, worker/runner receipts and output
hashes. A missing output, a timeout, a limit overflow, changed inputs, or an
unavailable namespace cannot become PASS. Exit codes: 0 PASS; 1 FAIL; 3 BLOCKED.
Builds, scripts and verification belong on the cluster, never on the laptop.

## Head execution

The head has `bwrap`; worker slots without it cannot produce isolated PASS.
Dependencies and the source freeze are managed by the main task. The supplied
cache below was reported to pass offline `go mod verify` (receipt:
`ownrun/dependency-logs/offline-cache-verify.json`). This orchestrator mounts that
cache read-only and records its provenance without claiming independent trust
in the supplied Go 1.26.3 distribution.
The head cache is owned by UID/GID `65534` with mode `0700`; use that identity
for head validation. UID `1000` cannot read this particular host cache.

Run from the frozen snapshot on the head. Keep plans and outputs outside it:

```bash
SNAPSHOT=/root/projects/omega-objective-20261208/source-interim/repo
VALIDATOR="$SNAPSHOT/scripts/reality/objective_validate.py"
OUT=/root/projects/omega-objective-20261208/fresh-validation
PLAN=/root/projects/omega-objective-20261208/selected-validation-plan.json
TOOLCHAIN=/tmp/fabric-audit-tools/go
GOMOD=/tmp/session25-modules-20261208

# Obtain the canonical hash AFTER the final source freeze.
python3 "$SNAPSHOT/scripts/reality/objective_run.py" manifest \
  --root "$SNAPSHOT" --output "${OUT}-source-manifest.json"
SHA=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["sha256"])' \
  "${OUT}-source-manifest.json")

# A selected plan must contain source_manifest_sha256=$SHA. See plan.example.json.
python3 "$VALIDATOR" job --source-root "$SNAPSHOT" --plan "$PLAN" --job nexus-tests \
  --source-manifest-sha256 "$SHA" --toolchain-root "$TOOLCHAIN" \
  --gomod-cache "$GOMOD" --uid 65534 --gid 65534 --deadline 600 --output "$OUT/job"

python3 "$VALIDATOR" build --source-root "$SNAPSHOT" \
  --source-manifest-sha256 "$SHA" --toolchain-root "$TOOLCHAIN" \
  --gomod-cache "$GOMOD" --uid 65534 --gid 65534 --deadline 600 --output "$OUT/build"

python3 "$VALIDATOR" probe --source-root "$SNAPSHOT" \
  --source-manifest-sha256 "$SHA" --nexus "$OUT/build/artifacts/nexus" \
  --sentry "$OUT/build/artifacts/sentry" --manifest "$OUT/build/artifacts/binary-manifest.json" \
  --uid 65534 --gid 65534 --probe-deadline 120 --deadline 180 --output "$OUT/probe"
```

Each `--output` must be new. There are no retry or reuse modes. CPU affinity
defaults to the first two currently allowed CPUs; `--cpus 0,1` selects explicit
allowed IDs. Per-job Go caches and state are always fresh. Jobs can declare
`required_outputs` relative to `/work`; missing, empty, linked or escaping
products prevent PASS. A `go-test` job also requires actual passing named-test
and package JSON events in the runner's raw log.

The supervisor saves raw byte logs with truncation indicators and hashes before
cleanup and after reaping. The actual probe additionally exports its existing
sanitized application logs and their original raw-stream hashes. The top-level
`receipt.json` binds these records, exact invocations, helpers, source manifests,
UID/capabilities, namespace IDs, CPU affinity, cgroup observations and artifacts.
