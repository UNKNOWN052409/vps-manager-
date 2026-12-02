# Ceiling Benchmarks — VPS Manager / Fabric

## Domain: Distributed VPS Agent + Bandwidth Aggregation

### World Ceiling References

| Domain | Ceiling | Source |
|--------|---------|--------|
| **Agent Self-Update** | GitHub Actions / signed binary transparency | TUF / The Update Framework |
| **Watchdog Process** | systemd restart=always / supervisord | systemd docs |
| **Edge Cache** | Varnish / Nginx / CDN edge caching | Varnish architecture |
| **HTTP Range Serving** | Nginx range caching, CDN edge servers | RFC 7233 |
| **Bandwidth Aggregation** | BitTorrent multi-source swarming + mTCP | BitTorrent paper (Cohen 2003) |
| **Transport** | QUIC/HTTP3 + BBR congestion control | RFC 9000, Google BBR |

### Current Gaps (Sentry)

| Function | World Ceiling | Current | Gap |
|----------|--------------|---------|-----|
| `doSelfUpdate` | Signed binary transparency + hash verification | Raw HTTP download with size check | Medium |
| `doDeployWatchdog` | systemd restart=always + health checks | Static binary download | Low |
| Edge cache | Varnish-level caching (LRU, hit rates, CDN) | Basic file caching | High |
| Range serving | Nginx sendfile + thread pools | Sequential read + write | Medium |
| WebSocket transport | QUIC/HTTP3 | HTTP/1.1 WebSocket | High |
| Multi-source download | BitTorrent piece selection + swarming | Single-node sequential | Critical |

### Coverage Targets

| Package | Current | Target | Status |
|---------|---------|--------|--------|
| `sentry/cmd/agent` | 40.8% | ≥90% | ❌ Gap: 49.2% |
| `nexus/internal/turbo` | 33.8% | ≥90% | ❌ Gap: 56.2% |

---

## Domain: ML Inference Serving (Added 2026-07-14)

### World Ceiling Architecture Patterns

The following benchmarks are synthesized from 5 world-class ML inference serving systems. Each defines a specific architectural pattern. Our current `ml-engine/serve/` code is compared against each.

#### 1. NVIDIA Triton Inference Server
**Source:** https://github.com/triton-inference-server/server — official docs, architecture guide
**Version referenced:** 2.40+ (2024)

| Pattern | Description | Why Ceiling-Level |
|---------|-------------|-------------------|
| **Dynamic batching** | Automatically collects requests into batches up to a configurable size within a configurable max delay. Handles variable-sized inputs via padding/trimming. | Without this, CPU/GPU utilization is poor at low throughput. Ceiling systems achieve >90% device utilization. |
| **Concurrent model execution** | Multiple model instances run in parallel on different CPU threads or GPU streams. Each model has its own scheduler queue. | Prevents one slow model from blocking others. Required for mixed workloads. |
| **Model pipelines (ensemble)** | DAG of models where output of one feeds into another. Scheduler handles data dependencies automatically. | Enables multi-step inference without custom glue code. |
| **Model versioning** | Multiple versions of same model served simultaneously. Clients specify version via HTTP header. | Enables A/B testing, canary rollouts, and safe rollback. |
| **Warmup requests** | Sample requests sent to model on load to pre-allocate memory, warm caches, and JIT-compile kernels. | Eliminates cold-start latency spikes (can be 10-100x normal). |
| **Metrics** | Prometheus /metrics endpoint with per-model latency, request count, batch size, queue depth, cache hit rate. | Required for production observability. Without these, performance regression is invisible. |
| **Request tracing** | OpenTelemetry spans for each inference request through the entire pipeline. | Critical for debugging latency issues in multi-step pipelines. |

#### 2. TensorFlow Serving
**Source:** https://github.com/tensorflow/serving — official docs, TensorFlow blog
**Version referenced:** 2.15+ (2024)

