# Deployment validation and recovery

Production readiness is **BLOCKED** as of December 7, 2026. No production deployment was performed. This is a reproduction and operator handoff, with executable validation in scripts/reality and source-bound results in audit/reality/verification-matrix.json.

Read and edit locally. Run shell commands through ms-offload; submit independent jobs with ms-offload "msc rs batch --tasks-file tasks.txt" and retrieve generated evidence with ms-pull. Use a fresh private staging directory for each attempt and exclusive evidence filenames. Frozen archives and failed receipts remain immutable.

The original source05 cohort accepted 21 of 22 jobs. A separate corrected bandwidth compile passed independent review. The original cohort remains rejected. Its selected Go coverage contains 4,294 executed named test/subtest events and 15 skips; these are not 4,294 unique properties or whole-product acceptance. Python and Node results, source hashes and independent reviews are linked in verification-matrix.json.

Rootless bubblewrap was successfully exercised on the authenticated head with the existing nobody account, empty supplementary groups, zero capabilities and private namespaces. Infrastructure04 reused the retained05 binaries and passed 13 checks, failed heartbeat registration, and blocked seven dependent checks. It proved TLS verification, administrator/device authorization boundaries, signed enrollment, invite replay rejection and actual process identities within one private host namespace. It did not prove command execution, timeout cancellation or disconnect cancellation. See workers/infrastructure-04-result.json and its two raw indexes.

Two production defects are under repair in a new source cohort: Sentry startup frames can precede its first authenticated heartbeat, and DDoS request accounting retains completed owners until legitimate traffic is blocked. Keep Nexus registration and authorization gates intact. A future candidate must pass causal regression tests and a newly built real-process probe before these blockers can close. Source05 release/build evidence cannot certify later source edits.

The elastic scheduler core and SSH adapter have separate candidate repairs and tests. Live acceptance is pending. The adapter reserves observed visible capacity, fences one controller, binds source and receipts to authenticated worker namespaces and refuses automatic retries of uncertain started work. Visible quotas do not prove hidden ancestor limits or dedicated entitlement. Process-group cleanup does not prove containment of deliberately detached descendants. Neither physical multi-host independence nor external exactly-once execution has been established.

The latest transport observations are recorded separately in offload-transport-20261207-01.json, offload-connectivity-20261207-01.json and offload-recovery-20261207-01.json. The head recovered after two failures; msc status reported 15 HTTP-serving endpoints, four provider authentication errors and one local head entry. Recheck actual authorized SSH/capacity eligibility before new work. HTTP status is not a CPU entitlement.

Run these existing checks on the candidate source; they are commands to reproduce validation, not a claim that the current evolving tree passed them:

~~~powershell
ms-offload "python3 scripts/check.py modules"
ms-offload "python3 scripts/check.py policy"
ms-offload "python3 -m unittest discover -s scripts/tests -v"
ms-offload "python3 scripts/check.py build --jobs 2 --timeout 600 --report evidence/build.json"
ms-offload "python3 scripts/check.py test --fresh --race --jobs 2 --timeout 600 --report evidence/test-race.json"
ms-offload "python3 scripts/check.py vet --jobs 2 --timeout 600 --report evidence/vet.json"
ms-offload "python3 -m unittest discover -s scripts/reality -p test_packet_worker.py -v"
ms-offload "python3 -m unittest discover -s scripts/reality -p test_elastic_scheduler.py -v"
ms-offload "python3 -m unittest discover -s scripts/reality -p test_elastic_ssh.py -v"
ms-offload "python3 -m unittest discover -s scripts/reality -p test_infrastructure_probe.py -v"
ms-offload "python3 -m unittest discover -s scripts/reality -p test_release_contracts.py -v"
ms-offload "node --test nexus/internal/traceui/api_client_test.cjs"
~~~

scripts/reality/test_infrastructure_localhost.py is a separate rootless sandbox CLI, not a unittest suite. Its actual 18-case resolver and negative-route/read-only checks are retained in the infrastructure04 report. An empty unittest import of this file is not a passing regression run. Preserve nonzero test counts, zero unexpected skips, source maps and raw output for every suite.

Build application binaries in a disposable snapshot with the pinned cached Go toolchain and bounded parallelism, then bind the build bytes to their inputs:

~~~powershell
ms-offload "mkdir -p bin"
ms-offload "go -C nexus build -trimpath -o ../bin/nexus ./cmd/server"
ms-offload "go -C sentry build -trimpath -o ../bin/sentry ./cmd/agent"
ms-offload "python3 scripts/reality/prepare_infra_manifest.py deployment-validation"
~~~

The manifest helper records source and binary hashes; its existence is not a build attestation. Retain actual build argv, environment, toolchain and dependency/cache receipts separately. The verified infrastructure04 drivers under raw/infrastructure04b-20261207-e84278c3 show private staging, expected-head/bwrap checks, privilege drop and cleanup. Preserve those gates when producing a fresh build/run packet. After dropping to the existing unprivileged identity, invoke the supplied probe interface:

~~~text
python3 scripts/reality/infrastructure_probe.py --nexus bin/nexus --sentry bin/sentry --manifest infra-build.json --source-root . --output infrastructure-evidence.json --bwrap /usr/bin/bwrap --deadline 180
~~~

