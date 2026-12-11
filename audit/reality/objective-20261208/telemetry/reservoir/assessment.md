# Reservoir extension — 2026-12-08

Implemented directly in `D:\all project\vps manager-latest`; reservoir sources are frozen for main's validation. Changed files, all in `nexus/cmd/server`: `handlers_data.go`, new `reservoir_telemetry.go`, and new `reservoir_reality_test.go`. The existing handler's preimage and SHA-256 were captured before editing; original line endings were preserved. [assessment.json](assessment.json) records examined paths, frozen hashes, test requirements, and detailed residuals. Accepted dashboard work and execution scheduling were untouched.

Concrete defect: the old endpoint counted a disconnected node's stale offer as raw reservoir capacity and emitted unproven numeric zeros. The HTTP regression supplies fresh 4-core and disconnected, ten-minute-old 6-core reports, updating the fresh identity twice. Ten cores are now explicitly unverified reported inventory; **available capacity is null with a reason and scope**. This is source evidence plus a pending fixture regression, not production evidence.

The response separates reported, configured, and available resources. Missing configuration provenance, an authenticated eligible reservation snapshot, and independent resource proof remain explicit unknowns. Per-node metrics preserve collection time and validity; stale, missing, invalid, or confirmed-disconnected values become null with reasons, while measured zero stays zero. Missing/zero legacy offer fields, incomplete reports, and overflow cannot become fabricated totals. Capacity envelopes retain their own age, sources, measured zero, and uncertainty. Known empty inventory differs from unavailable inventory.

**Validation pending main's ms-cluster batch.** No tests, builds, suites, or offloads were launched here. Only source inspection, hashes, targeted formatting, and handler whitespace verification ran locally. Main reports the offline cache at `/tmp/session25-modules-20261208` contains SQLite/libc; that cache was not independently checked here. Six test roots use this exact selector, from the repository root on the cluster:

```sh
GOMODCACHE=/tmp/session25-modules-20261208 GOPROXY=off GOSUMDB=off go test -race -count=1 -timeout=10m -run '^TestReservoirReality' ./nexus/cmd/server
```

Main's all-Nexus batch can subsume this focused command; do not duplicate it. Optional old-handler reproduction and all six root names are in the JSON. `baseline-overlay.py` prepares an unchanged-preimage Go overlay without editing sources. A valid baseline result must execute the named test and fail on the old payload; compile/dependency errors are inconclusive. No offload retry loop.

Actual residuals:

- **Wiring:** the route still receives only fleet and user/session authentication. Device-authenticated WebSocket registration and a real `CellPool` reservation ledger exist elsewhere, but neither supplies an authenticated, fresh, eligible reservation snapshot here. `reservoir` remains unknown.
- **Configuration/proof:** no trusted configuration provenance or independent resource attestor is wired. `CellPool` capacity is advertised; alternate IDs cannot prove distinct physical hosts. Other callers of raw `fleet.GetReservoir` remain outside this repair.
- **Consumer:** read-only `nexus/cmd/fabric/main.go` inspection found null aggregate handling but unchecked per-node numeric assertions that display null as zero. This presentation defect remains. No JS/TS/TSX/HTML reservoir caller was found in the searched client, trace UI, or dashboard paths.
- **Other claim:** `downloadCapacitySnapshot` still derives `ready_for_10gbps` from `FABRIC_PUBLIC_EDGE_DOWNLOAD` and `FABRIC_PUBLIC_DOWNLOAD_CAPACITY_MBPS`; absent/invalid configured Mbps becomes zero. Its truth text requires benchmark proof; this work established no measured throughput.
- **Evidence:** compile/race/integration results and live production reachability remain unverified here. Existing and new fixture results must retain their fixture classification.
