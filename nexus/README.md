# Nexus — Universal Compute OS

**Nexus** (aka Fabric) is the core server for the Omega VPS Universal Compute OS — a distributed operating system that connects compute Cells (VPS, bare metal, edge, personal laptops) into a single, programmable fabric. Declare outcomes, not infrastructure.

```
fabric run "python train.py" --cores 8 --ram 16 --budget 8 --deadline "8 AM"
fabric run bp-llama-finetune
fabric turbo https://example.com/file.bin -o file.bin --parallel 4
fabric laptop --max-bandwidth --phone --share
```

## Overview

```
┌───────────────────────────────────────────────────┐
│                fabric CLI                         │
│  (cmd/fabric)  ~/Users -> Core server             │
└────────────┬──────────────────────────────────────┘
             │ HTTP/WS (bearer auth, TLS)
             ▼
┌───────────────────────────────────────────────────┐
│              Nexus Core Server                     │
│  (cmd/server)  Port 9090 (default)                │
│                                                    │
│  ┌──────────────┐  ┌────────────┐  ┌───────────┐  │
│  │  REST API    │  │ WebSockets │  │  Prometheus│  │
│  │  /api/*      │  │ /api/proxy │  │  /metrics  │  │
│  └──────┬───────┘  └─────┬──────┘  └───────────┘  │
│         │                │                         │
│  ┌──────┴─────────────────┴────────────────────┐   │
│  │         Cognitive Fabric Kernel              │   │
│  │  (internal/fabrickernel)                     │   │
│  │  Pillars: Execution Cognition, Adaptive      │   │
│  │  Transport, Distributed Memory, Knowledge    │   │
│  │  Fabric, Evolution, Universal Compute        │   │
│  └──────┬──────────────────────────────────────┘   │
│         │                                           │
│  ┌──────┴──────────────────────────────────────┐   │
│  │     Engines & Component Managers             │   │
│  │                                             │   │
│  │  Planner    Intent   Blueprint  Autonomy    │   │
│  │  Scheduler  Workload  Optimizer  Lifecycle  │   │
│  │  Capability Healing   Fleet     Backup      │   │
│  │  Turbo      Auth      Tunnel    WireGuard   │   │
│  │  Inference  Semantic  Notebook  Bot         │   │
│  │  ... 80+ internal packages                  │   │
│  └─────────────────────────────────────────────┘   │
└────────────┬──────────────────────────────────────┘
             │ WebSocket tunnel / Raft / Gossip / gRPC
             ▼
┌────────────┬────────────┬────────────┬────────────┐
│  Linux VPS │ Windows PC │ Edge/Cache │   Modal    │
│  Cell      │ Cell       │ Cell       │ Cell       │
│  (agent)   │ (agent)    │ (agent)    │ (sandbox)  │
└────────────┴────────────┴────────────┴────────────┘
```

## Architecture

### Core Server (`cmd/server`)

The Nexus Core is a Go HTTP/WS server that runs on port **9090** (configurable via `NEXUS_PORT`). The `fabric` CLI defaults to `localhost:9092` (`FABRIC_CORE` env var) — these are independent ports; 9090 is the server default, 9092 is the CLI default. It:

- Exposes a **REST API** at `/api/*` for all operations (intents, blueprints, fleet, turbo, backup, notebooks, etc.)
- Provides **WebSocket proxy** endpoints (`/api/proxy/ws`) for bandwidth-aggregated HTTP forwarding and CONNECT tunneling through connected Cells.
- Acts as a **Raft consensus** node (`github.com/hashicorp/raft`) for multi-primary configuration.
- Runs a **SWIM gossip** protocol for peer discovery in a mesh of Core servers.
- Hosts a **Prometheus metrics** endpoint at `/metrics`.

#### Key Server Files

| File | Purpose |
|------|---------|
| `cmd/server/main.go` | ~6800-line server: routing, auth, handlers, upgrades, WebSocket proxying |
| `cmd/server/config/config.go` | Centralised env-var parsing (`NEXUS_PORT`, `NEXUS_AUTH_TOKEN`, `RAFT_ENABLED`, `GOSSIP_BIND`, etc.) |
| `cmd/server/handlers/handlers.go` | API HTTP handler helpers |
| `cmd/server/middleware/middleware.go` | Auth token validation, rate limiting, origin checks |
| `cmd/server/server/aggregates.go` | Aggregate query endpoint: combines live Cell resources, kernel status, optimizer state |
| `cmd/server/server/deps_core.go` | Dependency injection wiring for all engines |
| `cmd/server/helpers.go` | Shared helpers (token gen, TLS config, etc.) |
| `cmd/server/peers.go` | Raft + gossip peer management |
| `cmd/server/ws.go` | WebSocket upgrade, origin validation |

