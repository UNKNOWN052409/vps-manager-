# Architecture Guide — OmegaVPS Sentry

## System Architecture

The sentry codebase is a **layered, modular Go monolith** organized into three tiers:

```
┌──────────────────────────────────────────────────────────┐
│                    Entry Points (cmd/)                     │
│  agent ── fabric-agent ── client ── watchdog               │
└──────────────────────┬───────────────────────────────────┘
                       │
┌──────────────────────▼───────────────────────────────────┐
│             Public API Facade (internal/fabric)            │
│  Process · Task · Resource · Network · Filesystem          │
│  Monitor · Scheduler · Policy · Health · Linux             │
└──────────────────────┬───────────────────────────────────┘
                       │
┌──────────────────────▼───────────────────────────────────┐
│              Internal Subsystems (internal/*)              │
│                                                           │
│  ┌─────────────────────────────────────────────────────┐  │
│  │  Layer 0: Foundation                                 │  │
│  │  config · di · env · logging · events · state        │  │
│  └─────────────────────────────────────────────────────┘  │
│  ┌─────────────────────────────────────────────────────┐  │
│  │  Layer 1: Identity & Security                        │  │
│  │  identity · auth · authz · certs · secrets · session │  │
│  └─────────────────────────────────────────────────────┘  │
│  ┌─────────────────────────────────────────────────────┐  │
│  │  Layer 2: Environment & Lifecycle                    │  │
│  │  lifecycle · metrics · platform · capability · fflag │  │
│  └─────────────────────────────────────────────────────┘  │
│  ┌─────────────────────────────────────────────────────┐  │
│  │  Layer 3: Communication                              │  │
│  │  transport · rpc · api (rest/ws/config)              │  │
│  └─────────────────────────────────────────────────────┘  │
│  ┌─────────────────────────────────────────────────────┐  │
│  │  Layer 4: Execution                                  │  │
│  │  executor · command · filesystem · storage           │  │
│  │  terminal · workload · task · linux · resource       │  │
│  └─────────────────────────────────────────────────────┘  │
│  ┌─────────────────────────────────────────────────────┐  │
│  │  Layer 5: Observability                              │  │
│  │  health · recovery · audit · logging · observability │  │
│  └─────────────────────────────────────────────────────┘  │
│  ┌─────────────────────────────────────────────────────┐  │
│  │  Layer 6: Extensibility                              │  │
│  │  plugin · ext · sdk · cli · compat · perform         │  │
│  └─────────────────────────────────────────────────────┘  │
└──────────────────────────────────────────────────────────┘
```

## Dependency Graph

### Package Dependencies

```
cmd/agent/main.go
  ├── internal/platform (distro detection)
  ├── internal/executor (not used directly — uses its own Executor struct)
  └── github.com/omega-vps/protocol

cmd/fabric-agent/main.go
  └── internal/bootstrap
        ├── internal/di          (dependency injection container)
        ├── internal/config      (configuration manager)
        ├── internal/logging     (structured logging)
        ├── internal/events      (event bus)
        ├── internal/state       (state store)
        ├── internal/audit       (audit logging)
        ├── internal/identity    (node identity)
        ├── internal/auth        (authentication)
        ├── internal/authz       (authorization)
        ├── internal/certs       (TLS certificate management)
        ├── internal/capability  (capability registry)
        ├── internal/env         (environment detection)
        ├── internal/lifecycle   (lifecycle management)
        ├── internal/metrics     (metrics collection)
        ├── internal/transport   (WebSocket transport)
        ├── internal/rpc         (RPC framework)
        ├── internal/session     (session management)
        ├── internal/command     (command registry)
        ├── internal/executor    (process execution)
        ├── internal/filesystem  (file operations)
        ├── internal/storage     (storage abstraction)
        ├── internal/terminal    (terminal/PTY)
        ├── internal/workload    (workload management)
        ├── internal/health      (health checks)
        ├── internal/recovery    (crash recovery)
        ├── internal/api         (HTTP/WS gateway)
        ├── internal/plugin      (plugin loader)
        ├── internal/cli         (CLI commands)
        ├── internal/sdk         (SDK)
        ├── internal/compat      (compatibility)
        ├── internal/ext         (extensions)
        ├── internal/fflag       (feature flags)
        ├── internal/runtime     (runtime environment)
        ├── internal/secrets     (secrets management)
        ├── internal/fflags      (compile-time feature gates)
        ├── internal/linux       (Linux kernel features)
        ├── internal/resource    (resource engine)
        ├── internal/task        (task scheduler)
        ├── internal/watchdog    (watchdog client)
        └── internal/fabric      (public API facade)
```