That invocation belongs inside the authenticated offload driver after its privilege drop; invoking the application as root or without namespace isolation does not reproduce the accepted boundary. The probe must return exit0, all required checks PASS, exact source/binary/helper identities, bounded output, process-group cleanup and temporary-state removal. Optional physical multi-host, client-certificate mTLS, privileged LXC/storage and rollback tests remain separate requirements. A single private host with two agents does not satisfy them.

| Runtime input | Source of truth and required operator choice |
| --- | --- |
| Nexus identity, bind and state | nexus/cmd/server/main.go reads NEXUS_AUTH_TOKEN, NEXUS_ID, NEXUS_PORT, BIND_HOST, NEXUS_MEMORY_ONLY and NEXUS_PEERS. Use private disposable cwd/HOME and explicit FABRIC_STATE_DIR, NEXUS_DATA_DIR and FABRIC_BACKUP_DIR for validation. Memory-only mode does not create network or filesystem isolation. |
| TLS | TLS_CERT_PATH/TLS_KEY_PATH select the server certificate. NEXUS_MTLS_CA enables verified client certificates. Supply a trusted certificate chain; leave debug insecure-TLS overrides unset. The infrastructure probe uses a generated local certificate and tests an untrusted client rejection. |
| Device identity | Redeem distinct signed invites into distinct device credentials. An agent receives its device credential through NEXUS_AUTH_TOKEN, with SENTRY_NODE_ID and SENTRY_GROUP bound to enrollment. Keep administrator tokens out of agents and logs. |
| Agent transport and execution | Use WSS with certificate verification and explicit trust. Keep SENTRY_TLS_INSECURE and FABRIC_TLS_INSECURE unset. Use the exact SENTRY_EXEC_WHITELIST required by the test; do not grant wildcard/trusted execution. |
| Extra listeners and persistence | SENTRY_DISABLE_PROXY, SENTRY_DISABLE_STORAGE, SENTRY_STORAGE_DIR and SENTRY_PROBE_PORT affect optional services. The existing probe contains the whole process namespace, including optional listeners; disable unused services explicitly. |

scripts/release.sh defines nine unsigned OS/architecture outputs and checksums. Its output directory is dist and existing outputs are removed, so run it only in an owned disposable snapshot after preserving existing work. The actual source05 matrix build lane and its independent review must be consulted before claiming any artifacts exist. Equivalent parallel matrix builds and an unmodified release.sh invocation are distinct evidence categories. Signing, publishing, tagging and deployment were not performed.

~~~powershell
ms-offload "bash scripts/release.sh"
ms-offload "bash -c 'cd dist && sha256sum --check --strict SHA256SUMS.txt && cmp SHA256SUMS.txt sha256sums.txt'"
~~~

These commands describe unsigned reproduction. A signed release additionally needs the intended operator-approved key, retained signature and independent verification. Fixture signing tests do not supply that proof.

The private preserved baseline is C:/Users/Unkno/.codex/worktrees/project-reality-baseline/20261207-reality-01. Its manifest covers 6,375 files and 2,477,104,753 bytes, including user changes, Git metadata and configuration. Preservation checkpoint03 found all backups intact, no missing baseline files/read errors and no Git metadata changes. Restore individual reviewed paths from snapshot using the manifest; retain the current file before replacement. Do not reset the repository or copy private credentials into distributed source packets. A file backup is not a database/schema or live-service rollback rehearsal.

Deployment remains gated on the repaired current source, source-bound regressions and real-process acceptance, complete release provenance, rollback/state compatibility and the unresolved coverage/capability work in blockers-deployment.json. A clean build does not close these gates.


## 2026-12-08 current-source checkpoint

The current source10 packet is sealed at `audit/reality/raw/source10/source10-sealed-final-20261208` with 950 source files, 39,757,540 source bytes, archive SHA256 `868b972d6d4765159ae96bcbcbbc75aa0b9ad1bb2c5df25a1627e43151d29664`, and source-closure SHA256 `39b865ae8ceeec8a9962c491d36f5672245b5aff7eb0fcd59606d2d9dcf185c4`. Its authorization targets `vps-5a8c6940` and binds the current plan, driver, worker, snapshot tool and prerequisites.

The current-source integration remains **BLOCKED**. The prescribed `ms-offload` path first failed because the local launcher could not resolve `ssh`; the allowed recovery launch reached the wrapper but returned no remote driver output, completion marker or generated receipts. The single `ms-pull` recovery returned only the staged packet and launcher logs. Consequently there is no current-source build, test, real-Sentry application probe, rootless proof, process cleanup receipt or deployment approval. See `audit/reality/workers/source10-integration-blocked.json` (SHA256 `ae65cd6d5ea6a99aa86b17e7a7f3dfc945c2f323f3af0d52d05594f29de44321`).

Do not infer current-source acceptance from the sealed packet or from earlier source08/source09 evidence. Resolve the transport and run the existing source10 driver on the authorized head, then pull and independently inspect the generated receipts before changing `MISSION_INCOMPLETE` or `NOT_ESTABLISHED`.
