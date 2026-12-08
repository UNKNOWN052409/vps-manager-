# Executable context audit — 7 December 2026

This audit produced executable repository contracts, a nine-run text ablation, targeted runtime fixes, and evidence-based deletions. It does **not** establish complete semantic review of every document, coverage of every historical bug, global correctness, a 50% code reduction, or a 100× speedup. Existing uncommitted work was present at the start and was preserved.

## 1. Inventory and claim classification

The original [inventory](inventory.json) lists every matched path, raw byte size, SHA-256, role, ownership boundary and Git state. It contains **410 files / 2,357,827 bytes**: 176 in the active checkout, 233 in nested Claude worktrees, and one submodule README. Nested repositories are recorded separately. No repository SKILL.md or active Cursor rule file was found. Host-installed skills are outside this repository's deletion scope.

The [claim ledger](claims.json) assigns every nonblank line to a block and records the requested three substantive categories. Its initial snapshot has 32,932 blocks:

| Classification | Blocks | Meaning |
| --- | ---: | --- |
| Restates code/types | 9 | Selected source comparisons, not a census of every duplicate |
| Mechanically enforceable | 4,705 | Candidate checks; classification alone is not evidence of enforcement |
| Irreducible judgment | 20,491 | Includes heuristic routing; not all are validated keep decisions |
| Structural/nonclaim | 7,727 | Headings, separators and similar metadata |

**539 blocks were manually reviewed; 24,795 substantive blocks remain heuristic and unreviewed.** Most are historical reports and nested snapshots. The output is an exhaustive file and block inventory, not an exhaustive semantic audit. [Inventory notes](inventory-notes.md) preserve the method and limitations. Subsequent parser tests caught and fixed an assertive-heading bug: “All checks PASS” must remain a candidate claim.

The [pruning map](pruning-map.json) records 107 concrete decisions across 14 high-impact documents, with line/hash/source/check references. It distinguishes copied contracts, enforceable rules and withdrawn aspirations. Absolute no-mock rules, undefined 90% critical coverage, “world optimum” performance and universal production-completeness claims were withdrawn; they were not falsely certified by weaker checks.

## 2. Pruning and executable enforcement

[Text retirement](retired-text.json) records **15 deleted files / 76,435 bytes**, including redundant model entrypoints, the supplemental rule framework, reusable master prompts, stale copied interfaces/package maps, and repetitive checklist documents. DEVELOPER.md shrank from 6,850 to 930 bytes and now points humans to executable entrypoints and this evidence. The stale ARCHITECTURE.md overview was consolidated into the human navigation in DEVELOPER.md and the retained operational guides. Its earlier keep recommendation and the explicit final override are both preserved in the pruning map; no equivalent of the full original narrative is claimed. Historical reports remain historical evidence rather than automatic policy.

Root instructions now consist of the existing **201-byte AGENTS.md**, retaining the user-mandated cluster execution workflow. Root entrypoint bytes fell from 249 to 201. This operational policy was common to all evaluation conditions; its individual benefit was not ablated.

The replacement contracts are implemented in:

- [scripts/check.py](../../scripts/check.py): parse all six go.work modules, reject duplicate/empty/escaping workspace paths, preserve failing exits, and dispatch builds, vet and tests with bounded concurrency.
- [policy.json](policy.json) and the checker: enforce the root instruction budget, reject extra repository skills/editor rules, and reject reintroduced retired instructions or packages.
- [CI](../../.github/workflows/ci.yml): all-module build/vet/fresh tests and race checks; protocol 386/fuzz checks; arithmetic proof checks; workflow and formatting checks.
- [Python contract tests](../../scripts/tests): validate aggregate failure propagation, path containment, instruction discovery, parser accounting, read-only staleness checking and hash-bound reviews.
- Generated Go properties and fuzzers described below, replacing selected prose about protocol validity, fail-closed parsing and lifecycle accounting.

All shell workloads were invoked through ms-offload; file reads and edits stayed local. Immutable source manifests identify the tested snapshots. Remote overlay synchronization can retain removed files, so fresh snapshot names were used for decisive verification.

