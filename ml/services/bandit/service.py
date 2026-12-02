"""Load Balancer Optimizer Service — Contextual Bandit routing decisions.

Usage: uvicorn service:app --host 127.0.0.1 --port 9014
"""

import pickle
import time
from pathlib import Path
from typing import List, Optional

import numpy as np
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "bandit.pkl"

app = FastAPI(title="Load Balancer Optimizer", version="1.0.0")
_bandit = None


def _load_bandit():
    global _bandit
    if _bandit is not None:
        return _bandit
    if MODEL_PATH.exists():
        with open(MODEL_PATH, "rb") as f:
            _bandit = pickle.load(f)
        return _bandit
    raise RuntimeError("No bandit model found. Run python model.py first.")


class BanditRequest(BaseModel):
    context: List[float]  # 16-dim feature vector


class BanditResponse(BaseModel):
    action: int           # backend ID to route to (0-9)
    inference_ms: float


class BanditFeedback(BaseModel):
    context: List[float]
    action: int
    reward: float


@app.get("/health")
async def health():
    return {"status": "ok", "model_loaded": MODEL_PATH.exists()}


@app.post("/select", response_model=BanditResponse)
async def select_action(req: BanditRequest):
    if len(req.context) != 16:
        raise HTTPException(status_code=400, detail="Expected 16 context features")
    bandit = _load_bandit()
    t0 = time.perf_counter()
    ctx = np.array(req.context, dtype=np.float32)
    action = bandit.select_action(ctx)
    ms = round((time.perf_counter() - t0) * 1000, 3)
    return BanditResponse(action=action, inference_ms=ms)


@app.post("/feedback")
async def provide_feedback(fb: BanditFeedback):
    if len(fb.context) != 16:
        raise HTTPException(status_code=400, detail="Expected 16 context features")
    bandit = _load_bandit()
    ctx = np.array(fb.context, dtype=np.float32)
    bandit.update(ctx, fb.action, fb.reward)
    return {"status": "updated", "action": fb.action, "reward": fb.reward}


@app.post("/select/batch", response_model=List[BanditResponse])
async def select_batch(batch: List[BanditRequest]):
    if not batch:
        return []
    bandit = _load_bandit()
    t0 = time.perf_counter()
    results = []
    for req in batch:
        ctx = np.array(req.context, dtype=np.float32)
        action = bandit.select_action(ctx)
        results.append(BanditResponse(action=action, inference_ms=0))
    elapsed = round((time.perf_counter() - t0) * 1000 / len(batch), 3)
    for r in results:
        r.inference_ms = elapsed
    return results