### Non-Dependency Packages

These packages are standalone or called by the fabric facade rather than bootstrap:

- `internal/perform` — zero-dependency performance primitives
- `internal/observability` — observability pipeline (standalone)
- `internal/platform` — used by cmd/agent directly
- `internal/security` — security utilities (standalone)
- `internal/compat` — Go version compatibility shims
- `transport/connmgr` — connection manager sub-package
- `transport/ws` — WebSocket sub-package (empty, WS in transport/dialer.go)
- `rpc/ipc` — IPC sub-package

## Component Details

### 1. Dependency Injection (`internal/di`)

Constructor-based DI container with no reflection. Supports two lifetimes:
- **Singleton** — one instance, created on first resolution, cached
- **Transient** — new instance per resolution

```go
c := di.New()
c.Register("executor", func(c *di.Container) (interface{}, error) {
    return executor.NewManager(nil), nil
})
mgr := c.MustResolve("executor").(*executor.ManagerImpl)
```

Lifecycle hooks: after all singletons are created, `StartAll(ctx)` calls `OnStart` on any component that implements it. `StopAll(ctx)` calls `OnStop` in reverse registration order.

Standard interface names (constants in `internal/di/interfaces.go`):
`InterfaceRuntime`, `InterfaceConfig`, `InterfaceEventBus`, `InterfaceTransport`, `InterfaceAuth`, `InterfaceExecutor`, `InterfaceMetrics`, `InterfaceStorage`, `InterfaceWorkload`, etc.

### 2. Transport Layer (`internal/transport`)

**Connection state machine:**

```
Disconnected ──→ Connecting ──→ Connected
     ↑                │              │
     │                ▼              │
     └── Closed ←── Reconnecting ←───┘
```

- **WSDialer** — connects via `gorilla/websocket` with TLS support, Bearer token auth
- **ManagerImpl** — manages connection lifecycle with reconnection backoff (500ms → 1s → 2s → 5s)
- **ConnectionPool** — generic `net.Conn` pool with configurable max-idle, max-active, TTL, idle timeout. Idle reaper runs every 30s.
- **PortManager** — allocate/release ports in configurable range (default 1024-65535)
- **DNSManager** — caching resolver (default 5min TTL), with `Invalidate` and `Clear`
- **BandwidthMonitor** — per-connection byte/packet counters with aggregate snapshot
- **InterfaceDiscoverer** — `net.Interface` wrapper for multi-platform interface discovery

### 3. Process Execution (`internal/executor`)

Two-layer architecture:

**Layer 1: ManagerImpl**
- `Execute(ctx, cmd, args)` — synchronous execution
- `ExecuteWithEnv(ctx, cmd, args, env)` — with custom env vars
- `ExecuteAsync(ctx, cmd, args)` — background process
- `Shell(ctx, script)` — splits into argv (no shell injection)
- `UnsafeShell(ctx, script)` — full shell with `sh -c` (pipes, redirects)
- `Signal(pid, signal)` / `Kill(pid)` — process control
- `Watch(fn)` — receive `ProcessEvent` callbacks
- `SetAuditLogger(l)` — attach audit logging

**Layer 2: ProcessRuntime** (Phase 2 extension)
- `ProcessGroup` — named group of related processes with shared lifecycle
- `RestartStrategy` — configurable restart policy:
  - `Never` — no restart (default)
  - `OnFailure` — restart on non-zero exit
  - `Always` — always restart
  - `ExponentialBackoff` — restart with `delay × multiplier^retry`, capped at `maxDelay`
- `ProcessMeta` — extended metadata (env, workdir, owner, labels, group, deadline, exit history)
- `StartZombieReaper(interval)` — background goroutine that polls processes and applies restart policies
- `KillGroup(id)` / `SignalGroup(id, signal)` — group lifecycle operations

