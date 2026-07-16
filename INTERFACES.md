# Interface Reference — All 49 Go Interfaces Across 6 Modules

All interface declarations found across `nexus/`, `client/`, `sentry/`, `protocol/`, `chaos/harness/`, `scale_test/`. Excludes test files.

---

## 1. Core Engine & Runtime

### `Engine` — `nexus/internal/deca/engine.go:138`

The central abstraction for all compute engines (SSH, WebSocket, Lightning, Colab, Render, Custom, API, Docker, Sandbox, Tunnel).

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

**Implementations:** 10 engines (SSH, WSAgent, Lightning, Colab, Render, Custom, API, Docker, Sandbox, Tunnel).

---

### `RuntimeAdapter` — `nexus/internal/adapter/adapter.go:22`

Bridges engine types to workload types. Each adapter wraps one engine and implements the deploy lifecycle.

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

**Registry:** `Registry` struct at `adapter.go:62` — holds `map[protocol.WorkloadType]RuntimeAdapter`. Methods: `Register`, `Get`, `GetAll`, `MustRegisterAll`.

---

### `Agent` — `nexus/internal/multiagent/agents.go:60`

```go
type Agent interface {
    ID() string
    Role() string
    Process(ctx context.Context, input string) (string, error)
    Memory() Memory
    SetMemory(m Memory)
}
```

---

## 2. Provider & Cloud Integration

### `Reviver` — `nexus/internal/provider/provider.go:18`

VPS power-cycle via provider API. Used for auto-revival of crashed cells.

```go
type Reviver interface {
    Name() string
    Revive(ctx context.Context, nodeID string) error
}
```

**Implementations:** DigitalOcean (`digitalOcean`), Linode (`linode`), Vultr (`vultrImpl`).

---

### `Creator` — `nexus/internal/provider/provider.go:27`

VPS provisioning for auto-scaling.

```go
type Creator interface {
    Name() string
    Create(ctx context.Context, name, group string) error
}
```

**Implementations:** Same 3 providers as Reviver.

---

### `Reviver` (healing) — `nexus/internal/healing/engine.go:22`

Health-aware reviver with backoff:

```go
type Reviver interface {
    Revive(ctx context.Context, nodeID string) error
    ResetBackoff(nodeID string)
}
```

---

### `Provider` (hypervisor) — `nexus/internal/hypervisor/hypervisor.go:48`

Fully-featured compute lifecycle provider:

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

---

### `PriceProvider` — `nexus/internal/optimizer/provider_pricing.go:250`

```go
type PriceProvider interface {
    FetchPrices() ([]ProviderPriceEntry, error)
}
```

---

## 3. Transport & Networking

### `Transport` (gossip) — `nexus/internal/gossip/gossip.go:142`

P2P message transport for distributed consensus:

```go
type Transport interface {
    SendTo(addr string, msg []byte) error
    Receive(timeout time.Duration) (msg []byte, from string, err error)
    Addr() string
    Close() error
}
```

---

### `Transport` (sentry) — `sentry/cmd/agent/transport.go:24`

Cell-to-nexus communication:

```go
type Transport interface {
    Dial(ctx context.Context, addr string) error
    Send(ctx context.Context, env *protocol.Envelope) error
    Receive(ctx context.Context) (*protocol.Envelope, error)
    Close() error
    IsConnected() bool
}
```

---

### `TransportObserver` — `nexus/internal/fleet/registry.go:61`

```go
type TransportObserver interface {
    ObserveTransfer(src, dst string, bytes int64, duration time.Duration, success bool)
}
```

---

### `BandwidthScorer` — `nexus/internal/reverse/reverse.go:35`

```go
type BandwidthScorer interface {
    ScoreBandwidth(cellID string, bps float64, latency time.Duration) float64
}
```

---

### `Scorer` — `nexus/internal/turbo/downloader.go:30`

```go
type Scorer interface {
    Score(cellID string, bps float64) float64
}
```

---

## 4. Storage & Backend

### `Backend` (mount) — `nexus/internal/mount/backend.go:38`

Unified filesystem abstraction over local dirs, S3, Dropbox, GDrive, SQLite:

```go
type Backend interface {
    OpenRead(path string) (io.ReadCloser, error)
    OpenWrite(path string) (io.WriteCloser, error)
    List(path string) ([]FileInfo, error)
    Stat(path string) (FileInfo, error)
    Mkdir(path string) error
    Remove(path string) error
    Rename(src, dst string) error
    Close() error
}
```

**Implementations:** `LocalDirBackend`, `S3Backend`, `DropboxBackend`, `GDriveBackend`, `DatabaseBackend`.

---

### `StorageBackend` — `nexus/internal/objectfabric/fabric.go:52`

