"""Traffic Prediction Service — TFT-style forecasting with ONNX.

Predicts future request rates from historical time series.
Model: Feed-forward network trained on synthetic request patterns.
Usage: uvicorn service:app --host 127.0.0.1 --port 9010
"""

import json
import math
import time
from pathlib import Path
from typing import List, Optional

import numpy as np
import onnxruntime as ort
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel

app = FastAPI(title="Traffic Prediction Service", version="1.0.0")
MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "tft.onnx"

_session: ort.InferenceSession | None = None

def get_session() -> ort.InferenceSession:
    global _session
    if _session is None:
        if not MODEL_PATH.exists():
            raise RuntimeError("Model not found. Run python model.py first.")
        _session = ort.InferenceSession(str(MODEL_PATH), providers=["CPUExecutionProvider"])
    return _session

class PredictRequest(BaseModel):
    history: List[float]
    horizon: int = 1

class PredictResponse(BaseModel):
    predicted_rate: float
    lower_bound: float
    upper_bound: float
    confidence: float
    inference_ms: float

@app.get("/health")
async def health():
    return {"status": "ok", "model_loaded": MODEL_PATH.exists()}

@app.post("/predict", response_model=PredictResponse)
async def predict(req: PredictRequest):
    if len(req.history) < 4:
        raise HTTPException(status_code=400, detail="Need at least 4 history points")
    if req.horizon < 1 or req.horizon > 24:
        raise HTTPException(status_code=400, detail="Horizon must be 1-24")
    sess = get_session()
    t0 = time.perf_counter()
    x = np.array([req.history], dtype=np.float32)
    out = sess.run(["prediction", "lower", "upper"], {"input": x})
    rate = float(out[0][0][req.horizon - 1])
    lb = float(out[1][0][req.horizon - 1])
    ub = float(out[2][0][req.horizon - 1])
    conf = max(0.0, min(0.99, 1.0 - (ub - lb) / max(rate, 1)))
    ms = round((time.perf_counter() - t0) * 1000, 3)
    return PredictResponse(predicted_rate=max(0, rate), lower_bound=max(0, lb), upper_bound=max(0, ub), confidence=round(conf, 4), inference_ms=ms)

@app.post("/predict/batch", response_model=List[PredictResponse])
async def predict_batch(batch: List[PredictRequest]):
    if not batch:
        return []
    sess = get_session()
    t0 = time.perf_counter()
    x = np.array([r.history for r in batch], dtype=np.float32)
    out = sess.run(["prediction", "lower", "upper"], {"input": x})
    ms = round((time.perf_counter() - t0) * 1000 / len(batch), 3)
    results = []
    for i, _ in enumerate(batch):
        rate = float(out[0][i][0])
        lb = float(out[1][i][0])
        ub = float(out[2][i][0])
        conf = max(0.0, min(0.99, 1.0 - (ub - lb) / max(rate, 1)))
        results.append(PredictResponse(predicted_rate=max(0, rate), lower_bound=max(0, lb), upper_bound=max(0, ub), confidence=round(conf, 4), inference_ms=ms))
    return results