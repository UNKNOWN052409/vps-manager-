# Machine Compute Infrastructure

All VPS provider integrations, hypervisor, compute engines (deca), and lifecycle management.

---

## 1. VPS Providers — `nexus/internal/provider/`

Three provider integrations for auto-revival and auto-scaling. All implement `Reviver` and `Creator` interfaces.

### DigitalOcean (`digitalocean.go`, 151 LOC)

| Aspect | Detail |
|--------|--------|
| **Auth** | `DIGITALOCEAN_TOKEN` env var → `Authorization: Bearer` header |
| **API Base** | `https://api.digitalocean.com/v2` |
| **Find node** | `GET /droplets?per_page=200` → match by `Name`; fallback `GET /droplets?tag_name=X` |
| **Revive** | `POST /droplets/{id}/actions` with `{"type":"reboot"}` |
| **Create** | `POST /droplets` with `name`, `region`, `size`, `image`, `tags` |
| **Create defaults** | `DO_REGION=nyc1`, `DO_SIZE=s-1vcpu-1gb`, `DO_IMAGE=ubuntu-22-04-x64` |
| **Test** | `digitalocean_test.go` — 7 tests (httptest.Server, real HTTP) |

### Linode (`linode.go`, 105 LOC)

| Aspect | Detail |
|--------|--------|
| **Auth** | `LINODE_TOKEN` env var → `Authorization: Bearer` header |
| **API Base** | `https://api.linode.com/v4` |
| **Find node** | `GET /linode/instances?page_size=500` → match by `Label` |
| **Revive** | `POST /linode/instances/{id}/reboot` |
| **Create** | `POST /linode/instances` with `label`, `region`, `type`, `image`, `tags` |
| **Create defaults** | `LINODE_REGION=us-east`, `LINODE_SIZE=g6-nanode-1`, `LINODE_IMAGE=linode/ubuntu22.04` |
| **Test** | `linode_test.go` — 6 tests (httptest.Server) |

### Vultr (`vultr.go`, 114 LOC)

| Aspect | Detail |
|--------|--------|
| **Auth** | `VULTR_API_KEY` env var → `Authorization: Bearer` header |
| **API Base** | `https://api.vultr.com/v2` |
| **Find node** | `GET /instances?per_page=500` → match by `Label` |
| **Revive** | `POST /instances/{id}/reboot` |
| **Create** | `POST /instances` with `label`, `region`, `plan`, `image_id`, `tags` |
| **Create defaults** | `VULTR_REGION=ewr`, `VULTR_PLAN=vc2-1c-1gb`, `VULTR_IMAGE=ubuntu-22-04-x64` |
| **Test** | `vultr_test.go` — 6 tests (httptest.Server) |

### AutoReviver (`provider.go`, 227 LOC)

Central orchestrator that wraps all three providers:

```
AutoReviver
├── providers []Reviver     → DO, Linode, Vultr (env-gated)
├── creators  []Creator     → same three
├── backoff   map[string]*backoffEntry   → per-node backoff state
└── reviveIn  map[string]time.Time       → earliest next revive
```

**Backoff algorithm:**
```
Base:     30s
Max:      30 min
Factor:   2.0 (exponential)
Jitter:   ±20% (full jitter: random(0, min(max, base * 2^attempts)))
Reset:    10 min without failure clears counter
```

**AutoReviver API:**
```go
Revive(ctx, nodeID) error        // tries each provider in order
Create(ctx, name, group) error   // tries each creator in order
ResetBackoff(nodeID)             // called on healthy heartbeat
HasProvider() bool               // at least one reviver configured
CanCreate() bool                 // at least one creator configured
```

---

## 2. Hypervisor — `nexus/internal/hypervisor/`

Unified abstraction over any compute instance (cloud, VPS, bare metal, edge).

### Provider Interface

```go
type Provider interface {
    Name() string
    Provision(ctx context.Context, req ProvisionRequest) (*Instance, error)
    Destroy(ctx context.Context, instanceID string) error
    GetStatus(ctx context.Context, instanceID string) (string, error)
    Exec(ctx context.Context, instanceID string, command string) (string, error)
    GetMetrics(ctx context.Context, instanceID string) (map[string]float64, error)
}
```

### Built-in Providers

| Provider | How It Works | Use Case |
|----------|-------------|----------|
| **VPS** | SSH-based — `ssh user@host command` | Existing VPS management |
| **Docker** | `docker exec` on remote Docker daemon | Container workloads |
| **Local** | `exec.Command` on local machine | Dev/test, edge compute |

### ProvisionRequest

