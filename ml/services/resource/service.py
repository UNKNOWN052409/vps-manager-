"""Resource Prediction Service — Forecasts CPU, RAM, disk usage.

Usage: uvicorn service:app --host 127.0.0.1 --port 9013
"""

import time
from pathlib import Path
from typing import List

import numpy as np
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "resource.onnx"
PIPELINE_PATH = MODEL_DIR / "pipeline.pkl"

app = FastAPI(title="Resource Prediction Service", version="1.0.0")
_model = None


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
    raise RuntimeError("No model found. Run python model.py first.")


class ResourceRequest(BaseModel):
    features: List[float]


class ResourceResponse(BaseModel):
    predicted_cpu: float     # 0-100
    predicted_ram: float     # 0-100
    predicted_disk: float    # 0-100
    inference_ms: float


@app.get("/health")
async def health():
    return {"status": "ok", "model_loaded": MODEL_PATH.exists() or PIPELINE_PATH.exists()}


@app.post("/predict", response_model=ResourceResponse)
async def predict(req: ResourceRequest):
    if len(req.features) != 16:
        raise HTTPException(status_code=400, detail="Expected 16 features")
    model = _load_model()
    t0 = time.perf_counter()
    x = np.array([req.features], dtype=np.float32)
    
    if hasattr(model, "predict"):
        preds = model.predict(x)[0]
    else:
        preds = model.run(None, {"input": x})[0][0]
    
    ms = round((time.perf_counter() - t0) * 1000, 3)
    return ResourceResponse(predicted_cpu=round(float(preds[0]), 1), predicted_ram=round(float(preds[1]), 1), predicted_disk=round(float(preds[2]), 1), inference_ms=ms)


@app.post("/predict/batch", response_model=List[ResourceResponse])
async def predict_batch(batch: List[ResourceRequest]):
    if not batch:
        return []
    model = _load_model()
    t0 = time.perf_counter()
    x = np.array([r.features for r in batch], dtype=np.float32)
    
    if hasattr(model, "predict"):
        preds = model.predict(x)
    else:
        preds = model.run(None, {"input": x})[0]
    
    ms = round((time.perf_counter() - t0) * 1000 / len(batch), 3)
    return [ResourceResponse(predicted_cpu=round(float(p[0]), 1), predicted_ram=round(float(p[1]), 1), predicted_disk=round(float(p[2]), 1), inference_ms=ms) for p in preds]
