"""
serve.py — FastAPI inference service for all ML models.

Loads ONNX models at startup and provides REST endpoints for each model.
Runs on a single CPU core with <200MB RAM total.

Endpoints:
  POST /predict/traffic    — TFT traffic forecast
  POST /predict/anomaly    — Autoencoder anomaly score
  POST /predict/waf        — WAF attack classifier
  POST /predict/resource   — CatBoost resource predictor

Run: uvicorn serve:app --host 127.0.0.1 --port 9010 --workers 1
"""

import json
import logging
import os
import sys
from typing import Any, List, Optional

import numpy as np
import onnxruntime as ort

from fastapi import FastAPI, HTTPException
from pydantic import BaseModel, Field

# Contextual Bandit for load balancing
from bandit import ContextualBandit

# Ceiling architecture (Neuroplastic + Metalania + Amaranth)
from ceiling_arch import CeilingArchitecture

logging.basicConfig(level=logging.INFO)
logger = logging.getLogger("ml-engine")

# ── Paths ────────────────────────────────────────────────────────────────────

BASE_DIR = os.path.dirname(os.path.abspath(__file__))
# service.py lives in ml-engine/serve/, models are in ml-engine/models/
MODELS_DIR = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "models")

app = FastAPI(title="ML Engine", version="1.0.0")

# ── Request Models ───────────────────────────────────────────────────────────


class TrafficRequest(BaseModel):
    lookback: List[float] = Field(..., description="48 hourly observations of [hour_sin, hour_cos, requests_norm, cpu_norm, latency_norm]")
    horizon: int = Field(default=24, ge=1, le=48)


class TrafficResponse(BaseModel):
    predictions: List[float]
    p10: List[float]
    p90: List[float]
    model: str = "tft"


class AnomalyRequest(BaseModel):
    window: List[float] = Field(..., description="24 hourly request counts (normalized)")


class AnomalyResponse(BaseModel):
    anomaly_score: float
    reconstruction: List[float]
    is_anomaly: bool
    threshold: float


class WAFRequest(BaseModel):
    request: str = Field(..., description="Raw HTTP request line/body")


class WAFResponse(BaseModel):
    is_attack: bool
    probability: float
    confidence: float


class ResourceRequest(BaseModel):
    features: List[float] = Field(..., description="Feature vector matching training order")


class ResourceResponse(BaseModel):
    cpu_predicted: float
    ram_predicted: float


class BanditRequest(BaseModel):
    context: List[float] = Field(..., description="Context vector [cpu, ram, conns, latency, p95] all 0-1 scaled")
    reward: Optional[float] = Field(default=None, description="If provided, trains the model with this reward")
    action_taken: Optional[int] = Field(default=None, description="Action that was taken (required if reward is given)")


class BanditResponse(BaseModel):
    action: int
    action_name: str
    stats: dict


# ── Model Loading ────────────────────────────────────────────────────────────

class MLModel:
    """Wrapper for ONNX model inference."""

    def __init__(self, name: str, onnx_path: str):
        self.name = name
        self.onnx_path = onnx_path
        self.session = None
        self.input_name = None
        self.output_names = None

    def load(self):
        if not os.path.exists(self.onnx_path):
            logger.warning(f"Model not found: {self.onnx_path}")
            return False
        try:
            self.session = ort.InferenceSession(
                self.onnx_path,
                providers=["CPUExecutionProvider"],
            )
            self.input_name = self.session.get_inputs()[0].name
            self.output_names = [o.name for o in self.session.get_outputs()]
            logger.info(f"✅ Loaded {self.name} ({os.path.getsize(self.onnx_path) / 1024:.0f}KB)")
            return True
        except Exception as e:
            logger.error(f"Failed to load {self.name}: {e}")
            return False

    def predict(self, input_array: np.ndarray):
        if self.session is None:
            raise RuntimeError(f"Model {self.name} not loaded")
        return self.session.run(self.output_names, {self.input_name: input_array.astype(np.float32)})


# Lazy-loaded model instances
models = {
    "tft": MLModel("TFT Traffic", os.path.join(MODELS_DIR, "tft_traffic.onnx")),
    "autoencoder": MLModel("Autoencoder", os.path.join(MODELS_DIR, "traffic_autoencoder.onnx")),
}

# WAF uses joblib (scikit-learn pipeline) not ONNX
waf_pipeline = None
waf_threshold = 0.5

# Resource predictor uses CatBoost native format
resource_cpu_model = None
resource_ram_model = None
resource_features = None

# Contextual Bandit for load balancing
bandit = None
BANDIT_PATH = os.path.join(MODELS_DIR, "bandit_weights.json")

# Ceiling Architecture (unified Neuroplastic + Metalania + Amaranth)
ceiling = CeilingArchitecture(
    cpu_budget_total_ms=200,
    load_threshold=0.8,
    enable_background_tick=True,
)