## 3. Preregistered blinded text ablation

The [preregistration](preregistered-ablation.json) and [seal](preregistration-seal.json) preceded the runs. One real task hardened binary envelope/stream codecs while preserving public APIs and valid wire bytes. All trials started from six identical protocol code files on clean condition commits. [Input evidence](results/trial-baselines.json) preserves the intact commit/code observations and independently reconstructed text hashes; the large original stdout text-manifest field was truncated and is explicitly excluded as a complete manifest. Three fresh isolated agents ran per condition with the same worker model, xing/gpt-6.1-sol.

A had the full original repository documentation available (172 files / 991,942 bytes including AGENTS.md); B had AGENTS.md plus a concise protocol DOMAIN.md (587 bytes total); C had AGENTS.md only (201 bytes). There were no repository skill bodies in any condition. The common host catalog contained 269 skill descriptions (73,247 bytes), plus 1,269 bytes of inherited workspace instructions, and remained injected across conditions. The 201-byte C figure describes only the repository treatment, not the full system context.

The objective rubric awarded 16 automated points across compatibility, UTF-8 boundaries, malformed lengths, 386 bounds, arbitrary-input no-panic behavior, stream preservation, existing tests and race-safe tests. A separate judge model, auto/gpt-6.2-astra, graded anonymous diffs and actual build/probe logs plus artifact metadata for four further points. Branches, SHAs, conditions, timing and agent notes were omitted. The judge did not inspect executable bytes or disassembly. Grades were sealed before allocation was revealed.

**Registered prune rule:** keep larger text only for a median gain of at least two points, with compatibility/build success and no observed exposure leak. Compare A with B, then the winner with C.

| Condition | Replicate totals / 20 | Median | Gain over smaller condition |
| --- | --- | ---: | ---: |
| A — full available docs | 19.75, 19.75, 20.00 | 19.75 | 0.00 over B |
| B — domain context | 19.75, 19.75, 20.00 | 19.75 | 0.25 over C |
| C — minimal root | 19.50, 19.50, 19.75 | 19.50 | selected |

All nine valid trials scored 16/16 on automated probes. **C wins the registered pruning decision.** Exact per-run scores, sealed grade hash and decision are in the [scorecard](results/scorecard.json).

Infrastructure required an unchanged replacement of C2 after a toolchain failure, plus an additional unchanged A3 retry after fixing concurrent partial toolchain installation. The C2 replacement already exceeded the preregistered single-retry allowance, and the later A3 retry was another deviation. Excluded setup attempts are listed separately in the scorecard and do not enter its nine scored rows or medians. These deviations are recorded in [the amendment](infrastructure-amendment.json); the results are descriptive evidence, not a pristine confirmatory experiment or statistical proof of equivalence.

## 4. Exposure and where text helped or hurt

The independent [exposure audit](exposure-audit.json) reconciles read ledgers against exact permitted tool transcripts: 68 successful reads, 53 unique root-qualified files, one failed read, 17 directory listings and 22 source/test writes across nine valid trials. No prohibited explicit cross-trial/evaluator/installed-skill-body access was observed. This is transcript evidence, not an OS-level non-access proof.

**Every A worker opened AGENTS.md and none of its 171 extra documents.** B2 and B3 opened DOMAIN.md; B1 did not. No installed skill body was opened. The exposure JSON enumerates every unopened file with hashes, distinguishing filename listings from body reads.

Consequently this is primarily an **availability ablation**, not a forced loaded-context ablation. Unopened documents cannot be blamed for consuming those workers' context windows. There is no defensible causal “extra text hurt/helped” conclusion. The small score difference does not earn the larger set under the registered rule and does not prove those documents are useless for unrelated future tasks or human readers.

The separate judge identified useful recurring failure modes: six trials lacked full encoder-side UTF-8 validation; two C trials also missed an allocation-bound check; one B trial allowed an intermediate stream payload beyond its uint32 wire range. The integrated codec independently fixes those gaps and regression tests encode them. New prose was not added to coach future agents around the failures.

## 5. Code deletion

