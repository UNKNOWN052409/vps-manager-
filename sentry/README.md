# OmegaVPS Sentry

**Distributed VPS management agent mesh** — deploy sentry agents on your VPS fleet, manage them from a single laptop client. File operations bypass the control plane (Nexus) and talk directly to nodes.

## Architecture Overview

```
┌─────────────────┐         ┌──────────────────┐         ┌─────────────────┐
│  Laptop Client   │ ◄──WS──►   Nexus Server    │ ◄──WS──►   Sentry Agent   │
│  (cmd/client)   │         │ (control plane)   │         │ (cmd/agent)     │
└────────┬────────┘         └──────────────────┘         └────────┬────────┘
         │                                                        │
         └────────────── HTTP (WebDAV) ──────────────────────────┘
                  Direct-to-Node file ops (bypass Nexus)
```

- **Sentry Agent** (`cmd/agent`) — runs on each VPS. WebSocket client to Nexus. Executes commands, manages workloads, serves WebDAV storage. 2828-line monolith.
- **Fabric Agent** (`cmd/fabric-agent`) — modular replacement for the old sentry agent. Uses `internal/bootstrap` to wire up all modules. Target for production migration.
- **Client** (`cmd/client`) — laptop-side CLI. Connects to Nexus, issues commands, and talks DIRECTLY to VPS nodes for file ops (bypassing Nexus latency).
- **Nexus** — central control plane (separate repo: `github.com/omega-vps/nexus`). Routes commands, stores state, manages the mesh.
- **Watchdog** (`cmd/watchdog`) — ultra-light process supervisor (<3MB binary, <2MB RSS). Monitors services and restarts on crash.
- **Studio Manager** (`cmd/manager/studio_mgr.py`) — headless Lightning AI studio manager for deploying sentry agents inside GPU studios.
- **Protocol** (`github.com/omega-vps/protocol`) — shared message types between Nexus, sentry agents, and clients.

## Directory Structure

```
├── cmd/
│   ├── agent/             # Sentry agent (production — 2828-line monolith)
│   ├── client/            # Laptop CLI client
│   ├── fabric-agent/      # Modular agent (future replacement)
│   ├── lightning/         # Lightning AI bridge scripts
│   ├── manager/           # Studio manager (Python)
│   └── watchdog/          # Process supervisor
├── internal/
│   ├── api/               # HTTP/REST/WebSocket handlers
│   │   ├── config/        # API config handler
│   │   ├── rest/          # REST API implementation
│   │   └── ws/            # WebSocket API handler
│   ├── audit/             # Structured audit logging
│   ├── auth/              # Authentication (token-based)
│   ├── authz/             # Authorization (capability-based)
│   ├── bootstrap/         # System initialization & wiring
│   ├── capability/        # Capability registry
│   ├── certs/             # TLS certificate management
│   ├── cli/               # Phase 2 CLI command registry
│   ├── command/           # Command registry & dispatch
│   ├── compat/            # Go version compatibility shims
│   ├── config/            # Configuration management
│   ├── di/                # Dependency injection container
│   ├── env/               # Environment detection
│   ├── events/            # Event bus
│   ├── executor/          # Process execution (ManagerImpl + ProcessRuntime)
│   ├── ext/               # Extensions/plugin loading
│   ├── fabric/            # Public-facing API facade
│   ├── fflag/             # Feature flags
│   ├── fflags/            # Compile-time feature gate
│   ├── filesystem/        # Filesystem operations (read, write, watch)
│   ├── health/            # Health checking
│   ├── identity/          # Node identity management
│   ├── lifecycle/         # Application lifecycle management
│   ├── linux/             # Linux-specific (cgroups, netlink, namespaces, sysfs)
│   ├── logging/           # Logging framework
│   ├── metrics/           # Metrics collection & export (Prometheus)
│   ├── observability/     # Observability pipeline (trace, metrics, logs)
│   ├── perform/           # Performance primitives (pools, ring buffers, batching)
│   ├── platform/          # Platform/distro detection
│   ├── plugin/            # Plugin system
│   ├── recovery/          # Panic recovery & crash handling
│   ├── resource/          # Resource engine (CPU, memory, disk management)
│   ├── rpc/               # RPC framework
│   ├── runtime/           # Runtime environment
│   ├── sdk/               # SDK for extensions
│   ├── secrets/           # Secrets management
│   ├── security/          # Security utilities
│   ├── session/           # Session management
│   ├── state/             # State management
│   ├── storage/           # Storage abstraction (filesystems, mounts)
│   ├── task/              # Task scheduling & execution
│   ├── terminal/          # Terminal/PTY support
│   ├── transport/         # Transport layer (WebSocket, connection pooling)
│   ├── watchdog/          # Watchdog health monitoring
│   └── workload/          # Workload management (Lightning AI, Colab, custom)
└── go.mod
```

