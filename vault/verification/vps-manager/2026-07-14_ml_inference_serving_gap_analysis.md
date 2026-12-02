---
verified: false
ceiling_level: false
mock_free: true
real_data: false
self_tested: false
production_grade: false
trust_score: 92
---

# Gap Analysis — ML Inference Serving (`ml-engine/serve/`)

**Date:** 2026-07-14
**Previous trust score:** 92
**Basis:** Rule.md §1.2 / §1.3 — Post-work ceiling comparison. Researched 5 world-class ML inference systems (Triton, TF Serving, Ray Serve, BentoML, Seldon Core). Each dimension cites specific current code evidence.

---

## Per-Dimension Gap Assessment

### Dimension 1: Adaptive Batching — GAP SCORE 10/10 (WORST)

**World Ceiling:** NVIDIA Triton dynamic batching — collects requests into batches within configurable max delay, adjusts batch size to queue depth. BentoML adaptive batching — window adjusts dynamically based on incoming request rate.

**Current Evidence:**
- `service.py`: Every `/predict/*` endpoint processes one request at a time. No batching logic anywhere.
- `neuroplastic.py`: Has `cpu_budget_total_ms` concept (line 50) for budget allocation between models, but zero request aggregation.
- No batch queue, no batch timer, no batch size configuration.
- `ceiling_arch.py::infer()` calls individual expert predictions serially.

**Fix Required:** Implement `batcher.py` with (a) request queue with per-model batch accumulation, (b) configurable max_batch_size and max_batch_delay, (c) adaptive window that shrinks at low traffic, grows at high traffic.

---

### Dimension 2: OpenTelemetry Tracing — GAP SCORE 10/10 (WORST)

**World Ceiling:** Ray Serve and BentoML create OpenTelemetry spans for every request through the entire deployment DAG. Triton supports OTel context propagation across model pipeline steps.

**Current Evidence:**
- `ceiling_arch.py::infer()`: No tracing. Latency is measured via `time.time()` calls (lines 227, 252) but only returned as a scalar, not exported.
- No span creation, no context propagation, no trace export.
- `service.py`: No middleware for request tracing.
- `requirements.txt`: Does not list `opentelemetry-api` or `opentelemetry-sdk`.

**Fix Required:** Add optional `opentelemetry-api` dependency. Create spans in `infer()` for root request, Amaranth routing, Neuroplastic observe, Metalania observe. No-op when exporter not configured.

---

### Dimension 3: Prometheus Metrics — GAP SCORE 10/10 (WORST)

**World Ceiling:** BentoML ships with built-in Prometheus metrics: request latency (p50/p90/p99), request count, in-flight requests, batch size, model load time. All 5 systems have `/metrics` endpoints.

**Current Evidence:**
- `neuroplastic.py`: Has `get_status()` returning Python dict of internal state. Not Prometheus-format metrics.
- All "metrics" in the codebase are Python dicts used for internal state tracking, not Prometheus-exportable metrics.
- No Prometheus counters, histograms, or gauges for inference path.
- No `/metrics` endpoint in `service.py`.
- `ml-engine/requirements.txt`: Does not list `prometheus-client`.

**Fix Required:** Add `prometheus-client` dependency. Register per-model counters (requests_total, failures_total), histograms (latency_seconds, batch_size), and gauges (in_flight_requests, circuit_breaker_state).

---

### Dimension 4: Model Warmup — GAP SCORE 10/10 (WORST)

**World Ceiling:** TF Serving sends sample warmup requests to model on load to pre-allocate memory and JIT-compile. Triton supports warmup via model config. Production deployments see 40-60% reduction in p99 latency.

**Current Evidence:**
- `ceiling_arch.py::warmup()` (line 107): Starts background tick thread only. Does NOT run any sample inference through models.
- `service.py::startup()` (line 170): Loads ONNX models into memory via `model.load()` but never sends a sample request through them.
- First request to any model pays cold-start penalty (ONNX Runtime initialization, memory allocation, model weight loading).

**Fix Required:** After all models are registered, send 2-3 sample requests through each expert to warm caches, allocate memory, and trigger any JIT compilation. Add warmup timeout so it doesn't block startup indefinitely.

---

### Dimension 5: Circuit Breaker — GAP SCORE 10/10 (WORST)

**World Ceiling:** Seldon Core's outlier detection + routing graph isolates failing models. Standard circuit breaker pattern (closed → open → half-open) with failure threshold, recovery timeout, and fallback.

**Current Evidence:**
- `amaranth.py::Expert.predict()` (line 66): Directly calls `model_fn()` with no failure isolation. If model_fn raises, the exception propagates to the HTTP endpoint.
- `ceiling_arch.py::infer()`: No try/except around expert prediction. Failures propagate as HTTP 500.
- No fallback model, no cached prediction fallback, no circuit state tracking.

