# Kernel Bridge Design — `@fabric/bridge`

## Problem
Connecting VPS nodes currently requires the full 301 MB codebase download. Each VPS needs Go toolchain, all dependencies, and the complete Fabric monorepo. This is impractical for:
- CI/CD pipelines
- Ephemeral containers
- Edge deployment (Raspberry Pi, low-memory VPS)
- Rapid prototyping

## Solution: Kernel Bridge

A **sub-1 MB, single-command connector** that links VPS nodes without downloading the full codebase.

## Architecture

```
$ npx @fabric/bridge connect <api-key>

┌─────────────────┐     ┌────────────────┐     ┌──────────────┐
│   npm package   │────▶│   Go binary    │────▶│   VPS Node   │
│   (~6-10 KB)    │     │  (~500 KB)     │     │   (remote)   │
│   package.json  │     │  fabric-bridge │     │              │
│   postinstall   │     │  (statically   │     │  Bandwidth   │
│   → download    │     │   linked)      │     │  Merger      │
│     binary      │     │                │     │  Protocol    │
└─────────────────┘     └────────────────┘     └──────────────┘
```

## Components

### 1. npm Package (`@fabric/bridge`) — 6-10 KB
- Pure JavaScript/TypeScript wrapper
- `postinstall` script downloads platform-specific Go binary
- No native dependencies
- Falls back to `npx --package @fabric/bridge` for zero-install

**Commands:**
```bash
# Connect to VPS node (single command)
npx @fabric/bridge connect <api-key>

# List connected VPS
npx @fabric/bridge ls

# Check status
npx @fabric/bridge status

# Disconnect
npx @fabric/bridge disconnect <vps-id>
```

### 2. Go Binary (`fabric-bridge`) — ~500 KB
- Statically linked, single binary
- Extracted from existing `internal/bandwidth_merger/bond/bond.go`
- Implements only: WireGuard gateway, bond protocol, bandwidth merger client
- No TUN devices, no kernel modules, no root

**Built from source:**
- `internal/bond/bond.go` — simplified bond client
- `internal/wireguard/gateway.go` — WireGuard gateway
- `internal/bandwidth_merger/bond/bond.go` — bond protocol

### 3. Bridge Protocol
- Single UDP port (default 37893)
- 5-tuple hashing for stream multiplexing
- 32-byte hex auth token
- Probe-based health checking (5s interval)
- EWMA RTT/loss tracking

## Security

- Auth token never stored on disk
- Ephemeral session per connection
- Rate-limited at 10 req/s per IP
- Nonce-based replay protection

## Distribution

- Binary hosted on GitHub Releases
- Platform builds: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64
- npm package published as `@fabric/bridge`
- CDN fallback for `npx` without download

## File Tree

```
@fabric/bridge/
├── package.json          # ~1KB
├── bin/cli.js            # ~2KB (CLI entry point)
├── lib/download.js       # ~2KB (binary downloader)
├── lib/bridge.js         # ~3KB (protocol client)
└── README.md             # ~2KB
```

## Implementation Plan

1. **Phase 1**: Extract Go binary from existing `bond` and `wireguard` packages
2. **Phase 2**: Create npm package with binary downloader
3. **Phase 3**: Test on Lightning Studio with real VPS connections
4. **Phase 4**: Publish to npm and GitHub Releases

## Roadmap Reference

- See `nexus/internal/bandwidth_merger/bond/bond.go` for bond protocol
- See `nexus/internal/wireguard/gateway.go` for WireGuard gateway
- See `nexus/internal/bond/bond.go` for simplified bond client