## Getting Started

### Prerequisites

- Go 1.25+
- Linux (for cgroups, namespaces, netlink features) or Windows/macOS (limited)
- Protocol dependency: `github.com/omega-vps/protocol` (set `replace` directive in `go.mod`)

### Build

```bash
# Agent
go build -o sentry-agent ./cmd/agent

# Modular fabric agent
go build -o fabric-agent ./cmd/fabric-agent

# Client
go build -o sentry-client ./cmd/client

# Watchdog
go build -ldflags="-s -w" -o watchdog ./cmd/watchdog
```

### Run Agent

```bash
# Basic — connect to Nexus
./sentry-agent --server wss://nexus.example.com/ws --token YOUR_TOKEN

# With node ID and group
./sentry-agent --server ws://localhost:8080/ws --token mytoken \
  --id node-1 --group production

# Environment variables (alternative to flags)
export NEXUS_ADDRESS=wss://nexus.example.com/ws
export SENTRY_TOKEN=YOUR_TOKEN
./sentry-agent
```

### Run Client

```bash
./sentry-client --server ws://localhost:8080/ws --name "my-laptop"
```

## Key Features

### Agent Command Executor (cmd/agent/main.go)
The sentry agent's `Executor` handles 20+ command actions:

| Action | Description |
|--------|-------------|
| `exec` | Run shell command (whitelist-gated) |
| `write_file` | Write file (base64 + SHA256 verification) |
| `read_file` | Read file (base64, size-limited) |
| `write_file_chunk` | Chunked file write for large transfers |
| `delete_file` | Remove file |
| `mkdir` | Create directory |
| `turbo_fetch` | Range-request HTTP download (64MB chunks) |
| `optimize` | Auto-cache cleanup (distro-aware) |
| `restart_service` | Restart system service |
| `shutdown` | Graceful shutdown |
| `restart_vps` | Reboot VPS |
| `self_update` | Download + replace + re-exec binary |
| `deploy_watchdog` | Deploy process supervisor |
| `quarantine_peer` | Block/unblock IP via firewall (distro-aware: iptables, nftables, ufw, firewalld) |
| `deploy_workload` | Deploy Lightning AI/Colab/custom workload |
| `remove_workload` | Remove workload |
| `list_workloads` | List deployed workloads |
| `open_data_channel` | Direct peer-to-peer TCP file transfer |
| `edge_cache_start` | Start edge caching HTTP server |

**Security:** All `exec` commands checked against a whitelist (`SENTRY_EXEC_WHITELIST`). By default only monitoring commands are allowed. Set `FABRIC_TRUSTED_EXEC=1` for unrestricted admin mode.

### Modular Fabric Agent (cmd/fabric-agent/)
Clean entry point using `internal/bootstrap` to wire up all modules via DI container. Produces the `fabric.Runtime` aggregate API:

- `Process` — process lifecycle, groups, restart policies
- `Task` — task scheduling & execution
- `Resource` — CPU, memory, disk resource management
- `Network` — transport layer connection management
- `Filesystem` — read/write/list/delete/mkdir
- `Monitor` — Prometheus metrics export
- `Scheduler` — queue statistics
- `Policy` — resource policy admission control
- `Health` — watchdog health status
- `Linux` — kernel feature detection