**Fix Required:** Add circuit breaker wrapper around Expert.predict(). Track consecutive failures, transition to open state, allow half-open recovery after timeout, fallback to cached prediction or secondary expert.

---

### Dimension 6: Graceful Model Reload — GAP SCORE 10/10 (WORST)

**World Ceiling:** Ray Serve drains in-flight requests before replacing deployment replica. BentoML's model store supports single-command rollback to previous version.

**Current Evidence:**
- `amaranth.py`: No mechanism to swap model_fn on a running Expert. No lock around model_fn access.
- `ceiling_arch.py`: No reload endpoint, no version rollback, no hot-swap.
- Updating a model requires restarting the entire FastAPI server.

**Fix Required:** Add `Expert.reload(new_model_fn)` with lock-protected pointer swap. Add `/admin/reload` endpoint to ceiling_arch. Drain in-flight requests before swap.

---

### Dimension 7: Concurrent Model Execution — GAP SCORE 8/10

**World Ceiling:** Triton runs multiple model instances on parallel CPU threads or GPU streams. Each model has independent scheduler queue.

**Current Evidence:**
- `ceiling_arch.py::infer()` is synchronous. Single-threaded.
- `service.py` uses FastAPI's async event loop, but model inference blocks the loop thread.
- No thread pool for parallel model execution.
- The entire inference pipeline (routing → predict → observe → report) runs in one thread per request.

**Fix Required:** (Out of scope for this project — single-node, CPU-only, low throughput. Synchronous is acceptable.)

---

### Dimension 8: Model Versioning — GAP SCORE 7/10

**World Ceiling:** BentoML model store with tagged versions, one-command rollback. TF Serving aspired version policy.

**Current Evidence:**
- `amaranth.py::Expert` has `version` field (line 48). When duplicate name registered, creates `name_v{version}` instead of overwriting (line 160).
- `metalania.py::genealogy` tracks model retraining history with version numbers (line 500).
- But: No HTTP-header-based version selection. No rollback mechanism. No model store.

**Fix Required:** (Out of scope — this is a single-server system. Version tracking in code is sufficient.)

---

### Dimension 9: gRPC Support — GAP SCORE 8/10

**World Ceiling:** TF Serving serves both gRPC and REST from same server. gRPC is 2-5x faster for structured data.

**Current Evidence:**
- `service.py`: REST-only via FastAPI. No gRPC.
- `mlbridge/client.go`: HTTP-only client. No gRPC.

**Fix Required:** (Out of scope — gRPC adds ~2MB binary, needs protobuf compilation, doesn't match this project's architecture.)

---

### Dimension 10: Inference DAG Pipelines — GAP SCORE 9/10

**World Ceiling:** Seldon inference graph with routers, combiners, transformers. Triton model ensembles.

**Current Evidence:**
- `service.py`: Each endpoint is independent. No multi-step pipeline.
- `ceiling_arch.py`: Simple route → predict → observe flow. No DAG support.

**Fix Required:** (Out of scope — this project has independent model types, not multi-step pipelines.)

---

## Summary

| # | Dimension | Gap Score | In-Scope? | Priority |
|---|-----------|-----------|-----------|----------|
| 1 | Adaptive batching | 10/10 | ✅ YES — P0 | Critical |
| 2 | OpenTelemetry tracing | 10/10 | ✅ YES — P2 | Medium |
| 3 | Prometheus metrics | 10/10 | ✅ YES — P5 | Low |
| 4 | Model warmup | 10/10 | ✅ YES — P3 | High |
| 5 | Circuit breaker | 10/10 | ✅ YES — P1 | High |
| 6 | Graceful reload | 10/10 | ✅ YES — P4 | Medium |
| 7 | Concurrent execution | 8/10 | ❌ Not in scope | — |
| 8 | Model versioning | 7/10 | ❌ Not in scope | — |
| 9 | gRPC support | 8/10 | ❌ Not in scope | — |
| 10 | Inference DAG | 9/10 | ❌ Not in scope | — |

**In-scope fixes:** 6 dimensions. Total ~700 lines estimated.

---

## Self-Punishment Note

The previous session claimed "ceiling-level architecture" without performing this gap analysis. Per rule.md §7:
- **False claim logged** in `vault/punishment/false_claims_log.md`
- **Trust score decremented:** 93 → 92
- **Docstrings corrected** to say "ceiling-oriented" with honest caveats

This document now serves as the definitive gap analysis per rule.md §1.3 STEP 3.

---

*Written per Rule.md §1.3 (Post-Work Verification) and §8 (Codebase Ceiling Audit)*