```go
type ProvisionRequest struct {
    Label    string            // human-readable name
    Region   string            // datacenter region
    CPUCores int               // vCPUs
    RAMMB    int               // MB of RAM
    DiskMB   int               // MB of disk
    Image    string            // OS/container image
    Tags     map[string]string // arbitrary metadata
    Provider string            // provider hint ("vps", "docker", "local")
}
```

### Instance Lifecycle

```
Provision → Instance.Created
    → GetStatus (polling loop until "running")
    → Exec (run commands)
    → GetMetrics (telemetry pull)
    → Destroy (deallocate)
```

---

## 3. Deca Engines — `nexus/internal/deca/`

10 compute engine types for heterogeneous resource management.

### Engine Interface

```go
type Engine interface {
    Type() EngineType
    Name() string
    Connect(ctx context.Context, creds Credentials) (*NodeInfo, error)
    Disconnect(ctx context.Context, nodeID string) error
    Exec(ctx context.Context, nodeID string, command string, timeout time.Duration) (*ExecResult, error)
    Status(ctx context.Context, nodeID string) (EngineStatus, error)
    ListNodes(ctx context.Context) ([]*NodeInfo, error)
    GetNode(ctx context.Context, nodeID string) (*NodeInfo, error)
    Capabilities() EngineCaps
}
```

### All 10 Engines

| # | Engine | File | Lines | Connect Method | Auth | Use Case |
|---|--------|------|-------|---------------|------|----------|
| 1 | **SSH** | `ssh.go` | 379 | `ssh user@host:port` over TCP | SSH key or password | VPS, bare metal |
| 2 | **WSAgent** | `wsagent.go` | 396 | WebSocket `wss://host/path` with sentry agent | Token handshake | Cells with sentry agent |
| 3 | **Lightning** | `lightning.go` | 381 | Lightning AI API token → WebSocket tunnel | API key | Cloud GPU (Lightning AI) |
| 4 | **Colab** | `colab.go` | 419 | Google Colab notebook via ngrok tunnel | Auth token | Free GPU notebooks |
| 5 | **Render** | `render.go` | 389 | Render farm API (Blender, etc.) | API key | GPU rendering |
| 6 | **Custom** | `custom.go` | 394 | User-provided shell script | Configurable | Any custom compute |
| 7 | **API** | `api.go` | 414 | Generic GPU cloud REST API | API key token | GPU cloud providers |
| 8 | **Docker** | `docker.go` | 445 | Remote Docker daemon via TCP/TLS | Docker cert | Container workloads |
| 9 | **Sandbox** | `sandbox.go` | 371 | gVisor-based sandboxed execution | Configurable | Untrusted code |
| 10 | **Tunnel** | `tunnel.go` | 390 | WireGuard/FRP/ngrok proxy tunnel | Auth token | NAT traversal, proxies |

### RuntimeAdapter Registry (`nexus/internal/adapter/`)

Bridges engine types to workload types via `RuntimeAdapter` interface:

```go
type RuntimeAdapter interface {
    Type() protocol.WorkloadType
    Name() string
    Validate(creds map[string]string, resources map[string]string) error
    Deploy(ctx context.Context, creds deca.Credentials) (*deca.NodeInfo, error)
    Status(ctx context.Context, nodeID string) (deca.EngineStatus, error)
    Stop(ctx context.Context, nodeID string) error
    Cleanup(ctx context.Context, nodeID string, provider string) error
}
```

**Registry** holds `map[protocol.WorkloadType]RuntimeAdapter` with 10 entries.

### Engine Type Registration (main.go)

All 10 engines registered at startup:
```go
decaExec.RegisterEngine(deca.NewSSHEngine())
decaExec.RegisterEngine(deca.NewWSAgentEngine())
decaExec.RegisterEngine(deca.NewLightningEngine())
decaExec.RegisterEngine(deca.NewColabEngine())
decaExec.RegisterEngine(deca.NewRenderEngine())
decaExec.RegisterEngine(deca.NewCustomEngine())
decaExec.RegisterEngine(deca.NewAPIEngine())
decaExec.RegisterEngine(deca.NewDockerEngine())
decaExec.RegisterEngine(deca.NewSandboxEngine())
decaExec.RegisterEngine(deca.NewTunnelEngine())
```

---

## 4. Lifecycle Management — `nexus/internal/lifecycle/`

Node registration, TTL expiry, pre-drain, workload migration, and restart orchestration.

### Manager