| Pattern | Description | Why Ceiling-Level |
|---------|-------------|-------------------|
| **Model warmup** | Warmup requests defined in SavedModel via `assets.extra/` directory. Models are cold-started with sample data before serving. | TF Serving pioneered this. Production deployments see 40-60% reduction in p99 latency after warmup. |
| **Aspired version policy** | Can set `--model_config_file` to specify which versions to serve. Supports `latest`, `specific`, and `all` policies. | Granular control over model rollout without redeploying. |
| **Batching with scheduling** | Batching parameters (`max_batch_size`, `batch_timeout_micros`) are hot-reloadable via config file, not requiring restart. | Ceiling-level systems don't require restarts for config changes. |
| **gRPC + REST dual endpoints** | Both gRPC (for performance) and REST (for compatibility) are served from the same server. | REST for external, gRPC for internal. Ceiling systems support both. |

#### 3. Ray Serve
**Source:** https://docs.ray.io/en/latest/serve/index.html — official docs
**Version referenced:** 2.9+ (2024)

| Pattern | Description | Why Ceiling-Level |
|---------|-------------|-------------------|
| **Autoscaling** | Number of replicas scales based on request queue depth with configurable min/max replicas. | Eliminates over-provisioning. Ceiling systems scale to zero when idle. |
| **Model composition** | Deployments can call other deployments as part of a DAG. Ray handles routing, retries, and failure handling. | Enables modular deployment where each model is independently deployable/upgradable. |
| **Graceful shutdown** | Deployment replicas are drained of in-flight requests before being replaced during update. | Zero-downtime deployments require this. Without it, every model update drops requests. |
| **Request classifier** | Custom routing logic can route requests to different deployments based on request attributes. | Power user feature for multi-tenant or multi-task serving. |
| **OpenTelemetry integration** | Native support for OpenTelemetry tracing. Spans are created for each request through the deployment DAG. | Ceiling-level observability. Without traces, complex deployments are black boxes. |

#### 4. BentoML
**Source:** https://docs.bentoml.com/en/latest/ — official docs, BentoML blog
**Version referenced:** 1.2+ (2024)

| Pattern | Description | Why Ceiling-Level |
|---------|-------------|-------------------|
| **Adaptive batching** | Dynamic batch window adjusts based on incoming request rate. At low traffic, batches are smaller with shorter waits. At high traffic, batches grow. | Better than fixed window: adapts to traffic patterns automatically. |
| **Model lifecycle** | Models are versioned, tagged, and managed via a model store. Rollback is one command. | Without model store, version management is file-system ad-hoc. |
| **Runner abstraction** | Models are wrapped in a Runner that handles GPU allocation, batching, and queuing transparently. | Clean separation of inference logic from serving concerns. |
| **Distributed tracing** | Automatic OpenTelemetry tracing for every request through service → runner → model. | Zero-config observability. We hand-instrument this. |
| **Prometheus metrics** | Default metrics: request latency (p50/p90/p99), request count, in-flight requests, batch size, model load time. | BentoML ships with these built-in, no custom instrumentation needed. |

#### 5. Seldon Core
**Source:** https://docs.seldon.io/projects/seldon-core/en/latest/ — official docs
**Version referenced:** 1.18+ (2024)

| Pattern | Description | Why Ceiling-Level |
|---------|-------------|-------------------|
| **Inference graph** | Models connected in a DAG with routers, combiners, and transformers. Supports canary, A/B, multi-armed bandit, and ensemble rollout strategies. | Seldon's graph model is the most sophisticated deployment strategy system available. |
| **Explainers** | Attach an explainer (SHAP, ALIBI) to any model for prediction explanations. | Production ML without explainability is not ceiling-level for regulated environments. |
| **Outlier detection** | Pre-processor that can reject out-of-distribution inputs before they reach the model. | Critical for production safety — models fail silently on OOD data. |
| **Metrics** | Prometheus metrics per-model: predictions, failures, latency, and rollout metrics. | Standard for production ML. |

### Ceiling-Level Patterns Summary

These 27 patterns across 5 systems define the ceiling for ML inference serving. Organized by tier:

#### Tier 1 (Essential — must have for any production system)
| # | Pattern | Current Status | Source System |
|---|---------|---------------|--------------|
| 1 | Dynamic batching (adaptive) | ❌ Missing | Triton, BentoML |
| 2 | Request tracing (OpenTelemetry) | ❌ Missing | Triton, Ray, BentoML |
| 3 | Prometheus metrics per model | ❌ Missing | All 5 systems |
| 4 | Model warmup | ❌ Missing | Triton, TF Serving |
| 5 | Circuit breaker per model | ❌ Missing | Seldon (via outlier detection + routing) |