### Fabric CLI (`cmd/fabric`)

The `fabric` command-line tool connects to the Core server over HTTP/WS. It provides 30+ subcommands:

| Command | Aliases | Description |
|---------|---------|-------------|
| `run` | `x` | Execute a command or blueprint with intent-based scheduling |
| `blueprint` | `bp` | Create, list, get, execute, delete blueprints (YAML-defined workloads) |
| `intent` | | List, get intent status |
| `trace` | | List, get execution traces (decisions, costs, timing) |
| `inspect` | | Reservoir view, capability graph, genome registry, system health |
| `open` | `notebook` | Provision an interactive notebook on a capable Cell |
| `publish` | `expose` | Expose a workload as an API endpoint |
| `turbo` | `download` | Multi-Cell ranged download (parallel chunks, retry, resume) |
| `backup` | | Trigger data backup across Cells |
| `stage` | | Stage a file or dataset location to a Cell |
| `connect` | `link` | Safe one-shot connection planner (proxy/WireGuard) |
| `laptop` | `max` | One-command laptop mode: fleet upgrade, bandwidth proxy, phone/PAC config |
| `bandwidth` | | Bandwidth pool status, routes, proxy start/stop |
| `share` | | Create bandwidth share link or signed download URL |
| `edge` | | Start public edge cache mode on Cells |
| `proxy` | | Start local authenticated forward proxy to the Fabric mesh |
| `vpn` | `tunnel` | VPN status, WireGuard gateway configuration |
| `fleet` | | Upgrade, tunnel, status, deploy-watchdog |
| `ls` | `list` | List connected Cells with resources |
| `status` | `features` | Show feature readiness, blockers, commands |
| `doctor` | | Diagnose health, print recovery recommendations |
| `kernel` | | Show Cognitive Fabric Kernel pillar/component readiness |
| `intelligence` | `infer` | Show inference backend status (offline-first) |
| `autonomy` | `auto` | Show observe→predict→prevent→repair loop decisions |
| `policy` | `arbiter` | Show safety-first policy arbitration settings |
| `context` | `ctx` | Show shared execution contexts |
| `optimize` | `opt` | Show CMA-ES passive optimizer state |
| `cognition` | `exec`, `compile` | Execution cognition engine: compile intents, generate plans |
| `transport` | `paths`, `route` | Adaptive transport: paths, best-path, measurements |
| `semantic` | `memory`, `smem` | Semantic/episodic memory: store, get, associate, related |
| `distribute` | `dobj`, `ring` | Distributed object fabric: consistent hashing ring, locate, GC |
| `fabric` | `ucf`, `compute` | Universal compute fabric: status, cells, execute, health |

### Common Patterns

All CLI commands follow the same pattern:

```go
func cmdXxx(cfg Config, args []string) {
    // 1. Validate args
    // 2. Call doRequest(cfg, method, "/api/xxx", body)
    // 3. Decode JSON response
    // 4. Print formatted output or call os.Exit(1) on error
}
```

Server handlers are registered in the big `serveMux` in `main()`:

```go
mux.HandleFunc("/api/intents", auth.RequireToken(authTokens, handleIntents))
mux.HandleFunc("/api/turbo/download", auth.RequireToken(authTokens, handleTurboDownload))
// ... 80+ endpoints
```

## Key Engines & Internal Packages

### Cognitive Fabric Kernel (`internal/fabrickernel`)

The kernel is the coordination layer. It does **not** execute workloads directly — it models global state, coordinates specialized engines, propagates events, and exposes readiness.

**Pillars:**
- `cognitive_fabric_kernel` — core kernel
- `execution_cognition_engine` — intent compilation and execution planning
- `adaptive_transport_engine` — multi-path routing and failover
- `distributed_memory_engine` — consistent hashing ring for distributed objects
- `knowledge_fabric` — shared behavioral knowledge store
- `evolution_engine` — CMA-ES hyperparameter optimization
- `universal_compute_fabric` — multi-cloud compute orchestration

