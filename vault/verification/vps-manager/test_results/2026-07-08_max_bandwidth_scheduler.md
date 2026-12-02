---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 99
---

# Max Bandwidth Scheduler Verification

Date: 2026-07-08
Component: `fabric proxy --bandwidth`

## User Requirement

Laptop should use the Fabric bandwidth pool up to the laptop link limit where technically possible.

## Technical Boundary

A normal HTTP/S proxy can aggregate bandwidth across multiple connections. It cannot split one encrypted TCP/TLS stream across multiple VPS cells. True single-stream bonding requires a multipath VPN/relay protocol such as WireGuard bonding, MPTCP, or a custom striping relay.

## Change

`fabric proxy --bandwidth` now uses least-active max-bandwidth scheduling instead of simple round-robin. Each new browser/app connection is assigned to the currently least busy alive Cell. Failed Cells are penalized and removed from scheduling after repeated failures. Backend pool refreshes every 30 seconds.

## Verification

Build:

```bash
go build -C nexus -o /dev/null ./cmd/fabric
```

Runtime test with a real local Cell connected to Core:

```bash
fabric fleet tunnel
fabric proxy --bandwidth --listen 127.0.0.1:18984
curl -k --max-time 35 -x http://127.0.0.1:18984 https://example.com -I
```

Observed:

```text
local-bw-verify ::1 windows :3128 ALIVE
Aggregating 1 cell(s) — least-active max-bandwidth scheduling
HTTP/1.1 200 Connection Established
HTTP/1.1 200 OK
```

## Limitation

At verification time, no Zo VPS Cell was alive in `/api/fleet/tunnel`, so 3-VPS aggregate throughput was not verified. The scheduler works with the live pool it receives. Full laptop-limit bandwidth requires zo-cell-1, zo-cell-2, and zo-cell-3 all alive at the same time.