#### Tier 2 (Important — needed for reliability)
| # | Pattern | Current Status | Source System |
|---|---------|---------------|--------------|
| 6 | Graceful model reload (zero-downtime) | ❌ Missing | Ray Serve |
| 7 | Concurrent model execution | ⚠️ Partial (single-threaded) | Triton |
| 8 | Model versioning | ❌ Missing | TF Serving, BentoML |
| 9 | gRPC + REST dual endpoints | ❌ Missing (REST only) | TF Serving |

#### Tier 3 (Advanced — needed for sophisticated deployments)
| # | Pattern | Current Status | Source System |
|---|---------|---------------|--------------|
| 10 | Inference graph/DAG pipelines | ❌ Missing | Triton, Seldon |
| 11 | Autoscaling | ❌ Missing (single process) | Ray Serve |
| 12 | Canary/A-B deployment | ❌ Missing | Seldon, TF Serving |
| 13 | Explainability | ❌ Missing | Seldon |
| 14 | Out-of-distribution detection | ❌ Missing | Seldon |

### Current State vs World Ceiling

| Dimension | Current (`ml-engine/serve/`) | World Ceiling | Gap Score |
|-----------|---------------------------|---------------|-----------|
| Batching | None — each request processed individually | Adaptive dynamic batching (Triton, BentoML) | 10/10 |
| Request tracing | None — no OpenTelemetry | OTel spans for entire pipeline (Ray, BentoML) | 10/10 |
| Prometheus metrics | None for ML path | Per-model latency, batch, queue metrics | 10/10 |
| Model warmup | None — models loaded cold | Warmup with sample data on start (TF Serving) | 10/10 |
| Circuit breaker | None — failures propagate | Per-model circuit breaker with fallback (Seldon) | 10/10 |
| Graceful reload | None — no hot-swap | Zero-downtime model swap (Ray Serve) | 10/10 |
| Model versioning | None — single version | Versioned model store, rollback (BentoML) | 10/10 |
| Concurrent execution | Synchronous single-threaded | Parallel model instances (Triton) | 8/10 |
| gRPC support | REST only | gRPC + REST dual serving (TF Serving) | 8/10 |
| Autoscaling | Single process | Scale-to-zero replicas (Ray Serve) | 9/10 |
| Inference DAG | None | Multi-step pipeline graph (Seldon) | 9/10 |
| OOD detection | None | Outlier rejection pre-processor (Seldon) | 9/10 |

**Overall: ~5% toward ceiling level for ML inference serving.**

### Key Architectural Differences

1. **Triton's approach**: C++ server with GPU-optimized batching. We're Python with CPU-only ONNX. Direct comparison is unfair — Triton's ceiling is specific to GPU serving at scale. But the architectural patterns (batching, metrics, tracing) apply universally.

2. **BentoML's approach**: Python-first, similar to our stack. Most directly comparable. BentoML's adaptive batching, OTel tracing, and model store are patterns we should implement.

3. **Ray Serve's approach**: Distributed Python serving with autoscaling. Overkill for our single-node use case. But the graceful reload and model composition patterns are relevant.

4. **Our constraint**: Single-machine, CPU-only, <512MB RAM, zero billing. This means:
   - Full Triton/Ray deployment is out of scope (too heavy)
   - But the *architectural patterns* (batching, metrics, tracing, circuit breakers) can be implemented in <200 lines each
   - gRPC is out of scope (too heavy for single-node)
   - Autoscaling is out of scope (single process)

### Implementation Priority for Our Context

| Priority | Pattern | Rationale |
|----------|---------|-----------|
| P0 | Adaptive batching | Highest impact: batch size 1 wastes CPU. 2-4x throughput gain. |
| P1 | Circuit breaker | Production safety: isolate failing models |
| P2 | OpenTelemetry tracing | Debuggability: can't optimize what we can't trace |
| P3 | Model warmup | Eliminate cold-start latency spikes |
| P4 | Graceful reload | Zero-downtime model updates |
| P5 | Prometheus metrics | Observability for production monitoring |

Lowest-hanging fruit: batching + circuit breaker + tracing can be implemented in ~500 lines total and close the biggest gaps. Model warmup and graceful reload add ~300 more. Autoscaling, gRPC, OOD detection, inference DAGs are out of scope for this project (single-node, CPU-only, <2000 req/day expected).