### 4. Resource Engine (`internal/resource`)

Manages CPU, memory, storage resources with cgroup v2 on Linux:

**Inventory Discovery:**
- CPU count, MHz (via `runtime.NumCPU()` + `gopsutil/cpu`)
- Memory total/available/swap (via `gopsutil/mem`)
- Disk partitions + usage per mount (via `gopsutil/disk`)
- NUMA topology (via `internal/linux/sysfs`)
- Cached for 30s

**CPUManager:**
- `SetQuota(path, quotaUS, periodUS)` — cgroup cpu.max
- `SetAffinity(path, cpus)` — cgroup cpuset
- `SetWeight(path, weight)` — cgroup cpu.weight
- Falls back gracefully on non-Linux

**MemoryManager:**
- `SetLimit(path, bytes)` — cgroup memory.max
- `SetSwapLimit(path, bytes)` — cgroup memory.swap.max
- `Pressure(path)` — memory pressure level (none/low/medium/critical)

**PolicyEngine:**
- Named `Policy` objects with CPU/memory/disk/PID/IO limits
- `Admit(quantities)` — checks resource request against all policies

### 5. Linux Integration (`internal/linux`)

Provides Linux-specific kernel feature access:

- **CgroupManager** — cgroup v2 controller access (cpu, memory, io, pids, cpuset)
- **KernelDetector** — kernel version parsing, feature detection (namespaces, cgroups v2, NUMA, seccomp, bpf, etc.)
- **SysFS** — sysfs access for block devices, NUMA nodes, network devices
- **NamespaceManager** — Linux namespace operations (mount, pid, net, ipc, uts, user, cgroup, time)
- **NetlinkSocket** — netlink communication for network monitoring
- **SignalFD** — signalfd for signal handling (non-Linux stubs return "not implemented")

**Feature detection map** (from `internal/linux`):
`FeatureCgroupsV2`, `FeatureNamespaces`, `FeatureNetNS`, `FeaturePIDNS`, `FeatureMountNS`, `FeatureUserNS`, `FeatureCgroupNS`, `FeatureUTSNS`, `FeatureIP CNS`, `FeatureTimeNS`, `FeatureSeccomp`, `FeatureBPF`, `FeatureCapabilities`, `FeatureSECCOMP`, `FeatureNUMA`, `FeaturePerfEvent`, `FeatureSignalfd`, `FeatureNetlink`, `FeatureInotify`, `FeatureFanotify`, `FeatureAIO`, `Featureio_uring`, `FeatureLandlock`

### 6. Security Model

**Authentication** (`internal/auth`):
- Token-based: bearer token in WebSocket headers
- Challenge-response: server sends nonce, agent signs with pre-shared key

**Authorization** (`internal/authz`):
- Capability-based (`internal/capability`)
- Each action requires specific capability
- Capabilities checked in `Checker` before command dispatch

**Execution Security:**
- `SENTRY_EXEC_WHITELIST` — exact-match whitelist for `exec` commands (60 default entries)
- `FABRIC_TRUSTED_EXEC=1` — bypass whitelist (admin mode)
- Command params validated against regex: `validWorkloadID` (`^[a-zA-Z0-9_\-\.]+$`)
- File paths validated: absolute path required, NUL-byte rejection, directory traversal prevention via `filepath.Clean`
- `quarantine_peer` validates IP addresses via `net.ParseIP` before passing to firewall commands
- Shell injection prevention: `buildLightningAISetup` uses quoted heredoc delimiters to prevent credential injection

**TLS:**
- Mutual TLS (mTLS) support via `internal/certs`
- Certificate auto-generation with ECDSA P-256
- Optional `FABRIC_TLS_INSECURE=1` for dev

### 7. Audit System (`internal/audit`)

Structured audit logging for all security-relevant events:

```go
type Logger interface {
    Logf(ctx context.Context, category Category, severity Severity, 
         user, action, resource, result string, err error, meta ...string)
}
```

Categories: `CategoryAuth` (login/logout/token), `CategoryAuthz` (access granted/denied), `CategoryCapability` (token issue/revoke/resolve), `CategorySession` (session lifecycle), `CategoryExecutor` (command execution, process lifecycle), `CategoryCertificate` (TLS cert operations), `CategoryConfig` (sensitive config changes), `CategorySystem` (startup/shutdown/errors)
Severities: `SeverityInfo`, `SeverityWarning`, `SeverityError`, `SeverityCritical`