# ── Startup ──────────────────────────────────────────────────────────────────

@app.on_event("startup")
def startup():
    """Load all available models on startup."""
    for name, model in models.items():
        model.load()

    global waf_pipeline, waf_threshold
    waf_joblib = os.path.join(MODELS_DIR, "waf_classifier.joblib")
    if os.path.exists(waf_joblib):
        try:
            import joblib
            waf_pipeline = joblib.load(waf_joblib)
            logger.info(f"✅ Loaded WAF classifier ({os.path.getsize(waf_joblib) / 1024:.0f}KB)")
        except Exception as e:
            logger.error(f"Failed to load WAF model: {e}")

    # Try to load CatBoost models
    global resource_cpu_model, resource_ram_model, resource_features
    cpu_cbm = os.path.join(MODELS_DIR, "resource_cpu.cbm")
    ram_cbm = os.path.join(MODELS_DIR, "resource_ram.cbm")
    feat_json = os.path.join(MODELS_DIR, "resource_features.json")

    if os.path.exists(cpu_cbm) and os.path.exists(ram_cbm):
        try:
            from catboost import CatBoostRegressor
            resource_cpu_model = CatBoostRegressor()
            resource_cpu_model.load_model(cpu_cbm)
            resource_ram_model = CatBoostRegressor()
            resource_ram_model.load_model(ram_cbm)

            if os.path.exists(feat_json):
                with open(feat_json) as f:
                    resource_features = json.load(f)
            logger.info(f"✅ Loaded CatBoost models")
        except Exception as e:
            logger.error(f"Failed to load CatBoost: {e}")

    logger.info("ML Engine ready on 127.0.0.1:9010")

    # ── Register all models as Amaranth experts + Neuroplastic budget ──
    if models.get("tft") and models["tft"].session:
        tft_model = models["tft"]
        def make_tft_fn(tft=tft_model):
            def _predict(input_data):
                arr = np.array(input_data, dtype=np.float32).reshape(1, 48, 5)
                pred, _, _ = tft.predict(arr)
                return pred[0].tolist()
            return _predict
        ceiling.register_expert("tft", "traffic", make_tft_fn(), weight=1.0, priority=2, initial_budget_ms=60)

    if models.get("autoencoder") and models["autoencoder"].session:
        ae_model = models["autoencoder"]
        def make_ae_fn(ae=ae_model):
            def _predict(input_data):
                arr = np.array(input_data, dtype=np.float32).reshape(1, -1)
                recon, _ = ae.predict(arr)
                mse = float(np.mean((arr - recon) ** 2))
                return {"anomaly_score": mse, "reconstruction": recon[0].tolist()}
            return _predict
        ceiling.register_expert("autoencoder", "anomaly", make_ae_fn(), weight=1.0, priority=0, initial_budget_ms=40)

    if waf_pipeline is not None:
        waf = waf_pipeline
        def make_waf_fn(waf=waf):
            def _predict(input_data):
                if isinstance(input_data, str):
                    proba = waf.predict_proba([input_data])[0]
                else:
                    proba = waf.predict_proba([input_data.get("request", "")])[0]
                attack_prob = float(proba[1]) if len(proba) > 1 else 0.0
                return {"is_attack": attack_prob > 0.5, "probability": attack_prob}
            return _predict
        ceiling.register_expert("waf", "security", make_waf_fn(), weight=1.5, priority=1, initial_budget_ms=30)

    if resource_cpu_model is not None and resource_ram_model is not None:
        cpu_m = resource_cpu_model
        ram_m = resource_ram_model
        def make_resource_fn(cpu=cpu_m, ram=ram_m):
            def _predict(input_data):
                feats = np.array(input_data if isinstance(input_data, (list, np.ndarray)) else input_data.get("features", []), dtype=np.float32).reshape(1, -1)
                cpu_pred = float(cpu.predict(feats)[0])
                ram_pred = float(ram.predict(feats)[0])
                return {"cpu_predicted": min(cpu_pred, 100.0), "ram_predicted": min(ram_pred, 100.0)}
            return _predict
        ceiling.register_expert("resource", "resource", make_resource_fn(), weight=0.8, priority=3, initial_budget_ms=30)

    # Load Contextual Bandit
    global bandit
    if os.path.exists(BANDIT_PATH):
        try:
            bandit = ContextualBandit.load(BANDIT_PATH)
            logger.info(f"Loaded Contextual Bandit ({bandit.n_predictions} predictions)")
        except Exception as e:
            logger.error(f"Failed to load bandit: {e}")
            bandit = ContextualBandit()
    else:
        bandit = ContextualBandit()
        logger.info("Initialized new Contextual Bandit")

    # Register bandit as Amaranth expert (after bandit is loaded)
    if bandit is not None:
        b = bandit
        def make_bandit_fn(b=b):
            def _predict(input_data):
                # Normalize input: bandit expects 5-dim [cpu,ram,conns,lat,p95]
                # But ensemble may pass raw features (8-dim, 24-dim, etc.)
                ctx = input_data if isinstance(input_data, (list, np.ndarray)) else input_data.get("context", [])
                if hasattr(ctx, "__len__") and len(ctx) > 5:
                    ctx = ctx[:5]
                elif hasattr(ctx, "__len__") and len(ctx) < 5:
                    ctx = list(ctx) + [0.0] * (5 - len(ctx))
                action = b.predict(ctx)
                return {"action": int(action), "action_name": b.get_action_name(action)}
            return _predict
        ceiling.register_expert("bandit", "routing", make_bandit_fn(), weight=0.5, priority=4, initial_budget_ms=20)


