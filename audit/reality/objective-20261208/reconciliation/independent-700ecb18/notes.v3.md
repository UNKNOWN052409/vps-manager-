Independent fresh architecture reconciliation v3 — 2026-12-08

The one offloaded read-only job examined all five files under `/root/projects/omega-objective-20261208/evidence`. Full SHA256 hashes, byte lengths and stable-read metadata are in `reconciliation.v3.json` and the unchanged `bundle-verification.v3.raw.json`. No benchmark, test, build or source integration was performed. All writes are new files in this reconciliation directory.

Supported denominators: 27 condition-result records match the planned 3 conditions × 3 workloads × 3 replicates and the exact rotating order. There are 9 samples per condition and 9 per workload. CPU/RPC/locality tasks per sample are 96/256/128, so 9 × (96 + 256 + 128) = 4,320. The log contains 4,320 task observations and 4,320 distinct run/task pairs; all 27 run counts match the expected counts. All 4,320 recorded `oracle_matches` flags are true. That is logged oracle agreement, not independently recomputed task correctness. All 27 result records report zero mismatches and cleanup confirmed; there are 108 worker-cleanup event rows.

The event files contain 14,804 architecture rows and 1,234 stress rows, with zero JSONL parse errors. Stress comprises 14 case receipts and 88 explicit boolean checks, all true: four injected-fault cases for each condition plus invalid/oversized input and replay. The three `condition_error` events are the intentional interruption-exhaustion cases; stress is excluded from performance denominators. These findings are fixture-only, including pure-task replay and process-local caching.

Selection arithmetic independently agrees with the summary. Median throughput ratios to H1 are:

| Candidate | CPU | RPC | Locality |
|---|---:|---:|---:|
| H2 | 2.2955× | 4.9480× | 2.8658× |
| H3 | 2.1602× | 4.5407× | 3.4274× |

Both clear ≥1.15× on at least two workloads and ≥0.90× on all. No registered tie-break exists for both qualifying, so the recorded `preferred: null` is supported by the performance rule. A unique H2/H3 winner or measured 100× improvement is contradicted for this fresh dataset. The older H3 preference concerned a different 26/27 dataset and must not be substituted for this result.

The plan's byte hash is `2f23735dac8caca9f558c1b6a25ee7dceb7493a95101b9201c38d78e2d15e686`. Its self-hash `7bfe06d3580d78af5193dab9395ffde4169166497aa849de04a0c8d7ced73313` matches canonical sorted compact JSON with `plan_sha256` omitted. The nested summary plan agrees. Registration hash `015e3288f1ca524881f23dcc4c11d500af04eba889b05ce75b2e56f429a67127` and architecture experiment source hash `983fc6f5fffedc3323aec2ac442bb33622fe99e74f2ecbe1d250f09d6af6e034` match the pinned interim files and all 27 sample bindings. Hash agreement does not establish when preregistration occurred or attest hardware.

The raw generic verifier reported 19 pass / 6 unknown, with no failed checks. Its extractor missed the `completed_unique_tasks` / `eligible_outputs` aliases and looked for top-level bindings that actually reside in the nested plan and samples. Consequently, raw `completed: null`, `eligible_true: 0` and `all_records_eligibility_established: false` are extractor limitations. V3 resolves order, nested bindings, per-run completion counts and selection arithmetic using the retained receipt. All 27 explicit eligibility flags, attempt bounds, exact expected task-ID sets and every raw task digest have not been independently validated; unconditional correctness eligibility remains open.

Completed scope: remote input hashes, plan/source/registration bindings, event/task/run denominators, recorded cleanup evidence, rotating order, median-rule arithmetic and stress case/check denominators. Historical claim/component/registration inventory remains in the preserved `reconciliation.v2.json`; it was not re-audited in v3.

Unreviewed: final frozen `scripts/reality/objective_run.py` and `objective_probe.py`; preflight 21/21 and cached-Go-module receipts; local/remote bundle equivalence; immutable preregistration timing; physical-host ownership and WAN topology. The final runner freeze was not supplied. Three replicates of synthetic workloads provide no confidence interval or long-duration production evidence. Four namespace identities and one reported machine-id hash leave physical independence unknown. Production, WAN performance, durable exactly-once side effects and global shared RAM are unsupported. The user-reported bwrap-only-head boundary has not been revalidated here.

For a future read-only receipt rerun, use the preserved command below. `rerun-reader.v3.ps1` transmits the self-contained stdlib verifier through the exact working full-path `-NoSync -Head` wrapper, with the same pinned evidence and interim source roots. It does not execute project code or write remote files. Its stdout contains the new receipt; an exit-zero transport alone does not make every receipt check pass.

```powershell
& 'D:\all project\vps manager-latest\audit\reality\objective-20261208\reconciliation\independent-700ecb18\rerun-reader.v3.ps1'
```

Do not treat rerunning this reader as rerunning the comparison. Original prototype limitations remain in the preserved v2 reconciliation. A new comparative execution command requires validation against the final frozen runner CLI and a new evidence directory so these inputs remain preserved; that command is an open gap in this pass. No further offload was run for this report.
