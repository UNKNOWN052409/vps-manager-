# Independent frozen-source review v5 — 2026-12-08

The five requested files were substantively reviewed in full: **1,590 lines / 84,682 bytes**. Four static findings are recorded below. No reviewed source, tests, builds or fault-injection fixtures were executed. One bounded offloaded reader captured the exact frozen source. Existing artifacts, including the failed/incomplete v4 availability record, were preserved.

## Source binding

Frozen root: `/root/projects/omega-objective-20261208/source-final/repo`.
Registration: `/root/projects/omega-objective-20261208/validation-registration/source-manifest.json`.

- **Supported:** canonical entries SHA256 matches `53ef6c5900b466e42c639a5d64b7957c82c539a386523e8e7bc43c999d8c6b2f`.
- **Supported:** all 1,138 registered paths are unique and all 1,138 file hashes match. The manifest and five selected files were stable after capture.
- Raw manifest SHA256: `d8c215601d34a5a6ef470e0be680e80df779db45405e4b06ee3833e0e72fc80c`. The canonical SHA hashes compact JSON of `manifest.files`; it is not the raw JSON-file hash.
- **Unknown:** extra unlisted/ignored files; directory closure was not independently enumerated. Hash verification of the other 1,133 files is not semantic audit.

| Reviewed file under `scripts/reality/` | Lines | SHA256 |
| --- | ---: | --- |
| `objective_run.py` | 247 | `eb43a01b6cc161252c317077f30071cbc09011ad4bc82f510624f0ccd009b135` |
| `objective_probe.py` | 143 | `776633891e7668dc5dea6f165fd5ec7d72464cd490d7578d69eb5ab1afa09c24` |
| `objective_cluster.py` | 151 | `30fbe0cfd04a39b139bff3447249057d9468cb989fc0436932a10932d3f8ac2f` |
| `objective_plan.py` | 92 | `9ec9b06ab9a514ec2f70bf66cf58274fdd5af23fe83074d0c47a77821d1f6431` |
| `objective_validate.py` | 957 | `911ef05ce6edfff738f4af7f3cc81a1a6344465f8f9cebec4067e1a0399e000f` |

References identify those frozen remote bytes; equality with current local source was not checked. Captured text and raw receipt are in `source-reader.v5.log` and `source-inputs.v5.json`.

## Concrete findings

**V5-F01 — High when source/helper inputs are not already trusted: supervisor imports before source admission.** `objective_validate.py:501–502` imports helpers before source hashing at `:510` and expected-hash rejection at `:513–515`; `load_helper` executes module code at `:82–86`. Hashing/copying helper bytes at `:494–500` does not compare them to a separately trusted allowlist. `objective_cluster.py:51–53` has the same import-before-compare order. Unexpected top-level helper code can execute on the supervisor before rejection, and manifest calculation itself trusts the imported helper. Verify the expected manifest/helper identities with a trusted non-executing reader before imports. This precedes bwrap; no bwrap escape or malicious behavior in the captured files is alleged.

**V5-F02 — Medium: cooperative PASS does not establish descendant cleanup.** `objective_run.py:162–200` supervises the original process group; `:218–220` accepts exit zero, source stability, no timeout/overflow and a terminated reader. A descendant starting a new session with detached streams can survive those conditions. The driver's `objective_cluster.py:123` also lacks an outer timeout/finally cleanup. Add bounded driver supervision and verified descendant accounting, or explicitly limit the cooperative cleanup claim. The strict validator's private PID namespace and launcher supervision are separate; this finding does not demonstrate strict-sandbox process survival.

**V5-F03 — Medium: strict probe counts permit duplicate process/log records.** `objective_validate.py:247–254` requires three process records with `group_gone` and three before-cleanup log events. `:255–269` validates stream bytes/hashes without requiring distinct process identities, expected application roles or distinct per-role paths. Three copies of one valid record/event can satisfy this portion of the gate and its three-process/six-stream-reference denominator at `:270–273`. Require unique expected roles/identities and one-to-one process/event/log associations. All 21 required status checks must still pass. The actual emitter and live receipts were not reviewed here; no duplicated runtime receipt is asserted.