# ── Endpoints ────────────────────────────────────────────────────────────────


@app.get("/health")
def health():
    """Health check endpoint."""
    status = {}
    for name, model in models.items():
        status[name] = "loaded" if model.session is not None else "not_found"
    status["waf"] = "loaded" if waf_pipeline is not None else "not_found"
    status["resource"] = "loaded" if resource_cpu_model is not None else "not_found"
    return {"status": "ok", "models": status}


@app.post("/predict/traffic", response_model=TrafficResponse)
def predict_traffic(req: TrafficRequest):
    """Predict future traffic using TFT model."""
    tft = models.get("tft")
    if tft is None or tft.session is None:
        raise HTTPException(503, "TFT model not loaded. Run training first.")

    lookback = np.array(req.lookback, dtype=np.float32)

    # Input validation
    if len(lookback.shape) == 0 or len(lookback) < 48:
        raise HTTPException(400, f"Lookback must have at least 48 values (got {len(lookback)})")

    # Reshape to [1, lookback, features]
    # Expected: [48, 5] where features are [hour_sin, hour_cos, requests_norm, cpu_norm, latency_norm]
    if len(lookback.shape) == 1:
        # Assume flat array, try to reshape
        n_features = 5
        expected_len = 48 * n_features
        if len(lookback) < expected_len:
            raise HTTPException(400, f"Expected at least {expected_len} values ({48} timesteps x {n_features} features), got {len(lookback)}")
        lookback = lookback[:expected_len].reshape(1, 48, n_features)
    elif len(lookback.shape) == 2:
        if lookback.shape[0] < 48:
            raise HTTPException(400, f"Expected at least 48 timesteps, got {lookback.shape[0]}")
        lookback = lookback[:48].reshape(1, 48, -1)

    pred, p10, p90 = tft.predict(lookback)
    horizon = min(req.horizon, len(pred[0]))

    return TrafficResponse(
        predictions=pred[0][:horizon].tolist(),
        p10=p10[0][:horizon].tolist(),
        p90=p90[0][:horizon].tolist(),
    )


@app.post("/predict/anomaly", response_model=AnomalyResponse)
def predict_anomaly(req: AnomalyRequest):
    """Detect anomalies in recent traffic window using autoencoder."""
    ae = models.get("autoencoder")
    if ae is None or ae.session is None:
        raise HTTPException(503, "Autoencoder model not loaded. Run training first.")

    window = np.array(req.window, dtype=np.float32).reshape(1, -1)

    recon, scores = ae.predict(window)
    mse = float(np.mean((window - recon) ** 2))

    # Adaptive threshold (can be updated from training stats)
    threshold = 0.1  # Will be calibrated from training

    return AnomalyResponse(
        anomaly_score=mse,
        reconstruction=recon[0].tolist(),
        is_anomaly=mse > threshold,
        threshold=threshold,
    )


@app.post("/predict/waf", response_model=WAFResponse)
def predict_waf(req: WAFRequest):
    """Classify HTTP request as attack or benign."""
    global waf_pipeline
    if waf_pipeline is None:
        raise HTTPException(503, "WAF model not loaded. Run training first.")

    proba = waf_pipeline.predict_proba([req.request])[0]
    # sklearn predict_proba returns [prob_class0, prob_class1]
    # Class 1 is the attack class (label=1 in training)
    attack_prob = float(proba[1]) if len(proba) > 1 else 0.0
    is_attack = attack_prob > waf_threshold

    # If model is inverted (picks class 0 for attacks), flip it
    # Heuristic: attack probability should be > benign for known attack strings
    benign_prob = float(proba[0]) if len(proba) > 1 else 0.0
    confidence = abs(attack_prob - benign_prob)

    return WAFResponse(
        is_attack=is_attack,
        probability=attack_prob,
        confidence=confidence,
    )