### Planner (`internal/planner`)

The planner takes intents and produces execution plans via a multi-phase pipeline:
1. **Parse** — extract provider requirements, resource needs, constraints
2. **Reliability source** — query Knowledge Fabric for provider success rates
3. **Capability scoring** — match workload requirements against Cell capabilities
4. **Goal decomposition** — break into parallel/sub-plan stages
5. **Approval gate** — deterministic safety-first arbitration

### Intent & Blueprint (`internal/intent`, `internal/blueprint`)

- **Intent**: A declarative goal (e.g., "train a model", "serve an API"). Intents are scheduled, budgeted, and lifecycle-tracked.
- **Blueprint**: A reusable YAML template containing resource requirements, constraints, and execution plan. Can be registered and executed by ID.

### Autonomy Loop (`internal/autonomy`)

Implements an observe→predict→prevent→repair cycle:
- Monitors Cells for anomalies (high CPU, connection loss, crash cascades)
- Produces warnings and critical decisions
- Auto-safe actions can be taken (throttle, drain, restart) based on policy

### Adaptive Transport (`internal/adaptivetransport`)

Multi-path routing engine for inter-Cell traffic:
- Tracks path metrics (RTT, jitter, packet loss, bandwidth, reliability)
- Supports multiple path types (direct TCP, WebSocket, relay, NAT traversal)
- Automatic failover and congestion-aware routing
- Bandwidth pool allocation across all alive Cells

### Optimizer (`internal/optimizer`)

Passive CMA-ES (Covariance Matrix Adaptation Evolution Strategy) hyperparameter optimizer. Tunes system parameters (timeout thresholds, retry backoffs, parallel chunk sizes) without operator intervention. State is persistent.

### Bandwidth Merger (`internal/bandwidth_merger/`)

Multi-faceted bandwidth aggregation suite:

| Package | Purpose |
|---------|---------|
| `bond` | Userspace tunnel bond — connect, encrypt, multiplex over UDP/WS |
| `gpb` | Go Performance Benchmarking — latency/throughput profiles |
| `knowledge` | Bandwidth-aware provider knowledge store |
| `performance` | Performance benchmark scoring engine |
| `platform` | Platform-specific detection (NVIDIA, AMD, Apple, etc.) |
| `reliability` | Reliability scoring with weighted metrics |
| `security` | Security posture scoring |
| `telemetry` | Telemetry capture and export |
| `thermal` | Thermal constraint management |

### Virtual / Bandwidth Proxy (`internal/virtual`)

HTTP forward proxy that aggregates bandwidth across all alive Cells using least-active scheduling. Implements WebSocket tunneling for CONNECT and HTTP forwarding. Used by both `fabric proxy --bandwidth` and `fabric laptop`.

### Turbo Downloader (`internal/turbo`)

Multi-Cell parallel ranged downloader. Splits a file into chunks, downloads them simultaneously across multiple Cells, reassembles on the client. Supports configurable parallelism, retry, and timeouts.

### Fleet Manager (`internal/fleet`)

Cell lifecycle management:
- **Registry**: heartbeat-based Cell tracking, crash detection, recovery
- **Crash circuit breaker**: prevents cascade failures
- **Upgrade**: binary distribution to all Cells without SSH
- **Watchdog**: auto-restart on crash

### Auth & Security (`internal/auth`)

| Component | Purpose |
|-----------|---------|
| Bearer token auth | Legacy `NEXUS_AUTH_TOKEN` and browser session tokens |
| JWT | Signed tokens for shared URLs and workload auth |
| MFA | Time-based one-time passwords |
| Rate limiting | Per-IP token bucket (30 req/s burst 60) |
| Permissions | Role-based access to commands/endpoints |
| Command policy | Deterministic approval/rejection of actions |
| Invite slots | Scoped invitation codes with TTL |

### Security Enforcement (`internal/secegn`)

Security Engine — adversarial perspective:
- Proactive scanning (OWASP Top 10)
- Dependency vulnerability analysis
- LLM trust boundary enforcement
- Secrets scanning

### Additional Packages