### 8. Watchdog (`internal/watchdog`)

Dual-mode health monitoring:
- **Client-side** — `watchdog.Client` that reports component health to the sentry agent
- **Health checking** — `health.Checker` runs periodic checks on registered components
- **Standalone binary** — `cmd/watchdog` is a separate process supervisor (<3MB binary)

### 9. Task Scheduling (`internal/task`)

Queue-based task scheduler:
- Multiple queues with priority ordering
- Task states: pending → running → completed/failed/cancelled
- Execution history with configurable retention
- Queue statistics (depth, throughput, latency)

## Data Flow

### Command Execution Flow (modular agent)

```
Client/Nexus ──WS──→ transport.Manager
                           │
                           ▼
                       session.Manager  ──auth──→ auth.Checker
                           │
                           ▼
                    command.Registry
                           │
                           ▼
                    executor.ManagerImpl ──audit──→ audit.Logger
                           │
                           ▼
                      os/exec.Command
```

### File Transfer Flow

```
Client ←──WS──→ Nexus ←──WS──→ Sentry Agent
   │                                │
   └────────── HTTP (WebDAV) ───────┘
         (direct, bypasses Nexus)
```

File operations (`get`, `put`, `ls`, `rm`, `mkdir`) use the **direct-to-node pattern**: the client connects to each VPS node's built-in WebDAV server directly via HTTP, eliminating triangle routing through Nexus.

### Self-Update Flow

```
1. Nexus sends self_update command with optional binary URL
2. Agent downloads new binary via HTTP
3. Agent verifies the binary (--version check)
4. Agent writes with atomic rename (tmp → target)
5. Agent re-executes itself: syscall.Exec on Linux, start+exit on Windows
```

## Configuration Sources

Priority order (highest to lowest):
1. Command-line flags
2. Environment variables
3. Config file (`SENTRY_CONFIG_PATH`)
4. Default values hardcoded in source

## Extensibility

- **Plugin system** (`internal/plugin`) — load shared libraries (.so) at runtime
- **Extension framework** (`internal/ext`) — register extension points
- **SDK** (`internal/sdk`) — public API for extension authors
- **Feature flags** (`internal/fflag`) — toggle features without code changes
- **Compile-time gates** (`internal/fflags`) — conditional compilation based on Go version

## Boot Sequence

1. `main()` → parse flags/env → `bootstrap.Initialize(ctx, opts)`
2. DI container created (`di.New()`)
3. Foundation layer: config, logging, event bus, state store
4. Audit system
5. Identity & security: identity, secrets, certs, auth, authz, capabilities
6. Environment & lifecycle: env detector, lifecycle manager, metrics
7. Communication: transport, RPC, session management
8. Execution: command registry, executor, filesystem, storage, terminal, workload
9. Observability: health, recovery
10. API & plugins: API gateway, plugin loader, CLI, SDK, compat, extensions
11. `container.StartAll(ctx)` — calls `OnStart` on all singletons
12. Main loop blocks until shutdown signal
13. `container.StopAll(ctx)` — reverse-order graceful shutdown

## Key Design Decisions

1. **Constructor injection over reflection** — explicit wiring in bootstrap, no magic
2. **Singleton-first** — most components are singletons; transient only for lightweight objects
3. **Layered initialization** — each layer depends only on lower-numbered layers
4. **Distro-aware execution** — the agent detects Ubuntu/Debian/Arch/Alpine/Fedora and adapts package management, init system, and firewall commands
5. **Direct-to-node file ops** — client bypasses Nexus for storage, eliminating the 2-hop latency penalty
6. **Whitelist-gated exec** — prevents arbitrary command execution even if auth is bypassed
7. **Atomic file writes** — all file writes use temp-file + rename to prevent partial writes
8. **Graceful degradation** — all Linux-specific features return clear errors on non-Linux, enabling cross-platform compilation
9. **Phase 1 + Phase 2 layering** — Phase 1 is the monolithic agent (cmd/agent); Phase 2 is the modular refactor (cmd/fabric-agent + internal/ packages). Both coexist.
