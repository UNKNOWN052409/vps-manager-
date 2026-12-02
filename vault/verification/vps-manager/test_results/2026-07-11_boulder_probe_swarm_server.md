---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 93
date: 2026-07-11
---

# Boulder: RTT probes + swarm on server path

## Identify
1. SwarmingDownloader was not on HTTP download path
2. Path scores lacked real **connect** RTT (only bulk transfer or cold)
3. Legacy `turboDownload` used shell curl/base64 — theater vs package path

## Fix

### `turbo/probe.go`
- `ProbeCellConnectRTT` — real TCP dial to cell IP:port
- `PreflightDialProbes` — concurrent bounded probes → `RecordPath` + success/fail
- Called from `Downloader.ServeHTTP` before rank

### `Downloader.ServeHTTP`
- Preflight probes when Transport set
- Full-file multi-cell (≥2 cells, ≥1MB, no Range) → `SwarmingDownloader.Download`
- Swarm fail → fall back to chunked Downloader

### `cmd/server/main.go`
- Download share + turbo API use unified `turboDownload(..., transport, coreID)`
- Removed legacy shell-curl chunk implementation

## Evidence
```
go test turbo → PASS (~23s)
go build cmd/server → PASS
BenchmarkDialPathOrder_WithTransport ~283 ns/op
```

Probe tests: local TCP listener success + unreachable timeout + preflight Measured=true.

## Ceiling
| Gate | Status |
|------|--------|
| Real connect RTT samples | ✅ this slice |
| Swarm on hot path | ✅ auto for large full-file |
| World-best multipath fabric | ❌ FALSE |
| Coverage ≥90% Core | ❌ FALSE |

## Organism delta
**Y** — download intent path probes cells, ranks with measured dial, may swarm, learns from outcomes.