| Package | Purpose |
|---------|---------|
| `adapter` | Cell provisioning adapters (SSH, Docker, Kubernetes, Lightning, Colab, Render, Sandbox, Custom) |
| `apipublish` | Publish workloads as API endpoints |
| `audit` | Audit logging |
| `autoscaler` | Predictive scaling (`predictscale`) |
| `capsule` | Capsule workload execution |
| `cognitive` | Cognitive engine coordination |
| `consensus` | Raft consensus with SQLite backend |
| `controller` | Workload controller with retry/supervision |
| `dashboard` | Web dashboard assets |
| `datalocality` | Data locality tracking for dataset-to-Cell placement |
| `deca` | Deca (10x) performance optimization |
| `digitaltwin` | Digital twin simulation |
| `dkm` | Distributed key management |
| `events` | Event bus with subscriber/notifier pattern |
| `evolution` | Evolutionary algorithm engine |
| `execgraph` | Execution graph — DAG of actions with checkpoints |
| `execintelligence` | Execution intelligence — task outcome prediction |
| `executioncognition` | Execution cognition — compile, reason, plan |
| `executor` | Command/script executor on Cells |
| `federated` | Federated learning coordination |
| `genome` | Execution genome — per-workload success patterns |
| `gossip` | SWIM gossip protocol for peer discovery |
| `gpumanager` | GPU allocation and scheduling |
| `healing` | Self-healing — retry, backoff, alternate providers |
| `hermes` | Hermes protocol — inter-Cell messaging |
| `hybridstate` | Hybrid (memory + disk) state store |
| `hypervisor` | Hypervisor abstraction |
| `inference` | Local/offline LLM inference backends |
| `kgraph` | Knowledge graph — interleaved learning |
| `knowledgefabric` | Distributed knowledge store (provider behavior, success rates) |
| `lb` | Load balancer for distributed workloads |
| `learnsched` | Learning scheduler — adaptive resource allocation |
| `lifecycle` | Workload lifecycle state machine |
| `livingcap` | Living capability graph — real-time Cell capability scoring |
| `market` | Compute market — provider bidding |
| `metrics` | Prometheus metrics collectors |
| `mount` | FUSE mount for remote filesystems |
| `multiagent` | Multi-agent coordination |
| `netfabric` | Network fabric — overlay routing |
| `notebook` | Interactive notebook provisioning |
| `objectfabric` | Distributed object storage (consistent hashing ring) |
| `output` | Output capture and streaming |
| `overlay` | Overlay network management |
| `passive` | Passive observation engine |
| `policy` | Safety-first policy arbiter |
| `predictor` | Time-series prediction (CPU, RAM, bandwidth) |
| `provider` | Cloud provider abstraction layer |
| `reverse` | Reverse tunnel (Cells → Core) |
| `rfc` | Request for Comments — speculative execution |
| `scheduler` | Multi-queue scheduler (priority, preemption, fair-share) |
| `semanticmemory` | Semantic and episodic memory store |
| `storage` | Storage abstraction (local, S3, SQLite) |
| `traceui` | Execution trace web UI |
| `tracing` | Distributed tracing (OpenTelemetry OTLP) |
| `treeml` | Tree-based machine learning (evolutionary) |
| `tunnel` | Direct tunnel management |
| `validate` | Input/output schema validation |
| `virtual` | Bandwidth proxy and scheduler |
| `vnc` | VNC session management |
| `wireguard` | WireGuard VPN gateway configuration |
| `workload` | Workload definitions and state |
| `ztp` | Zero-touch provisioning |

## Getting Started

### 1. Run the Core Server

```bash
# Minimum — in-memory, single node
export NEXUS_AUTH_TOKEN="my-secret-token"
go run ./cmd/server/

# Full — persistent, multi-primary
export NEXUS_AUTH_TOKEN="my-secret-token"
export NEXUS_PORT=9090
export NEXUS_MEMORY_ONLY=false
export RAFT_ENABLED=true
export GOSSIP_BIND="0.0.0.0:9190"
go run ./cmd/server/
```

The server prints:
```
NexusID: nexus-9090
Network: :9090
Auth: Bearer <token>
TLS: disabled
Persistence: <memory|disk>
Raft: <enabled|disabled>
Gossip: 0.0.0.0:9190
```

### 2. Use the Fabric CLI

```bash
# Point at the server
export FABRIC_CORE="localhost:9090"
export FABRIC_TOKEN="my-secret-token"

# Check status
go run ./cmd/fabric/ status
go run ./cmd/fabric/ doctor

# List Cells
go run ./cmd/fabric/ ls

# Run a workload
go run ./cmd/fabric/ run "echo hello world"

# Start the bandwidth proxy (localhost:1080)
go run ./cmd/fabric/ proxy --bandwidth

# Help
go run ./cmd/fabric/ help
```