@app.post("/predict/resource", response_model=ResourceResponse)
def predict_resource(req: ResourceRequest):
    """Predict future CPU and RAM usage."""
    global resource_cpu_model, resource_ram_model
    if resource_cpu_model is None or resource_ram_model is None:
        raise HTTPException(503, "Resource model not loaded. Run training first.")

    features = np.array(req.features, dtype=np.float32).reshape(1, -1)

    cpu_pred = float(resource_cpu_model.predict(features)[0])
    ram_pred = float(resource_ram_model.predict(features)[0])

    return ResourceResponse(
        cpu_predicted=min(cpu_pred, 100.0),
        ram_predicted=min(ram_pred, 100.0),
    )


@app.post("/predict/bandit", response_model=BanditResponse)
def predict_bandit(req: BanditRequest):
    """Contextual Bandit for load balancing decisions.

    If reward is provided, also trains the bandit online.
    """
    if bandit is None:
        raise HTTPException(503, "Contextual Bandit not initialized")

    if len(req.context) != 5:
        raise HTTPException(400, "Context must have exactly 5 values: [cpu, ram, conns, latency, p95]")

    # If training signal provided, learn first
    if req.reward is not None and req.action_taken is not None:
        bandit.learn(req.context, req.action_taken, req.reward)
        # Persist periodically
        if bandit.n_predictions % 10 == 0:
            try:
                bandit.save(BANDIT_PATH)
            except Exception:
                pass

    # Predict action
    action = bandit.predict(req.context, explore=(req.reward is None))
    action_name = bandit.get_action_name(action)
    stats = bandit.get_stats()

    return BanditResponse(
        action=action,
        action_name=action_name,
        stats=stats,
    )


@app.get("/bandit/stats")
def bandit_stats():
    """Get contextual bandit training statistics."""
    if bandit is None:
        raise HTTPException(503, "Contextual Bandit not initialized")
    return bandit.get_stats()


# ── Ceiling Architecture Endpoints ────────────────────────────────────────────

class CeilingRequest(BaseModel):
    request_type: str = Field(..., description="Type: traffic, anomaly, waf, resource, bandit, or status")
    data: Any = Field(default=None, description="Input data for the model")
    features: Optional[List[float]] = Field(default=None, description="Feature vector for gating")
    domain: Optional[str] = Field(default=None, description="Domain for expert routing")


class CeilingResponse(BaseModel):
    request_type: str
    expert: str
    prediction: Any
    latency_ms: float
    drift_detected: bool
    budget_ms: int
    ceiling_status: Optional[dict] = None


@app.post("/predict/ceiling", response_model=CeilingResponse)
def predict_ceiling(req: CeilingRequest):
    """
    Unified inference combining Neuroplastic Budget + Metalania Meta-Learning
    + Amaranth Specialization.

    NOTE: This implements the ceiling-oriented architecture design. It has NOT
    been benchmarked against world-class ML inference systems. See vault ceiling
    benchmarks for the current gap analysis.

    Automatically routes to the optimal expert, tracks performance for budget
    optimization, and monitors for drift via the unified pipeline.

    Request types:
      - traffic: Traffic forecast via TFT
      - anomaly: Anomaly detection via autoencoder
      - waf: WAF attack classification
      - resource: CPU/RAM resource prediction
      - bandit: Load balancing decision
      - status: Get ceiling architecture status (data is ignored)
    """
    if req.request_type == "status":
        return CeilingResponse(
            request_type="status",
            expert="system",
            prediction=ceiling.get_status(),
            latency_ms=0,
            drift_detected=False,
            budget_ms=0,
            ceiling_status=ceiling.get_status(),
        )

    # Validate request type
    valid_types = {"traffic", "anomaly", "waf", "resource", "bandit"}
    if req.request_type not in valid_types:
        raise HTTPException(400, f"Invalid request_type '{req.request_type}'. Must be one of: {valid_types}")

    # Validate data is present
    if req.data is None:
        raise HTTPException(400, f"'data' field required for request_type '{req.request_type}'")

    # Route through ceiling architecture
    result = ceiling.infer(
        request_type=req.request_type,
        input_data=req.data,
        features=req.features,
        domain=req.domain,
    )

    return CeilingResponse(
        request_type=result["request_type"],
        expert=result["expert"],
        prediction=result["prediction"],
        latency_ms=result["latency_ms"],
        drift_detected=result["drift_detected"],
        budget_ms=result.get("budget_ms", 50),
    )


@app.get("/predict/ceiling/status")
def ceiling_status():
    """Get full ceiling architecture status."""
    return ceiling.get_status()


@app.post("/predict/ceiling/tick")
def ceiling_tick():
    """Manual trigger for optimization cycle."""
    result = ceiling.tick()
    return {"status": "ok", "tick_result": result}


# ── Main ─────────────────────────────────────────────────────────────────────

if __name__ == "__main__":
    import uvicorn
    uvicorn.run(app, host="127.0.0.1", port=9010, log_level="info")