### Watchdog (cmd/watchdog)
Ultra-light process supervisor (<3MB static binary). Monitors services and restarts on crash.

```bash
WATCHDOG_SERVICES=cloudflared,frpc,omegavps-sentry
WATCHDOG_CONFIG=/etc/watchdog/services.conf

# Config file format:
# service-name:/usr/bin/command args...
```

### Process Runtime (internal/executor)
Two-layer architecture:
- **ManagerImpl** — synchronous/async process execution, shell commands, process tracking, signal handling
- **ProcessRuntime** — extends ManagerImpl with process groups, restart policies (never/on-failure/always/exponential-backoff), zombie reaping, exit history tracking

### Resource Engine (internal/resource)
- **ResourceInventory** — discovers CPU, memory, disk, NUMA topology
- **CPUManager** — cgroup v2 CPU quota/affinity/weight control
- **MemoryManager** — cgroup v2 memory limits, swap limits, pressure monitoring
- **StorageManager** — mount discovery, disk usage, block device info
- **PolicyEngine** — admission control based on resource policies (memory, disk limits)

### Transport (internal/transport)
- **WSDialer** — WebSocket transport over gorilla/websocket
- **ManagerImpl** — connection state machine (disconnected → connecting → connected → reconnecting)
- **ConnectionPool** — reusable connection pool with TTL, idle timeout, reaper
- **PortManager** — port allocation and reservation
- **DNSManager** — caching DNS resolver
- **BandwidthMonitor** — per-connection byte/packet counters
- **InterfaceDiscoverer** — network interface discovery

### Performance Primitives (internal/perform)
- `ObjectPool[T]` — typed generic sync.Pool wrapper
- `BufferPool` — size-bucketed byte buffer reuse
- `RingBuffer[T]` — lock-free SPSC ring buffer
- `BatchCollector[T]` — time/size-based batch flushing
- `Throttle` — token-bucket rate limiter
- `Pipeline[T]` — async multi-stage processing pipeline
- `Counter`, `AtomicBool` — lock-free primitives

### Fabric Public API (internal/fabric)
The `fabric.Runtime` aggregates all subsystems into a single versioned API (`v1.0.0`). Created via constructor injection — any nil subsystem is gracefully disabled.

### Dependency Injection (internal/di)
Constructor-based DI container with singleton/transient lifetime management and lifecycle hooks (`OnStart`/`OnStop`).

## Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `NEXUS_ADDRESS` | `wss://localhost:8443/ws` | Nexus server WebSocket URL |
| `SENTRY_TOKEN` | — | Auth token for Nexus |
| `SENTRY_NODE_ID` | (hostname) | Node identifier |
| `SENTRY_GROUP` | `default` | Node group |
| `SENTRY_EXEC_WHITELIST` | (50 built-in commands) | Comma-separated allowed exec commands |
| `FABRIC_TRUSTED_EXEC` | `0` | `1` = unrestricted exec mode |
| `FABRIC_TLS_INSECURE` | `0` | Skip TLS verification (dev only) |
| `FABRIC_CELL_MIRROR` | GitHub raw | Binary download mirror for self_update |
| `FABRIC_EDGE_CACHE_DIR` | `/tmp/fabric-edge-cache` | Edge cache storage directory |
| `WATCHDOG_SERVICES` | `cloudflared,frpc,omegavps-sentry` | Services for watchdog to monitor |

## Platform Support

- **Linux** (primary) — full feature set: cgroups v2, namespaces, netlink, sysfs, iptables/nftables
- **macOS** — partial: process execution, filesystem, metrics (no cgroups, no namespaces)
- **Windows** — partial: process execution, filesystem (no Linux-specific features)

Distro-aware: Ubuntu/Debian (apt), Arch (pacman), Alpine (apk), Fedora/RHEL (dnf). Init system detection: systemd, openrc.

## License

Proprietary — OmegaVPS Internal
