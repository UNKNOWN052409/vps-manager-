"""WAF ML Service — Classifies HTTP requests as benign, malicious, or suspicious.

Usage: uvicorn service:app --host 127.0.0.1 --port 9012
"""

import json
import time
from pathlib import Path
from typing import List

import numpy as np
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "waf.onnx"
PIPELINE_PATH = MODEL_DIR / "pipeline.pkl"

app = FastAPI(title="WAF ML Service", version="1.0.0")

# Lazy-loaded model
_model = None  # sklearn pipeline or None if ONNX used


def _load_model():
    global _model
    if _model is not None:
        return _model
    if MODEL_PATH.exists():
        try:
            import onnxruntime as ort
            _model = ort.InferenceSession(str(MODEL_PATH), providers=["CPUExecutionProvider"])
            return _model
        except Exception:
            pass
    if PIPELINE_PATH.exists():
        import pickle
        with open(PIPELINE_PATH, "rb") as f:
            _model = pickle.load(f)
        return _model
    raise RuntimeError("No WAF model found. Run python model.py first.")


class WAFRequest(BaseModel):
    features: List[float]


class WAFResponse(BaseModel):
    prediction: int       # 0=benign, 1=malicious, 2=suspicious
    confidence: float     # 0.0-1.0
    label: str            # "benign", "malicious", "suspicious"
    inference_ms: float


@app.get("/health")
async def health():
    return {"status": "ok", "model_loaded": MODEL_PATH.exists() or PIPELINE_PATH.exists()}


@app.post("/predict", response_model=WAFResponse)
async def predict(req: WAFRequest):
    if len(req.features) != 16:
        raise HTTPException(status_code=400, detail="Expected 16 features")
    
    model = _load_model()
    t0 = time.perf_counter()
    x = np.array([req.features], dtype=np.float32)

    if hasattr(model, "predict"):
        pred = int(model.predict(x)[0])
        probs = model.predict_proba(x)[0]
        conf = float(max(probs))
    else:
        out = model.run(None, {"input": x})
        pred = int(out[0][0])
        probs = out[1][0] if len(out) > 1 else [0.0] * 3
        conf = float(max(probs))

    labels = {0: "benign", 1: "malicious", 2: "suspicious"}
    ms = round((time.perf_counter() - t0) * 1000, 3)
    return WAFResponse(prediction=pred, confidence=round(conf, 4), label=labels.get(pred, "unknown"), inference_ms=ms)


@app.post("/predict/batch", response_model=List[WAFResponse])
async def predict_batch(batch: List[WAFRequest]):
    if not batch:
        return []
    model = _load_model()
    t0 = time.perf_counter()
    x = np.array([r.features for r in batch], dtype=np.float32)
    
    if hasattr(model, "predict"):
        preds = model.predict(x)
        probs = model.predict_proba(x)
    else:
        out = model.run(None, {"input": x})
        preds = out[0]
        probs = out[1] if len(out) > 1 else np.zeros((len(x), 3))
    
    labels = {0: "benign", 1: "malicious", 2: "suspicious"}
    ms = round((time.perf_counter() - t0) * 1000 / len(batch), 3)
    results = []
    for i in range(len(batch)):
        conf = float(max(probs[i]))
        results.append(WAFResponse(prediction=int(preds[i]), confidence=round(conf, 4), label=labels.get(int(preds[i]), "unknown"), inference_ms=ms))
    return results
