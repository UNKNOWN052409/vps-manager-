# Part 18: Operator's Guide — Bandwidth Merger

## Overview
This guide covers operational commands, health checks, and troubleshooting for the bandwidth merger. All commands assume `fabric` CLI or `fabric-bridge` binary installed.

## Quick Start

```bash
# Connect to a VPS node
fabric-bridge connect vps.example.com:37893 <64-char-hex-token>

# Check status
fabric-bridge status

# List connected VPS nodes
fabric-bridge ls

# Disconnect
fabric-bridge disconnect
```

## One-Command Connect (npx)

```bash
npx @fabric/bridge connect <api-key>
```

Zero install. Downloads ~500KB binary on first run.

## Connection Modes

### Tunnel Mode (default)
- Direct UDP on port 37893
- No kernel modules, no root
- Fastest path for VPS → VPS

### Proxy Mode (fallback)
- SOCKS5 proxy on 127.0.0.1:1080
- Use when UDP is blocked
- Configure browser/system proxy

## Health Checks

### Bond Health
```bash
fabric-bridge status
```
Expected output:
```
Connected to: vps.example.com:37893
UDP Port: 37893
Peers: 3
Running: true

Peer Details:
  - vps1.example.com (stream 1, weight 10)
  - vps2.example.com (stream 2, weight 20)
  - vps3.example.com (stream 3, weight 30)
```

### Run Tests
```bash
cd nexus && go test ./internal/bandwidth_merger/... -count=1
```

### Coverage Report
```bash
cd nexus && go test -coverprofile=cover.out ./internal/bandwidth_merger/... && go tool cover -func=cover.out
```

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `BOND_PORT` | `37893` | UDP port for bond protocol |
| `BOND_TOKEN` | — | 32-byte hex auth token |
| `BOND_SERVER` | — | Server address for auto-connect |
| `FABRIC_CORE` | `localhost:9092` | Core API address |
| `FABRIC_TOKEN` | — | API auth token |

## Troubleshooting

### Port Already in Use
```bash
netstat -tulpn | grep 37893
```
Change port: `export BOND_PORT=37894`

### Connection Refused
- Verify server is running: `fabric-bridge status`
- Check firewall: ensure UDP port 37893 is open
- Try proxy mode: `fabric-bridge connect wss://hub.fabric.dev/connect <token>`

### High Loss or RTT
```bash
# Check per-peer metrics
fabric-bridge status
# Look for peers with high loss_pct or rtt_ms
```

### Token Invalid
```bash
# Generate new token
head -c 32 /dev/urandom | xxd -p
# Or use fabric CLI
fabric token generate
```

## Performance Tuning

### Peer Weights
Weights control traffic distribution. Higher weight = more traffic.

```go
bond.SetWeightsByStreamID(map[uint32]int{
    1: 10,  // VPS 1: 10 units
    2: 20,  // VPS 2: 20 units (2x traffic)
    3: 30,  // VPS 3: 30 units (3x traffic)
})
```

### Probe Interval
Default: 5 seconds. Adjust for faster failover vs lower overhead.

### EWMA Alpha
Default: 0.125. Lower = smoother but slower response to changes.

## Roadmap Reference
- Part 18: Operator's Guide
- See `nexus/cmd/fabric-bridge/main.go` for bridge binary
- See `nexus/internal/bandwidth_merger/bond/bond.go` for bond protocol