**V5-F04 — Low: drain-thread exceptions are not recorded as failure.** `objective_run.py:164–179` has no thread-error receipt state; `:199–220` treats thread termination as reaping without distinguishing successful EOF from an exception. The strict supervisor has the same missing propagation at `objective_validate.py:344–358,406–416`. A reader-only exception with otherwise successful completion can leave an incomplete captured log; hashing the captured prefix does not establish complete draining. Some I/O failures independently fail elsewhere. Capture drain exceptions, require successful EOF and fail on reader error.

These are supported static control-flow findings. Proposed fixtures were **not executed**; no new runtime failure or PASS count is claimed.

## Denominators and boundaries

`objective_plan.py:35–84` emits **29 job definitions / 29 task lines if generation completes**: 6 Go builds, 6 regular Go tests, 6 vets, 2 race tests, 3 fuzz jobs, 2 Python unittest jobs, 1 instruction-policy job and 3 Node jobs. Runner kinds: **11 `go-test`, 18 `command`**. Definitions specify one attempt and zero retries. No actual generated external plan or execution receipts were read; definitions do not establish exactly-once execution.

`objective_run.py:98–119` counts parsed Go completion events with separate named/root/subtest and package units. The generator does not register an expected distinct test/package population. Strict build separately targets **two binaries**, Nexus and Sentry (`objective_validate.py:766–815`). The strict probe gate expects a 21-entry required-check declaration, three process records, three before-cleanup events and two streams per event (`:237–273`); see V5-F03 for uniqueness. External check implementations remain unreviewed.

**Supported static labeling:** `objective_cluster.py:104–118` explicitly declares `COOPERATIVE_ACCOUNT_ONLY_NOT_A_SECURITY_SANDBOX`, no enforced network/mount isolation and supplied compiler provenance. Strict build/probe requires bwrap and configures private namespaces, read-only source/toolchain/cache mounts, identity/mount proofs, bounded supervision and stability checks. These designs were reviewed, with no execution here. `objective_probe.py:93–143` is an availability/observation probe; its exit zero does not imply strict validation PASS.

**Unknown:** physical host independence, hidden cgroup ancestors, WAN behavior, independent compiler attestation and the separately reported cache-verification receipt. **Unsupported by this evidence:** production readiness, exactly-once execution and global shared RAM. The cooperative script explicitly contradicts interpreting its worker as strict network/mount isolation; that interpretation is not attributed to its own receipt.

## Remaining scope and read-only rerun

Prior architecture/prototype/historical reconciliations were not reopened. V3 was not reverified or changed; v4 remains the acknowledged failed/incomplete availability record. Unreviewed here: `infrastructure_probe.py` and its check implementations; application/test bodies; actual registration/task runs and fresh architecture/stress/preflight/build/probe receipts; physical topology; and the semantics of the other 1,133 registered files.

The following reruns only the saved read-only source reader. It was not run a second time during this review. Compare the canonical hash, five source hashes, listed-file results and stability fields with `source-inputs.v5.json`.

```powershell
$scope = 'D:\all project\vps manager-latest\audit\reality\objective-20261208\reconciliation\independent-700ecb18'
$payload = [Convert]::ToBase64String([IO.File]::ReadAllBytes([IO.Path]::Combine($scope, 'source-reader.v5.py')))
$remoteCommand = 'python3 -B -c "import base64; exec(compile(base64.b64decode(''{0}''),''<independent-source-reader-v5>'',''exec''))"' -f $payload
& 'C:\Users\Unkno\.local\bin\ms-offload.ps1' -NoSync -Head $remoteCommand
```

`source-review.v5.json` includes hashes, inclusive line ranges, conditional triggers and unexecuted isolated-fixture recipes. `source-review.v5.receipt.json` records artifact hashes. No existing source, audit or failure record was modified.