Or build the binary:

```bash
go build -o fabric.exe ./cmd/fabric/
./fabric.exe status
```

### 3. Connect a Cell

A Cell is any machine running the Fabric agent. The agent connects back to the Core via WebSocket reverse tunnel. See the Cell agent source in `cmd/cell` (separate repository).

For quick laptop mode with bandwidth proxy:

```bash
export FABRIC_CORE="your-server:9090"
export FABRIC_TOKEN="your-token"
fabric laptop --max-bandwidth
```

## Configuration

### Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `NEXUS_PORT` | `9090` | Core server listen port |
| `BIND_HOST` | `""` | Bind address (empty = all interfaces) |
| `NEXUS_AUTH_TOKEN` | required | Bearer token for API authentication |
| `NEXUS_ID` | `"nexus-<port>"` | Unique node identifier |
| `NEXUS_MEMORY_ONLY` | `false` | Disable disk persistence |
| `NEXUS_DISABLE_TLS` | `false` | Disable TLS |
| `TLS_CERT_PATH` | `""` | TLS certificate file |
| `TLS_KEY_PATH` | `""` | TLS key file |
| `NEXUS_MTLS_CA` | `""` | mTLS CA certificate |
| `ALLOWED_ORIGINS` | `""` | Comma-separated allowed WebSocket origins |
| `OMEGAVPS_SIGNING_KEY` | `""` | HMAC signing key for JWT |
| `RAFT_ENABLED` | `false` | Enable Raft consensus |
| `RAFT_BIND` | `"127.0.0.1:<port+1000>"` | Raft listen address |
| `RAFT_SINGLE_NODE` | `false` | Single-node Raft (no bootstrap) |
| `GOSSIP_BIND` | `"0.0.0.0:<port+100>"` | SWIM gossip address |
| `GOSSIP_SEEDS` | `""` | Comma-separated gossip seed nodes |
| `NEXUS_PEERS` | `""` | Core peer URLs for replication |
| `TELEGRAM_BOT_TOKEN` | `""` | Telegram bot token for admin alerts |
| `FABRIC_INFERENCE_ENDPOINT` | `""` | LLM inference endpoint |
| `FABRIC_STATE_DIR` | `~/.fabric` | State file directory |
| `FABRIC_MAX_CONNS` | `5000` | Maximum concurrent connections |
| `BW_PROXY_PORT` | `1080` | Bandwidth proxy default port |

### Fabric CLI Env Vars

| Variable | Default | Description |
|----------|---------|-------------|
| `FABRIC_CORE` | `localhost:9092` | Core server address |
| `FABRIC_TOKEN` | `""` | Auth token |
| `FABRIC_TLS` | `false` | Enable HTTPS/WSS |
| `FABRIC_HTTP_TIMEOUT` | `120s` | HTTP client timeout |

## Directory Structure

