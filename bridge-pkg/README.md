# @fabric/bridge

**Kernel-level VPS connector.** Connect all your VPS nodes with one command.

```
npx @fabric/bridge connect vps.example.com:37893 <token>
```

**No full codebase download. No 301MB tarball.** A ~500KB Go binary + ~2KB JS wrapper.

## Usage

```bash
# Connect to a VPS node
npx @fabric/bridge connect <url> <token>

# Check connection status
npx @fabric/bridge status

# List connected VPS nodes
npx @fabric/bridge ls

# Disconnect
npx @fabric/bridge disconnect <vps-id>
```

## How It Works

1. `npx @fabric/bridge` downloads a ~500KB Go binary for your platform (Windows/Linux/macOS, amd64/arm64)
2. Binary validates SHA256 checksum
3. Binary establishes a kernel-level UDP tunnel bond to your VPS — no root, no kernel modules
4. Traffic is multiplexed across multiple VPS connections with weighted-round-robin + 5-tuple hashing

## Architecture

```
npx @fabric/bridge connect host:port <token>
       │
       ├── download-and-run.js (~2KB) — detects platform, downloads, validates
       └── fabric-bridge binary (~500KB) — UDP tunnel bond
              ├── VPS 1 (streamID 1)
              ├── VPS 2 (streamID 2)
              └── VPS 3 (streamID 3)
```

## Size

| Component | Size |
|-----------|------|
| `npx @fabric/bridge` package | ~2KB |
| fabric-bridge binary (linux) | ~500KB |
| fabric-bridge binary (windows) | ~500KB |

Total on-disk after first run: **~500KB**.

## Requirements

- Node.js >= 14 (for `npx`)
- Network access to fabric-bridge CDN (first run only)
- UDP port 37893 open (for tunnel mode)

## Links

- [Specification (Part 16: RFC)](https://github.com/fabric-bridge/bridge/docs/rfc.md)
- [Bandwidth Math (Part 17)](https://github.com/fabric-bridge/bridge/docs/math.md)
- [Operator's Guide (Part 18)](https://github.com/fabric-bridge/bridge/docs/guide.md)
