"""Anomaly Detection Service — FastAPI + ONNX Runtime.

Serves anomaly scores for HTTP request feature vectors.
Usage: uvicorn service:app --host 127.0.0.1 --port 9011
"""

import json
import time
from pathlib import Path
from typing import List

import numpy as np
import onnxruntime as ort
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel

app = FastAPI(title="Anomaly Detection Service", version="1.0.0")

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "autoencoder.onnx"

_session: ort.InferenceSession | None = None
_metadata: dict = {}

def get_session() -> ort.InferenceSession:
    global _session
    if _session is None:
        if not MODEL_PATH.exists():
            raise RuntimeError("Model not found. Run python model.py first.")
        _session = ort.InferenceSession(str(MODEL_PATH), providers=["CPUExecutionProvider"])
    return _session

class FeatureVector(BaseModel):
    features: List[float]
    def validate_dim(self):
        if len(self.features) != 16:
            raise HTTPException(status_code=400, detail=f"Expected 16 features, got {len(self.features)}")

class BatchFeatureVectors(BaseModel):
    samples: List[FeatureVector]

class AnomalyResult(BaseModel):
    anomaly_score: float
    is_anomaly: bool
    threshold: float = 0.05
    inference_ms: float

class BatchAnomalyResult(BaseModel):
    results: List[AnomalyResult]
    inference_ms: float

@app.on_event("startup")
async def startup():
    get_session()

@app.get("/health")
async def health():
    return {"status": "ok", "model_loaded": MODEL_PATH.exists()}

@app.post("/predict", response_model=AnomalyResult)
async def predict(sample: FeatureVector):
    sample.validate_dim()
    sess = get_session()
    threshold = _get_threshold()
    t0 = time.perf_counter()
    x = np.array([sample.features], dtype=np.float32)
    outputs = sess.run(["reconstructed", "anomaly_score"], {"input": x})
    score = float(outputs[1][0])
    ms = round((time.perf_counter() - t0) * 1000, 3)
    return AnomalyResult(anomaly_score=score, is_anomaly=score > threshold, threshold=threshold, inference_ms=ms)

@app.post("/predict/batch", response_model=BatchAnomalyResult)
async def predict_batch(batch: BatchFeatureVectors):
    sess = get_session()
    threshold = _get_threshold()
    t0 = time.perf_counter()
    x = np.array([s.features for s in batch.samples], dtype=np.float32)
    outputs = sess.run(["reconstructed", "anomaly_score"], {"input": x})
    elapsed = (time.perf_counter() - t0) * 1000
    results = [AnomalyResult(anomaly_score=float(s), is_anomaly=bool(s > threshold), threshold=threshold, inference_ms=round(elapsed / len(outputs[1]), 3)) for s in outputs[1]]
    return BatchAnomalyResult(results=results, inference_ms=round(elapsed, 3))

def _get_threshold() -> float:
    global _metadata
    if not _metadata:
        meta = MODEL_DIR / "metadata.json"
        if meta.exists():
            _metadata = json.loads(meta.read_text())
    return _metadata.get("anomaly_threshold", 0.05)