```
nexus/
├── cmd/
│   ├── fabric/         # CLI tool (main.go + 10 subsidiary files)
│   │   ├── main.go
│   │   ├── cmd_bandwidth.go
│   │   └── ..._test.go
│   └── server/         # Core server
│       ├── main.go           # ~6800 lines: routing, handlers, upgrades
│       ├── config/           # Environment config parsing
│       ├── handlers/         # API handler helpers
│       ├── middleware/       # Auth, rate limit, origin checks
│       └── server/           # Aggregate queries, dep injection
├── internal/
│   ├── adapter/              # Cell provisioning (SSH, Docker, Colab, etc.)
│   ├── adaptivetransport/    # Multi-path routing engine
│   ├── apipublish/           # API endpoint publishing
│   ├── audit/                # Audit logging
│   ├── auth/                 # Auth, JWT, MFA, rate limiting, permissions
│   ├── autonomy/             # Self-management loop
│   ├── autoscaler/           # Predictive scaling
│   ├── backup/               # Backup engine
│   ├── bandwidth_merger/     # Bandwidth aggregation suite (7 sub-packages)
│   ├── blueprint/            # Blueprint (YAML workload template) engine
│   ├── bot/                  # Telegram bot
│   ├── capability/           # Capability graph
│   ├── capsule/              # Capsule workloads
│   ├── cognitive/            # Cognitive coordination
│   ├── consensus/            # Raft consensus (SQLite-backed)
│   ├── controller/           # Workload controller with supervision
│   ├── dashboard/            # Web dashboard
│   ├── datalocality/         # Data locality
│   ├── deca/                 # 10x optimization
│   ├── digitaltwin/          # Digital twin
│   ├── distributedfabric/    # Distributed object fabric
│   ├── dkm/                  # Distributed key management
│   ├── events/               # Event bus
│   ├── evolution/            # Evolutionary algorithms
│   ├── execgraph/            # Execution graph DAG
│   ├── execintelligence/     # Execution intelligence
│   ├── executioncognition/   # Compile → reason → plan
│   ├── executor/             # Command executor
│   ├── fabrickernel/         # Cognitive Fabric Kernel coordination
│   ├── federated/            # Federated learning
│   ├── fleet/                # Cell lifecycle, upgrades, watchdog
│   ├── genome/               # Execution genome registry
│   ├── gossip/               # SWIM gossip protocol
│   ├── gpumanager/           # GPU scheduling
│   ├── healing/              # Self-healing
│   ├── hermes/               # Inter-Cell messaging
│   ├── hybridstate/          # Hybrid memory/disk state
│   ├── hypervisor/           # Hypervisor abstraction
│   ├── inference/            # LLM inference backends
│   ├── intent/               # Declarative workload intents
│   ├── kgraph/               # Knowledge graph
│   ├── knowledgefabric/      # Distributed knowledge store
│   ├── lb/                   # Load balancer
│   ├── learnsched/           # Learning scheduler
│   ├── lifecycle/            # Workload lifecycle
│   ├── livingcap/            # Living capability graph
│   ├── market/               # Compute market
│   ├── metrics/              # Prometheus metrics
│   ├── mount/                # FUSE mount
│   ├── multiagent/           # Multi-agent coordination
│   ├── netfabric/            # Network fabric
│   ├── notebook/             # Notebook provisioning
│   ├── objectfabric/         # Distributed object storage
│   ├── optimizer/            # CMA-ES passive optimizer
│   ├── output/               # Output streaming
│   ├── overlay/              # Overlay network
│   ├── passive/              # Passive observation
│   ├── planner/              # Intent-to-plan pipeline
│   ├── policy/               # Safety arbiter
│   ├── predictor/            # Time-series prediction
│   ├── provider/             # Cloud provider abstraction
│   ├── reverse/              # Reverse tunnel
│   ├── rfc/                  # Speculative execution
│   ├── scheduler/            # Multi-queue scheduler
│   ├── secegn/               # Security engine
│   ├── security/             # Security posture
│   ├── semanticmemory/       # Semantic/episodic memory
│   ├── storage/              # Storage abstraction
│   ├── traceui/              # Trace visualization
│   ├── tracing/              # OpenTelemetry tracing
│   ├── treeml/               # Tree-based ML
│   ├── tunnel/               # Direct tunnel management
│   ├── turbo/                # Multi-Cell parallel downloader
│   ├── universalcomputefabric/ # Multi-cloud compute fabric
│   ├── validate/             # I/O schema validation
│   ├── virtual/              # Bandwidth proxy & scheduler
│   ├── vnc/                  # VNC sessions
│   ├── wireguard/            # WireGuard VPN gateway
│   ├── workload/             # Workload definitions
│   └── ztp/                  # Zero-touch provisioning
├── go.mod
├── go.sum
├── start-nexus.ps1           # Windows startup script
├── start-nexus-http.ps1      # HTTP-only startup script
└── .golangci.yml
```

## Development

### Prerequisites

- Go 1.25+
- Optional: OpenTelemetry collector (for distributed tracing)

### Build

```bash
# Build both binaries
go build -o bin/nexus-server.exe ./cmd/server/
go build -o bin/fabric.exe ./cmd/fabric/

# Cross-compile
GOOS=linux GOARCH=amd64 go build -o bin/nexus-server-linux ./cmd/server/
```

### Test

```bash
go test ./... -count=1
go test ./internal/planner/... -count=1 -v
```

Coverage reports exist:
- `cover_all.out`
- `cover_platform.out`
- `cover_security.out`
- `cover_reliability.out`
- `cover_thermal.out`
- `cover_bond3.out`

### Code Style

- Standard Go formatting (`go fmt`)
- `.golangci.yml` at project root with linting rules

## License

Omega VPS — see repository owner for license terms.