[Code retirement](retired-code.json) records exact original hashes for **54 files / 373,757 bytes / 14,576 lines** across 12 internal packages with no external package importers in a Go AST scan including tests and all build-tag files. Of those, 14 production Go files account for 174,225 bytes / 6,324 lines; 36 Go test files and four profile artifacts account for the rest. Packages with preexisting modified/untracked work were retained.

Against the starting Go corpus of 5,651,581 bytes / 201,951 lines, the 370,482 bytes / 14,560 lines of deleted Go files are a **gross 6.6% byte reduction and 7.2% line reduction**, not half the codebase. Added tests reduce the net source saving. The audit/context evidence currently occupies about 26.0 MB, mostly the complete claim ledger; this audit does not claim a net reduction in repository storage. Static import reachability plus builds/tests cannot prove the absence of every external operational dependency. A current AST check rejects any surviving import of the retired package paths.

## 6. Historical bugs and generated properties

[History review](history-properties.json) examined complete messages for 240 first-parent records. It identified 47 concrete runtime/security-fix records, 11 ambiguous correction records and 78 scoped fix claims. The initial ledger had 40 uncovered claims, 30 partial mappings, seven ordinary examples and one generated property mapping. These are accounting categories, not a bug coverage percentage. Historical diffs and the complete DAG were not audited, and exact old versions were not replayed for every fix.

[Later execution evidence](history-validation.json) adds five bounded property families:

| Family | Generated cases |
| --- | ---: |
| Untrusted permission maps fail closed; cloned/exported values are isolated | 5,120 maps |
| Adapter registry first-registration identity, duplicates and list isolation | 2,048 attempts |
| LB admission/completion accounting against an event model | 2,048 operations |
| PoW verification against an independent big-integer SHA threshold oracle | up to 5,376 verifications |
| CUDA numeric ordering against an independent numeric oracle | 51,076 comparisons |

Additional concurrent LB tests exercise 2,304 admission cases and copied completion callbacks. They found and fixed non-atomic check/increment and duplicate release behavior; exact saved pre-fix source fails the completion property while fixed source passes. Protocol fuzzers executed about 190,000 inputs in their bounded runs, with separate 386 and race checks.

The broader race run found terminal channel buffer aliasing, live process/metadata aliases, and unsynchronized WebSocket tests. Terminal writes and attached input readers now copy data at the ownership boundary. Two deterministic generated properties exercise reused buffers through the real channel consumers: 256 output samples and 254 nonempty input records. Empty-reader progress has a separate property because zero-byte reads are not channel records. WebSocket tests now use bounded channel handoffs and assert decoded message contents in JSON and binary transport.

Later checks added terminal Reader byte conservation across arbitrary read partitions and delivery of final bytes returned with an error; thermal worker-generation ownership across concurrent Start/Stop; and independent deployment/config/callback snapshots. All passed focused race stress with 20 repetitions. Five executor snapshot properties also passed 20 repetitions, and exact saved old source failed the metadata and process snapshot assertions.

A lifecycle stress failure exposed ignored SQLite driver DSN options in the workload manager. The production constructor now applies per-connection pragmas. A new property holds four pooled connections open for both plain-file and preexisting-query DSNs, checks WAL and the 5,000 ms busy timeout, and verifies preservation of an existing foreign-key pragma. It passed 20 race repetitions; exact old source retained timeout zero and rollback journaling, failing the property. The four lifecycle chaos/migration scenarios then passed 20 repetitions with their original assertions.

Independent review also found a runtime shutdown deadlock: Stop held a read lock while KillGroup tried to acquire it again, allowing a queued metadata writer to block both. Stop now snapshots group IDs before calling KillGroup. The new concurrent metadata property passed 20 race repetitions; exact saved old source failed its independent two-second assertion watchdog, while fixed source passed. [The replay](results/shutdown-red-green.json) records the behavioral failure rather than a compile error or whole-test timeout.

These properties cover selected recurring risks. They do **not** turn every historical fix into a property, nor prove arbitrary malicious inputs, all scheduling interleavings, deployment wiring, reconnect timing or every installer/platform path.

