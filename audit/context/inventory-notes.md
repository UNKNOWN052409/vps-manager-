# Repository agent-text inventory and claim classification

This sidecar inventories repository text and records classifications. It does not run shell commands, Go tests, benchmarks, scanners, evaluation agents, or the Python CLI. All local reads and writes use the Node filesystem API. The main task owns cluster execution, isolated empirical evaluations, runtime properties, and any pruning decision. No application files are changed and no files are deleted by this sidecar.

The four authored paths are `scripts/audit/inventory.py`, `audit/context/inventory.json`, `audit/context/claims.json`, and this file. Existing checker, test, policy, preregistration, and cluster scaffolding are preserved. Other work may change concurrently; hashes identify the bytes inspected rather than a clean HEAD evaluation baseline.

## Inventory scope and activation

`inventory.json` records each matching document with a relative path, raw byte count, SHA-256, line count, root index state, ignore assessment, owning checkout boundary, role, and activation basis. Its summary contains the exact counts for this snapshot. The match policy covers `.md`, `.mdc`, `.rst`, named editor dot rules, and files inside explicit editor rule directories. A generic source directory called `rules`, or a Go source file called `rules.go`, is not an instruction match. `nexus/internal/waf/rules.go` is source, not agent text.

| Surface | Interpretation |
| --- | --- |
| Root `AGENTS.md` | Offload-only policy in the inspected bytes. It does not include `rule.md`, a vault prompt, or a skill body. |
| Root `CLAUDE.md`, `GEMINI.md`, `.clinerules` | Each says to read `AGENTS.md`. Together with AGENTS these were 249 bytes when inspected. These four paths were absent from the root Git index; untracked is distinct from active tracked content. |
| `rule.md`, `vault/rules/rule.md` | Supplemental instruction framework and its ordinary text reference. The vault reference is not a filesystem symlink. Presence does not prove automatic activation. |
| `vault/todo/MASTER_LOOP_PROMPT_AIR.md` | Reusable prompt requesting manual copying into a session. Its instructions are classified as data here. |
| `FABRIC-MASTER-DIRECTIVE.md` | Linked engineering direction, not an include from the current root AGENTS. |
| Other human documentation | May contain guidance, factual claims, examples, or dated plans. This inventory does not infer agent loading from file existence. |
| `vault/verification`, audit/report paths, `audit/context` | Stored evidence or maintained audit context, separated from entrypoints. A path heuristic does not authenticate a generated report or rerun its claims. |
| `.claude/worktrees/*` | Nested snapshots, excluded from active-checkout instruction totals. Their three inspected `.git` pointers could not be resolved locally; ownership tracking is unknown, not proof of deletion or inactivity. |
| `wireguard-go` | Root index gitlink (mode 160000), with a readable nested Git directory. Its README is submodule documentation. `.gitmodules` was absent; the gitlink establishes the boundary. |

No active repository `SKILL.md` was found by the documented match policy. No tool-exposure or actual-read measurement was performed. Nested duplicate hashes show equal bytes only; they do not justify deleting a checkout or a document.

Default Git metadata is read directly from the local index, HEAD, refs, and ignore files without subprocesses. Index v2/v3 checksum validation and split/sparse-index rejection are implemented. Ignore matching is deliberately conservative: quoted patterns, escapes, negations, bracket expressions, double-stars, and trailing whitespace are reported as unsupported. Global excludes are not consulted. A positive simple `.claude/` ignore match is distinguished from an unmatched path whose ignore status remains unknown. Tracked paths take precedence over ignore patterns. `--git` is an explicit opt-in to read-only Git subprocesses for authoritative tracking/ignore decisions; main must offload that invocation too.

## Block accounting and review states

Every nonblank line belongs to a paragraph, list item, table row, heading/separator, or fenced block (through its closing marker or end of file). Claims are stored per occurrence with file hash and one-based source line range. Repeated text is content-addressed in `texts`; occurrence records remain separate across active and nested documents. The document `line_coverage` and summary `all_nonempty_lines_segmented` report accounting, not semantic correctness.

The exact substantive categories are `restates-code`, `mechanically-enforceable`, and `irreducible-judgment`. Descriptions of inspected source can agree with it, contradict it, or have partial support; the separate assertion status records that distinction. A mechanical category identifies a finite potential check and never implies that a gate exists or passed. Open-ended product goals, acceptance standards, policy scope choices, and mixed blocks retain judgment. Selected mixed blocks have separately classified subclaims, including the coverage target.

Structural headings/separators have `category: null`, `is_claim: false`, and explicit nonclaim metadata. Assertions detected in headings are retained as claims. The parser is not a complete Markdown/RST semantic parser: headings can hide assertions, block quotes and tables can combine meanings, and a fenced block may contain several rules. These limits are reported rather than converted into certainty.

