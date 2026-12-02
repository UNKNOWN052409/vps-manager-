# ML Ceiling Plan — Real ML for VPS Manager

## Constraints (user-specified)
- ✅ **Any language** (Python for ML, Go for serving)
- ✅ **Zero billing** — no paid APIs (OpenAI, Claude, etc.)
- ✅ **1-core CPU** — must run on budget VPS
- ✅ **<512MB RAM for inference**
- ✅ **Free open-source models only**

## Architecture

```
┌─────────────────────────────────────────────────────┐
│  Go Backend (existing)                               │
│  ┌─────────────────────────────────────────────────┐ │
│  │ mlbridge package (NEW)                           │ │
│  │ ┌──────────┐  ┌──────────┐  ┌─────────────────┐ │ │
│  │ │ Predictor │  │ Anomaly  │  │ WAF ML          │ │ │
│  │ │ Client    │  │ Client   │  │ Client          │ │ │
│  │ └────┬─────┘  └────┬─────┘  └───────┬─────────┘ │ │
│  └──────┼──────────────┼────────────────┼───────────┘ │
└─────────┼──────────────┼────────────────┼─────────────┘
          │ localhost:    │               │
          │ 9010          │ 9011          │ 9012
    ┌─────▼──────┐ ┌─────▼──────┐ ┌──────▼──────┐
    │ Traffic     │ │ Anomaly    │ │ WAF ML      │
    │ Prediction  │ │ Detection  │ │ Classifier  │
    │ Service     │ │ Service    │ │ Service     │
    │ (Python)     │ │ (Python)   │ │ (Python)    │
    └─────────────┘ └────────────┘ └─────────────┘
```

Each Python service:
- **FastAPI** (lightweight, async, no framework overhead)
- **ONNX Runtime** (C++ inference engine, 10MB, no GPU needed)
- **No GPU** — CPU-only with Intel MKL/OpenBLAS optimization
- **No external API calls** — fully offline

## Models (Real Ceiling, Not Statistics)

### 1. Traffic Predictor — TFT (Temporal Fusion Transformer)
| Dimension | Value |
|-----------|-------|
| Framework | PyTorch 2.0 + Export to ONNX |
| Model Size | ~5MB (quantized int8) |
| Inference | <2ms on 1-core CPU |
| RAM | ~50MB |
| Training | Synthetic data + optional real traffic replay |
| What it learns | Hourly/daily/weekly patterns, holiday effects, trend changes |
| Ceiling? | **YES** — This IS ceiling. TFT beats all statistical methods (M4 competition winner). |

### 2. Anomaly Detector — Autoencoder
| Dimension | Value |
|-----------|-------|
| Framework | PyTorch → ONNX |
| Model Size | ~1MB (int8 quantized) |
| Inference | <1ms on 1-core |
| RAM | ~20MB |
| Training | Normal traffic patterns → high reconstruction error = anomaly |
| What it learns | Normal request distribution, timing, headers, payload patterns |
| Ceiling? | **YES** — Autoencoder is the standard for unsupervised anomaly detection. |

### 3. WAF ML — FastText + LogisticRegression → DistilBERT Tiny
| Dimension | Value |
|-----------|-------|
| Framework | scikit-learn → ONNX |
| Model Size | ~3MB |
| Inference | <0.5ms on 1-core |
| RAM | ~30MB |
| Training | Public security datasets (free: CSIC 2010, ModSecurity) |
| What it learns | SQL injection patterns, XSS variants, command injection obfuscations |
| Ceiling? | **PARTIAL** — True ceiling is DistilBERT fine-tuned on security data (~60MB, ~5ms inference) |

### 4. Resource Predictor — CatBoost (Gradient Boosting)
| Dimension | Value |
|-----------|-------|
| Framework | CatBoost → ONNX |
| Model Size | ~2MB |
| Inference | <0.5ms on 1-core |
| RAM | ~20MB |
| Training | Historical CPU/RAM/disk data + time features |
| What it learns | CPU/RAM growth patterns, peak detection, saturation prediction |
| Ceiling? | **YES** — CatBoost is SOTA for tabular/time-series regression. |