## 7. Invariants, proofs and counterexamples

[Solver evidence](results/invariants.json) records **seven UNSAT obligations** using Z3 4.13.3: decoder header/payload bounds and accepted encoder allocation bounds on 32-bit and 64-bit integers, plus atomic guarded admission preserving capacity. Proof scripts retain the SMT queries and bind inspected source hashes.

Counterexamples include a uint32 declared length of 2,147,483,648 becoming negative under the old signed conversion, and a four-step split check/increment schedule admitting two requests at a limit of one. Tests also demonstrate that copied load-balancer completion callbacks must release a reservation once.

These are proofs of stated handwritten arithmetic/state models. They assume the modeled guards correspond to the implementation. They are not automatically extracted end-to-end Go proofs, a proof of UTF-8 behavior, or a census of all implicit invariants.

## 8. Performance

The [benchmark](results/benchmark.json) compares old and current valid-envelope encoders in the same process on one amd64 cluster worker, five 100 ms samples per case. Median before/after speedup ratios range from **0.678× to 1.143×**; five of six medians are slower. Allocation counts and bytes are unchanged for those inputs. Worker noise, ordering and GC limit inference. No 100× improvement or end-to-end agent/CI acceleration was demonstrated. Offloading and bounded parallel execution shortened waiting, but no controlled comparable baseline establishes a multiplier.

## 9. Verification and remaining limits

The [post-deletion core run](results/final-core.json) passed build, vet and fresh ordinary tests for all six workspace modules. The [initial contract run](results/final-contracts-initial.json) passed 17 Python tests, repository policy, 386 protocol tests, six Nexus property packages under race, protocol race, admission stress and both fuzzers. Those earlier checks also exposed failures; their original results are retained.

The final module results are composed from source-matched immutable snapshots in the [verification index](results/verification-index.json): client, protocol and chaos/harness pass build/vet/race on the initial acceptance snapshot; scale_test builds and vets but has no tests. Nexus passes build/vet/full race after the SQLite fix in [repair acceptance](results/final-acceptance-repairs.json). Sentry passes build/vet/full race after the shutdown fix in [delta acceptance](results/final-delta.json). Compared inputs include all manifest-selected inputs under each module, the shared protocol directory and go.work/go.work.sum; none differ from the final frozen source. Generated executables, test databases and excluded artifact directories are outside this comparison. The raw initial full-race sweep retains four client, seven Sentry and thirteen Nexus warnings; the source-matched final module runs report zero warnings.

Focused properties for ownership, runtime shutdown, thermal lifecycle, terminal readers, deployment snapshots and SQLite initialization pass 20 race repetitions in their recorded scopes. Separate exact old/fixed replays cover selected LB, terminal, executor, deployment and SQLite regression assertions. Each replay passes with fixed source and fails the named behavioral assertion on its saved old source. Twenty repetitions cover the exercised schedules, not every possible interleaving. The final Python gate passes **21 tests**, and gofmt reports no changes across **36 changed Go files**. Workflow actionlint passes against the unchanged final workflows.

The golangci-lint v2 configuration loads after migration. The refreshed [complete uncapped collection](results/lint.json) records **196 current diagnostics: 9 ineffassign, 136 staticcheck and 51 unused**, each matching the final local source hash. No baseline suppression was added; **lint remains a failing gate**. A prior snapshot exposed use of Python 3.11-only checksum APIs on a Python 3.10 cluster node. Streaming checksum and validated regular-file archive extraction now replace those APIs, with three passing regression tests. The [final delta](results/final-delta.json) exits unsuccessfully solely because of lint; its other checks and full Sentry build/vet/race pass.

Whole-repository formatting, shellcheck, govulncheck, external-service behavior and GitHub-hosted CI success are not established by these records. The universal requests remain explicit gaps: 24,795 substantive document blocks lack semantic review; the historical audit covers 240 first-parent messages rather than every fix/diff; formal results apply to seven stated handwritten models; gross Go deletion is 7.2% of starting lines; and measured performance does not establish a 100× speedup.