```go
type Manager struct {
    lifecycles   map[string]*NodeLifecycle
    mu           sync.RWMutex
    wm           WorkloadManager     // workload deployment/removal
    autoReviver  *provider.AutoReviver
    fleetMgr     *fleet.Manager
    preWarn      time.Duration       // time before shutdown to start draining
    strategy     DrainStrategy       // "sequential" (default)
    policy       RestartPolicy       // "auto_restart" (default)
}
```

### Key Operations

| Operation | What It Does | Tests |
|-----------|-------------|-------|
| **RegisterNode** | Creates `NodeLifecycle` with platform-based lifespan | ✅ PASS |
| **UnregisterNode** | Removes node, drains and migrates workloads | ✅ PASS |
| **MigrateWorkload** | Moves workload from source to destination node | ✅ PASS |
| **RestartNode** | Pre-warms caches → drains workloads → triggers revive → restarts | ✅ PASS |
| **TTL Pre-Drain** | When node is expiring, redistributes workloads before shutdown | ✅ PASS |
| **Crash Detection** | Fleet marks node CRASHED → healing engine migrates workloads | ✅ PASS |

### Lifespan by Platform

| Platform | Default Lifespan |
|----------|-----------------|
| `lightning_ai` | 4h |
| `colab` | 12h |
| `render` | 24h |
| `vultr` | 720h (30 days) |
| `digitalocean` | 720h |
| `linode` | 720h |
| `custom` | 1h |
| `home-pc` | 720h |
| `default` | 720h |

### Drain Strategy

```
sequential → drain one workload at a time (default)
parallel   → drain all at once (not yet implemented)
```

---

## 5. Self-Healing — `nexus/internal/healing/`

Autonomous root-cause diagnosis and repair.

```
Node Health Monitor
    │
    ▼
Diagnosis Engine (rule-based)
    ├── CPU pressure → scale down / migrate
    ├── Memory pressure → scale down / migrate
    ├── Disk pressure → clean / migrate
    ├── Heartbeat miss → wait grace period → mark CRASHED
    └── Crash detected → Revive via AutoReviver
    │
    ▼
Repair Executor
    ├── Restart (call provider.Revive)
    ├── Migrate (call lifecycle.MigrateWorkload)
    ├── Drain (call lifecycle.RestartNode)
    └── Escalate (if repair fails → notify admin)
    │
    ▼
Outcome Watcher
    ├── Success → reset backoff, log recovery
    └── Failure → escalate, log for post-mortem
```

### Health Signals

| Signal | Source | Threshold |
|--------|--------|-----------|
| CPU usage | MetricSource | >90% = degraded, >95% = unhealthy |
| RAM usage | MetricSource | >90% = degraded, >95% = unhealthy |
| Disk usage | MetricSource | >85% = degraded, >95% = unhealthy |
| Heartbeat | Fleet | Miss > 30s → grace, > 60s → CRASHED |
| Circuit breaker | Fleet | 3 failures in 1min → open circuit |

### Repair Plans

| Diagnosis | Repair | Fallback |
|-----------|--------|----------|
| System overload | Scale down (reduce workload count) | Migrate to healthier node |
| Application crash | Restart node via provider.Revive | Migrate workloads |
| Network partition | Wait for reconnection (grace period) | Mark node offline, redistribute |
| Disk full | Clean cache/old data | Migrate workload |
| Unknown | Escalate to admin | Keep retrying with backoff |

---

## 6. Provider Comparison

| Feature | DigitalOcean | Linode | Vultr |
|---------|-------------|--------|-------|
| **Find by name** | `GET /droplets` → match Name | `GET /linode/instances` → match Label | `GET /instances` → match Label |
| **Find by tag** | ✅ `GET /droplets?tag_name=X` | ❌ (not implemented) | ❌ (not implemented) |
| **Reboot** | `POST /droplets/{id}/actions` | `POST /linode/instances/{id}/reboot` | `POST /instances/{id}/reboot` |
| **Create** | `POST /droplets` | `POST /linode/instances` | `POST /instances` |
| **API ID type** | int | int | string (UUID) |
| **Test coverage** | 7 tests | 6 tests | 6 tests |
| **Env var** | `DIGITALOCEAN_TOKEN` | `LINODE_TOKEN` | `VULTR_API_KEY` |
| **Region env** | `DO_REGION` | `LINODE_REGION` | `VULTR_REGION` |
| **Plan env** | `DO_SIZE` | `LINODE_SIZE` | `VULTR_PLAN` |
| **Image env** | `DO_IMAGE` | `LINODE_IMAGE` | `VULTR_IMAGE` |

---

*Generated from source: nexus/internal/provider/, nexus/internal/hypervisor/, nexus/internal/deca/, nexus/internal/lifecycle/, nexus/internal/healing/*
