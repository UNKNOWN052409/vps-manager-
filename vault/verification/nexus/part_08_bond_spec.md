# Part 8: Bond Protocol Specification

## Overview
The Bond Protocol defines how multiple VPS tunnels multiplex over a single UDP port using 5-tuple hashing with weighted-round-robin fallback. No kernel modules, no TUN devices, no root required.

## Architecture

```
Client App → TunnelBond → single UDP :37893
                ├── VPS 1 (streamID 1)
                ├── VPS 2 (streamID 2)
                └── VPS 3 (streamID 3)
```

## Key Components

### TunnelBond
- **Package**: `internal/bandwidth_merger/bond`
- **Purpose**: Main bonding instance managing peers and multiplexing
- **Port**: Default `37893` (configurable via `BOND_PORT` env)
- **Auth**: 32-byte hex token (generated via `GenerateToken()`)

### Packet Format
- **Magic**: 4-byte header magic
- **Version**: Protocol version byte
- **Flags**: Probe, Data, ProbeOK flags
- **StreamID**: Per-peer stream identifier (uint32)
- **Seq**: Sequence number for ordering
- **Ts**: Nanosecond timestamp for RTT calculation

### Connection Flow
1. `New(port)` → create bond instance
2. `Start()` → bind UDP port, start readLoop + probeLoop goroutines
3. `AddPeer(addr, token, weight)` → register VPS peer
4. `Stop()` → close connection, stop goroutines

## Test Coverage: 92.9%
- **Functions at <100%**: probeLoop (75%), GenerateToken (75%), Connect (83.3%), NewBondServer (83.3%), Start (71.4%), InitFromEnv (61.5%)
- **Remaining gaps**: crypto/rand error paths (untestable), probeLoop goroutine edges, InitFromEnv network-dependent paths

## Edge Cases
- Port in use → `Start()` returns error
- Empty BOND_SERVER → `InitFromEnv()` returns nil
- Nil auth → accept-all verifier created
- Zero port → defaults to 37893
- Unresolvable address → `Connect()` returns error

## Roadmap Reference
- Part 8: Bond Protocol (this document)
- See `nexus/internal/bandwidth_merger/bond/bond.go` for implementation