### 5. Load Balancer Optimizer — Contextual Bandit (VowpalWabbit)
| Dimension | Value |
|-----------|-------|
| Framework | VowpalWabbit (C++, <1MB) |
| Model Size | ~500KB |
| Inference | <0.01ms (shared library, no Python overhead) |
| RAM | ~10MB |
| Training | Real-time request latency feedback |
| What it learns | Which backend to route to based on current load context |
| Ceiling? | **YES** — Contextual Bandit is the practical ceiling for online learning with per-request decisions. |

## Resource Budget (Total for ALL services)

```
CPU:  ~0.3 cores average (burst to 1 core during inference)
RAM:  ~200MB total (50+20+30+20+10 + Python overhead ~70MB)
Disk: ~50MB for ONNX models + Python venv (~200MB)
```

All runs comfortably on **1-core, 512MB RAM** VPS.

## Resource optimization techniques:
1. **ONNX Runtime** — C++ inference, no Python GIL bottleneck
2. **Int8 quantization** — 4x smaller, 2-3x faster, <1% accuracy loss
3. **Lazy loading** — models loaded on first request, not at startup
4. **Shared threads** — single thread pool for all models
5. **Batch coalescing** — merge concurrent requests into single batch

## Implementation Order

### Phase 1/3: Tools + Training Pipeline
1. Set up Python venv with PyTorch, ONNX, FastAPI
2. Create synthetic data generator for traffic, attacks, resource usage
3. Train Anomaly Detector (simplest, highest value)
4. Create Go `mlbridge` package with REST client

### Phase 2/3: Deploy Models
5. Deploy Anomaly Detection service → wire into DDoS engine
6. Train + deploy Traffic Predictor → wire into autoscaler
7. Train + deploy WAF ML → wire into WAF engine (complement to regex)

### Phase 3/3: Advanced Models
8. Train + deploy CatBoost Resource Predictor → wire into graceful degradation
9. Build Load Balancer Contextual Bandit → wire into lb package
10. End-to-end validation + benchmarking

## Implementation Status — 2026-07-18

### Phase 1/3 Complete ✅
- [x] Python FastAPI ML Engine service (ml-engine/serve/service.py) — port 9010
- [x] 5 inference endpoints: /predict/traffic, /predict/anomaly, /predict/waf, /predict/resource, /predict/bandit
- [x] 5 trained ONNX models (ml-engine/models/) — all load in ONNX Runtime CPUExecutionProvider
- [x] Contextual Bandit (ml-engine/serve/bandit.py) — epsilon-greedy with online learning
- [x] Training scripts for all models (ml-engine/train/)
- [x] Go mlbridge client committed and wired in server main.go
- [x] DDoS engine has ML integration hooks (RecordTrafficVolumeML)
- [x] All 11 endpoint tests pass (edge cases: wrong context size, short lookback → proper 400)

### Phase 2/3 In Progress
- [x] Wire anomaly detection into DDoS engine — SetMLClient wired, RecordTrafficVolume feeds EWMA detector per-request, background goroutine feeds RecordTrafficVolumeML with system metrics every 30s
- [x] Wire TFT predictions into autoscaler — SetMLClient wired in main.go
- [ ] Deploy WAF ML alongside regex WAF (deferred to later phase)

### Phase 3/3 Not Started
- [x] CatBoost resource predictor → graceful degradation — PredictResource in graceful/manager.go with linear fallback
- [x] Contextual Bandit → load balancer integration — BestBackendWithBandit in lb/ml_lb.go
- [ ] End-to-end validation with live traffic (deferred)

## Verification
- **Before vs After**: Compare RMSE/MAPE of Holt-Winters vs TFT on same data
- **Speed test**: <5ms per prediction on 1-core CPU
- **Memory test**: <50MB per model service
- **Attack test**: Known attack patterns → detected by ML, not just regex