A `heuristic-unreviewed` category is only a routing suggestion from text. Most historical documents and nested snapshot blocks remain in that state. Reading a file for inventory is not source verification of every statement inside it. `human-reviewed` means semantic classification was reviewed, not runtime truth. `source-inspected` records an explicit mapping to hashed source ranges. The JSON review summary gives exact counts for these states. Only exact matching document hashes and block IDs preserve manual reviews on regeneration; changed text returns to an unreviewed state. Source evidence is rehashed and stale references require reinspection.

## High-impact source inspections

| Claim area | Inspected source and implication |
| --- | --- |
| Go version | `go.work:1-10` declares Go 1.26.3 and six workspace modules. Four module directives are 1.25.0; protocol and scale_test declare 1.21. The nested bandwidth-test module also declares 1.21 and is outside the workspace use list. CI and release use `go-version-file: go.work`. `DEVELOPER.md:5` mixes a 1.25+ prerequisite with the workspace version, and its CI setup advice at 272-276 is stale. No installed toolchain version was measured. |
| CI and coverage | `.github/workflows/ci.yml` now contains build, vet, fresh test, race, formatting, lint and other jobs. `scripts/check.py` and `Makefile` delegate across workspace modules; default `make test` does not add fresh/race flags, while CI does. The inspected CI/checker has no numeric coverage collection/threshold gate. The 90% requirements in rule.md and the master prompt need an agreed critical-package list, coverage denominator, tags, skips, and a failing gate. This audit makes no coverage measurement. |
| No mocks | `sentry/internal/fflag/engine_test.go:15-60` has a functional in-memory mockStore; `sentry/internal/transport/network_runtime_test.go:411-440` has mockConn. The master prompt at 95 allows functional fakes and real test fixtures while root rule.md uses an absolute ban. `vault/audit/scanner_v3.go` uses keyword/AST heuristics, skips read/parse errors, and reports findings without a failing findings exit; it is not invoked by the inspected CI. Resolve scope before proposing a gate. Naming a test double does not establish a production defect. |
| Performance | `nexus/internal/adaptivetransport/bench_test.go:5-37` and `nexus/internal/cognitive/scheduler_bench_test.go:8-47` are concrete microbenchmark sources. They do not define a world optimum or establish latency within 1ms of a theoretical minimum, memory within 5% of optimum, or production performance. Define workload, hardware, environment, sample policy and defensible reference bounds first. No benchmarks ran here. |
| Wire compatibility | `protocol/message.go:448-570` defines binary codecs and stream frames. Core read/write paths and Sentry read paths explicitly branch between binary and JSON; source inspection supports the existence of fallback branches, not runtime interoperability. `SYSTEM_DESIGN.md:379-380` names `TypeProxyData = "proxy_data"`, while current source defines `TypeProxyOut = "proxy_output"`; the ProxySessionMsg shape is otherwise supported. Existing protocol tests inspected include JSON envelope roundtrips. This sidecar did not install the separate main-owned probe scaffold into the protocol package or execute it. |

Proposed enforcement lives in `claims.json.checks`, with states and source references. Proposed commands are inert text for main to evaluate and offload. They must never be copied from arbitrary repository prose and executed automatically. The inventory recommends no blanket deletion and supplies no causal claim about which text helped or hurt an agent. That requires the main task’s preregistered isolated evaluations and actual exposure logs.

## Reproduction and handoff

`inventory.py` is Python 3.9+ stdlib source. Outputs sort paths and keys, hash raw bytes, normalize block text to LF, and omit timestamps and absolute host paths. The authored artifact bytes were constructed using the same filesystem/parser rules in local Node; Python execution and syntax/runtime verification remain for main to perform on the cluster. No successful CLI/test execution is claimed.

From the repository, main can offload `python3 scripts/audit/inventory.py --root .`, then `python3 scripts/audit/inventory.py --root . --check`, using the required `ms-offload "<command>"` wrapper. `--check` is read-only and exits nonzero for stale outputs. If Git wildmatch precision is needed, offload `python3 scripts/audit/inventory.py --root . --git` with Git metadata available in that checkout. Pull generated files with `ms-pull`. Regeneration after a source/doc change intentionally updates hashes and may invalidate reviews.

Local verification by this sidecar consists of JSON parsing, matching manifest sizes/hashes to filesystem bytes, checking exact nonblank-line coverage and occurrence IDs, checking category/nonclaim fields and references, and rehashing the inspected source evidence. These are data-integrity checks, not an execution result from Python, Go, CI, or the empirical evaluations.
