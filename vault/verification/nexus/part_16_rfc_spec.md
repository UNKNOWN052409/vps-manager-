# Part 16: Fabric RFC Specification

## Overview
The Fabric RFC (Remote Function Call) protocol defines how bonded VPS nodes communicate health, capability, and bandwidth metadata over a lightweight UDP-based protocol.

## Wire Format

### Packet Header (26 bytes)
```
Offset  Size  Field     Description
─────────────────────────────────────
0       4     Magic     "FTBD" (0x46544244)
4       1     Version   Protocol version (currently 1)
5       1     Flags     Probe=0x01, ProbeOK=0x02, Data=0x00
6       4     StreamID  Per-peer stream identifier
10      8     Seq       Sequence number (monotonic per stream)
18      8     Ts        Nanosecond timestamp (UnixNano)
```

### Packet Types

**Probe (Flag 0x01)**
```
Header (26B) + Payload (8B send timestamp)
```
Sent every 5 seconds by client to each peer.

**ProbeOK (Flag 0x02)**
```
Header (26B) + Payload (8B bandwidth bps)
```
Server echoes back client's timestamp + bandwidth estimate.

**Data (Flag 0x00)**
```
Header (26B) + Payload (variable)
```
Authenticated data packets bridged to bandwidth proxy.

## Protocol Flow

```
Client                        Server
  │                             │
  ├── Probe (streamID, seq, ts)─┤
  │                             ├── ProbeOK (ts, bw_estimate)
  │←────────────────────────────┤
  │                             │
  ├── Probe (token in payload)──┤  (authentication)
  │←── ProbeOK (authenticated)──┤
  │                             │
  ├── Data ─────────────────────┤
  │←── (Data forwarded to proxy)┤
  │                             │
```

## Auth Mechanism
- 32-byte (64 hex char) token
- Token sent in first probe payload
- Server uses `AuthVerifier` interface for validation
- Accept-all mode for testing (nil verifier)

## Transport
- Single UDP port (default 37893)
- No kernel modules, no root required
- WebSocket fallback planned (not yet implemented)

## Roadmap Reference
- Part 16: RFC Specification
- See `nexus/internal/bandwidth_merger/bond/bond.go`
