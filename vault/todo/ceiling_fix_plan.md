# Ceiling Fix Plan — ML Inference Serving

**Date:** 2026-07-14
**Basis:** Gap analysis `vault/verification/vps-manager/2026-07-14_ml_inference_serving_gap_analysis.md`
**Source research:** `vault/references/ceiling_benchmarks.md` (ML Inference Serving section)
**Target:** Close 6 in-scope gaps against world-class ML inference serving architectures

---

## Fix Priority Order

### P0: Adaptive Batching (batcher.py + modify service.py)

**Why P0:** Batching gives 2-4x throughput improvement on batch size 4-8. Highest ROI. BentoML and Triton both consider this essential.

**What to change:**
- NEW `ml-engine/serve/batcher.py` — RequestBatcher class with:
  - Per-model queue (dict of model_name → deque of (request, future))
  - Background thread that drains queues on timer (1-50ms adaptive window)
  - Dynamic batch window: shorter at low throughput, longer at high
  - Max batch size per model type (configurable)
  - Timeout for partial batches
  - Prometheus metrics: batch_size, wait_time_ms, throughput
- MODIFY `service.py` — Replace direct model calls with submit_to_batcher()

**Estimated: 200 lines**
**Risks:** Adds latency at low throughput. Must be optional (bypass when batch_size=1).
**Rollback:** Set `batch_size=1` or `batch_enabled=false` → no batching logic runs.

---

### P1: Circuit Breaker Per Model (modify amaranth.py)

**Why P1:** Production safety. Currently, any model failure → HTTP 500. Circuit breaker isolates failures.

**What to change:**
- MODIFY `amaranth.py`:
  - Add `CircuitBreaker` class with states: CLOSED, OPEN, HALF_OPEN
  - Configurable: failure_threshold (default 3), recovery_timeout (default 30s)
  - On OPEN: fallback to cached prediction or secondary expert
  - On HALF_OPEN: allow 1 trial request, if success → CLOSED, if fail → OPEN
  - Thread-safe state transitions
  - Prometheus gauge: circuit_breaker_state{expert="name"}
- MODIFY `Expert.predict()` to run through circuit breaker

**Estimated: 150 lines**
**Risks:** Must not mask transient errors. Must still propagate when all experts fail.
**Rollback:** Set failure_threshold=999 → never opens.

---

### P2: OpenTelemetry Tracing (modify ceiling_arch.py + requirements.txt)

**Why P2:** Debuggability. Without tracing, latency issues in multi-step inference are invisible.

**What to change:**
- MODIFY `ml-engine/requirements.txt`:
  - Add `opentelemetry-api>=1.20,<2.0` (optional, no-op when not installed)
  - Add `opentelemetry-sdk>=1.20,<2.0` (optional, no-op when not installed)
- MODIFY `ceiling_arch.py`:
  - Create tracer provider on startup (no-op by default, OTLP if env var set)
  - In `infer()`: create root span with `request_type` attribute
  - Child spans for: amaranth_route, neuroplastic_observe, metalania_observe
  - Record latency_ms, expert_name, drift_detected as span attributes
  - Graceful degradation: if OTel import fails, silently skip tracing

**Estimated: 100 lines + dependency**
**Risks:** OTel adds ~50KB. OTLP exporter requires network. Must be no-op by default.
**Rollback:** Don't set `OTEL_EXPORTER_OTLP_ENDPOINT` → spans are created but not exported.

---

### P3: Model Warmup (modify ceiling_arch.py, amaranth.py, service.py)

**Why P3:** First inference currently pays cold-start penalty. Warmup eliminates it.

**What to change:**
- MODIFY `ceiling_arch.py::warmup()`:
  - After all experts are registered, send 2-3 sample inference requests through each
  - Use Expert-specific sample data (dict with model-appropriate keys)
  - Warmup timeout: 30s max, don't block startup
  - Log warmup results (success/failure per expert)
- MODIFY `amaranth.py::Expert`:
  - Add `is_warmed_up` flag
  - Add `warmup_payload` field for sample data

**Estimated: 80 lines**
**Risks:** Warmup failure should not prevent startup. Some models may need specific input shapes.
**Rollback:** Models serve without warmup (current behavior).

---

### P4: Graceful Model Reload (modify amaranth.py + ceiling_arch.py)

**Why P4:** Current system requires restart for any model update. Zero-downtime reload enables online updates.

**What to change:**
- MODIFY `amaranth.py::Expert`:
  - Add `reload(new_model_fn, new_version)` method
  - Use `threading.RLock` to guard model_fn pointer swap
  - In-flight requests complete with old model_fn before swap
  - Keep previous version in `previous_model_fn` for rollback
- MODIFY `ceiling_arch.py`:
  - Add `reload_expert(name, new_model_fn)` method
  - Add `/admin/reload` endpoint in `service.py`
  - Add `/admin/rollback` endpoint

**Estimated: 100 lines**
**Risks:** Python GIL means "zero-downtime" is cooperative. Long-running predictions might hold old reference.
**Rollback:** Restart server (current behavior).

---

### P5: Prometheus Metrics (modify service.py + requirements.txt)

**Why P5:** Production observability. Without metrics, performance regression is invisible.

**What to change:**
- MODIFY `ml-engine/requirements.txt`:
  - Add `prometheus-client>=0.19,<1.0`
- MODIFY `service.py`:
  - Register Prometheus: Counter(requests_total, model=), Counter(failures_total, model=), Histogram(latency_seconds, model=), Gauge(in_flight_requests, model=)
  - Add `/metrics` endpoint
  - Update request handlers to increment counters and observe histograms
- MODIFY `ceiling_arch.py::infer()`:
  - Increment per-model request counter
  - Observe latency histogram after prediction

**Estimated: 70 lines + dependency**
**Risks:** Prometheus client is pure Python, <20KB. No risk.
**Rollback:** Remove `/metrics` endpoint.

---

## Out-of-Scope (Accepted Gaps)

These patterns are explicitly rejected for this project scope:

| Pattern | Reason for Rejection |
|---------|---------------------|
| Concurrent model execution | Single-node, CPU-only, low throughput. Synchronous is sufficient. |
| Model versioning (HTTP header) | Single-server, no multi-tenant model selection. Code-level versioning is enough. |
| gRPC support | Adds ~2MB binary, protobuf compilation. REST is sufficient for this use case. |
| Inference DAG pipelines | Models are independent types, not multi-step pipelines. |
| Autoscaling | Single process. No replicas to scale. |
| OOD detection | Low-risk input domain (server metrics). False positives worse than false negatives. |

## Implementation Order

```
Phase 1 (this session):  P0 (batching) + P1 (circuit breaker) + P3 (warmup)
                           → These are independent, can be done in parallel
                           → Highest impact, lowest risk

Phase 2 (next session):   P2 (tracing) + P4 (graceful reload) + P5 (metrics)
                           → These need P0/P1 working first for integration testing
```

## Verification Gate

After all Phase 1 fixes:
1. Python syntax check (6 files: batcher.py + 5 modified)
2. Import/instantiation test
3. Integration test with registered experts: batching -> circuit breaker -> warmup
4. go build ./cmd/server/ (expect no changes needed)
5. go vet ./cmd/server/
6. go test 8 packages
7. pi_verify.py placeholder scan
8. Update vault test results

---

*Written per Rule.md §1.3 STEP 4 (Plan) and §10.1 (Mandatory Pre-Work Checklist)*