```go
type StorageBackend interface {
    Get(key string) ([]byte, error)
    Set(key string, data []byte) error
    Delete(key string) error
    List(prefix string) ([]string, error)
}
```

---

### `CommandSender` — `nexus/internal/objectfabric/cell_backend.go:16`

```go
type CommandSender interface {
    SendCommand(cmd *Command) error
}
```

---

## 5. Scheduling & Planning

### `CellProvider` — `nexus/internal/planner/planner.go:17`

```go
type CellProvider interface {
    ListAlive() []CellInfo
    GetCell(id string) (CellInfo, bool)
    GetReservoir() ReservoirSummary
}
```

---

### `ReliabilitySource` — `nexus/internal/planner/planner.go:53`

```go
type ReliabilitySource interface {
    ProviderReliability(provider string) float64
}
```

---

### `TraceRecorder` — `nexus/internal/planner/planner.go:58`

```go
type TraceRecorder interface {
    RecordTrace(intentID string, plan *ExecutionPlan, candidates []CandidateEvaluation)
}
```

---

### `DataLocalityQuerier` — `nexus/internal/planner/planner.go:63`

```go
type DataLocalityQuerier interface {
    ScoreLocality(datasetID, cellID string) float64
}
```

---

### `CapabilityScorer` — `nexus/internal/planner/planner.go:70`

```go
type CapabilityScorer interface {
    ScoreCapabilityFit(cellID string, goal string, budgetMaxRAMGB float64, budgetMaxGPUs int) float64
}
```

---

### `CapabilityLister` — `nexus/internal/gpumanager/allocator.go:23`

```go
type CapabilityLister interface {
    AllCells() []*livingcap.CellProfile
    FindBest(workloadType string, maxResults int) []livingcap.CellProfileSnapshot
}
```

---

### `CapabilitySource` — `nexus/internal/executioncognition/engine.go:160`

```go
type CapabilitySource interface {
    AllCells() []*livingcap.CellProfile
    FindBest(workloadType string, maxResults int) []livingcap.CellProfileSnapshot
}
```

---

### `KnowledgeViewer` — `nexus/internal/cognitive/scheduler.go:626`

```go
type KnowledgeViewer interface {
    ViewKnowledge() *KnowledgeSnapshot
}
```

---

### `MetricSource` — `nexus/internal/virtual/scheduler.go:924`

```go
type MetricSource interface {
    ReadMetric(name string) (float64, error)
    ReadAllMetrics() (map[string]float64, error)
}
```

---

### `Predictor` — `nexus/internal/autonomy/autonomy.go:71`

```go
type Predictor interface {
    Predict(ctx context.Context, nodeID string) (Prediction, error)
    Record(ctx context.Context, nodeID string, actual Prediction) error
    Close() error
}
```

---

## 6. Bandwidth Merger Subsystem

### `AuthVerifier` — `nexus/internal/bandwidth_merger/bond/bond.go:847`

```go
type AuthVerifier interface {
    Verify(token string) (string, error) // returns peer identity
}
```

---

### `BondBandwidthProxy` — `nexus/internal/bandwidth_merger/bond/bond.go:854`

```go
type BondBandwidthProxy interface {
    SendTo(id string, data []byte) error
    ReceiveFrom(id string) ([]byte, error)
    Metrics() map[string]float64
}
```

---

### Platform interfaces — `nexus/internal/bandwidth_merger/platform/platform.go`

```go
type Socket interface {
    ReadFrom(buf []byte) (n int, addr string, err error)
    WriteTo(buf []byte, addr string) error
    Close() error
}

type Timer interface {
    C() <-chan time.Time
    Reset(d time.Duration)
    Stop() bool
}

type Storage interface {
    Set(key string, value interface{}) error
    Get(key string) (interface{}, error)
    Delete(key string) error
    List() ([]string, error)
}

type Metrics interface {
    Record(key string, value float64)
    Snapshot() map[string]float64
}
```

---

### `SecureStore` — `nexus/internal/bandwidth_merger/security/security.go:689`

```go
type SecureStore interface {
    Set(key string, value []byte) error
    Get(key string) ([]byte, error)
    Delete(key string) error
    List() ([]string, error)
}
```

---

### Thermal monitor interfaces — `nexus/internal/bandwidth_merger/thermal/engine.go:307-335`

```go
type CPUMonitor interface {
    Temperature() (float64, error)
    Usage() (float64, error)
}

type GPUMonitor interface {
    Temperature() (float64, error)
    Usage() (float64, error)
}

type BatteryMonitor interface {
    Level() (float64, error)     // 0.0–1.0
    Charging() bool
}

type MemoryMonitor interface {
    Usage() (float64, error)     // 0.0–1.0
    Available() (uint64, error)
}

type StorageMonitor interface {
    Usage() (float64, error)     // 0.0–1.0
    Available() (uint64, error)
}
```

