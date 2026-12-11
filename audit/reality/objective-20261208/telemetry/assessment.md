# Dashboard telemetry repair — 2026-12-08

Implemented directly in `D:\all project\vps manager-latest`, within the two authorized write scopes. Runtime verification is pending the main ms-cluster batch.

Three source-confirmed defects remained in the dirty baseline:

- Duplicate node IDs biased fleet counts and averages. The concrete five-observation fixture produced total 5 / CPU average 52; the repair yields three identities / two accepted samples / average 50, with one ambiguous peer identity kept unknown.
- `/api/mesh` exposed summed offerings, including disconnected nodes, as a reservoir. Available capacity now stays `null` / `unknown`; separate totals are explicitly `reported_unverified` local inventory including inactive nodes. Empty and invalid inventory stays unknown. Original reported capacity age, sources and uncertainty remain visible.
- Confirmed disconnect provenance disappeared in local/peer dashboard snapshots. The repair preserves it, exposes sample freshness separately from connection state and reported fleet status, and excludes confirmed disconnects from ALIVE CPU/RAM averages. Recent historical measurements remain distinguishable from missing/stale measurements. Measured zero remains known zero.

The browser now shows heartbeat/connection provenance, duplicate/conflict counts and “Reported alive.” Existing browser validators accept the added JSON keys.

Changed existing files: `handler.go`, the prior untracked `metrics.go`, and `dashboard.html`. Added `telemetry.go` and four HTTP regression cases in `telemetry_reality_test.go`. All are under `nexus/internal/dashboard/`.

Ten dashboard preimages were captured and hashed before editing, including dirty and untracked inputs. The other seven captured files retain their original hashes. There was no reset, clean, checkout, commit or formatting beyond the four edited/added Go files. See [preimages.json](preimages.json) and [source-hashes.json](source-hashes.json) for exact before/after SHA256 values. Read-only fleet, protocol, sentry, server and browser paths and their hashes are recorded there and in [assessment.json](assessment.json).

No tests, builds or heavy checks ran locally, and this worker submitted no offload. Local checks were limited to formatting/parsing, a tracked-input whitespace check, source inspection and hash preservation.

Run these once through the **main ms-cluster batch**, from the synchronized repository root:

```sh
bash audit/reality/objective-20261208/telemetry/cluster-checks.sh baseline
bash audit/reality/objective-20261208/telemetry/cluster-checks.sh repaired
```

The baseline command uses Go `-overlay` with captured dirty source; it must compile and fail the new observable assertions (expected exit 1). A build/toolchain failure is insufficient. The repaired command runs a single focused race-enabled selection of the new cases and affected existing contracts (expected exit 0). These are independent baseline/current-source tasks for the main batch, not retry attempts or full suites. Go 1.26.3, Python 3 and the repository workspace dependencies are required. Preserve logs and source hashes; do not retry a failed offload. The script contains the exact Go commands and selectors.

Remaining risks: server-owned `/api/reservoir` still exposes raw fleet totals outside this write scope; peer identities and capacity reports remain untrusted; ambiguous identities may be undercounted; external `/api/mesh` consumers must handle a null reservoir. Fleet state does not prove connection availability. No deployment or production telemetry was inspected. Existing fixtures remain regression material, and neither a passing runtime test nor production capacity is claimed.