---

## 7. Auth & Middleware

### `AuthTokenStore` — `nexus/cmd/server/middleware/middleware.go:25`

```go
type AuthTokenStore interface {
    ValidateToken(ctx context.Context, token string) (userID string, role string, err error)
    BindToken(ctx context.Context, token, userID, role string) error
    RevokeToken(ctx context.Context, token string) error
}
```

---

### `RateLimiter` — `nexus/cmd/server/middleware/middleware.go:31`

```go
type RateLimiter interface {
    Allow(key string) bool
    Remaining(key string) int
    Reset(key string)
}
```

---

### `BandwidthShareStore` — `nexus/cmd/server/middleware/middleware.go:36`

```go
type BandwidthShareStore interface {
    RecordShare(userID string, bytes int64)
    GetShare(userID string) int64
    ResetShares()
}
```

---

## 8. Evolution & Genome

### `Genome` — `nexus/internal/evolution/genome.go:43`

```go
type Genome interface {
    Encode() []byte
    Decode(data []byte) error
    Mutate(rate float64)
    Crossover(other Genome) Genome
    Fitness() float64
    SetFitness(f float64)
}
```

---

### `TwinSimulator` — `nexus/internal/evolution/engine.go:74`

```go
type TwinSimulator interface {
    Simulate(genome Genome) (fitness float64, err error)
}
```

---

### `EventPublisher` — `nexus/internal/evolution/engine.go:84`

```go
type EventPublisher interface {
    Publish(event EvolutionEvent) error
}
```

---

### `PolicyApplier` — `nexus/internal/evolution/engine.go:90`

```go
type PolicyApplier interface {
    Apply(policy Policy) error
}
```

---

## 9. Workload Management

### `WorkloadManager` (bot) — `nexus/internal/bot/bot.go:83`

```go
type WorkloadManager interface {
    List(cellID string) ([]CellWorkload, error)
    Deploy(cellID string, wl Workload) error
    Status(cellID, workloadID string) (string, error)
    Remove(cellID, workloadID string) error
}
```

---

### `WorkloadManager` (lifecycle) — `nexus/internal/lifecycle/manager.go:108`

```go
type WorkloadManager interface {
    Deploy(ctx context.Context, cellID string, wl *Workload) error
    Remove(ctx context.Context, cellID, workloadID string) error
    List(ctx context.Context, cellID string) ([]*Workload, error)
    Status(ctx context.Context, cellID, workloadID string) (*WorkloadStatus, error)
}
```

---

## 10. Misc / Supporting

### `Backend` (inference) — `nexus/internal/inference/inference.go:47`

```go
type Backend interface {
    Predict(ctx context.Context, input []byte) ([]byte, error)
    BatchPredict(ctx context.Context, inputs [][]byte) ([][]byte, error)
    Health() (string, error)
}
```

---

### `ControllerStatsProvider` — `nexus/internal/metrics/exporter.go:330`

```go
type ControllerStatsProvider interface {
    Stats() map[string]interface{}
}
```

---

## Summary

| Category | Interfaces | Count |
|----------|-----------|-------|
| Core Engine & Runtime | `Engine`, `RuntimeAdapter`, `Agent` | 3 |
| Provider & Cloud | `Reviver`, `Creator`, `Provider`, `PriceProvider` | 5 |
| Transport & Networking | `Transport`×2, `TransportObserver`, `BandwidthScorer`, `Scorer` | 5 |
| Storage & Backend | `Backend`, `StorageBackend`, `CommandSender` | 3 |
| Scheduling & Planning | `CellProvider`, `ReliabilitySource`, `TraceRecorder`, `DataLocalityQuerier`, `CapabilityScorer`, `CapabilityLister`, `CapabilitySource`, `KnowledgeViewer`, `MetricSource`, `Predictor` | 10 |
| Bandwidth Merger | `AuthVerifier`, `BondBandwidthProxy`, `Socket`, `Timer`, `Storage`, `Metrics`, `SecureStore`, `CPUMonitor`, `GPUMonitor`, `BatteryMonitor`, `MemoryMonitor`, `StorageMonitor` | 12 |
| Auth & Middleware | `AuthTokenStore`, `RateLimiter`, `BandwidthShareStore` | 3 |
| Evolution & Genome | `Genome`, `TwinSimulator`, `EventPublisher`, `PolicyApplier` | 4 |
| Workload Management | `WorkloadManager`×2 | 2 |
| Misc | `Backend` (inference), `ControllerStatsProvider` | 2 |
| **Total** | | **49** |
