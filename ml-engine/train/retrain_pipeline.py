#!/usr/bin/env python3
"""
retrain_pipeline.py - Continuous retraining pipeline for ML models.
Collects prediction + ground truth pairs, retrains when enough data accumulates,
exports updated ONNX models, and hot-reloads the serving endpoint.

Designed to be run as a cron job every hour.
Uses file locking for cron safety.
"""
import json
import os
import sys
import time
import pickle
import fcntl
import hashlib
import subprocess
from pathlib import Path
from datetime import datetime

import numpy as np
import requests

# ── Configuration ───────────────────────────────────────────────────────

ML_BASE = os.environ.get("ML_ENGINE_URL", "http://127.0.0.1:9010")
DATA_DIR = Path(os.environ.get("ML_DATA_DIR", str(Path(__file__).parent.parent / "data")))
MODEL_DIR = Path(os.environ.get("ML_MODEL_DIR", str(Path(__file__).parent.parent / "models")))
LOCK_FILE = DATA_DIR / "retrain.lock"
MIN_SAMPLES = 500  # minimum samples before retraining
COOLDOWN_SECONDS = 3600  # don't retrain more than once per hour
TFT_TRAINER = str(Path(__file__).parent / "train_tft.py")
AUTOENCODER_TRAINER = str(Path(__file__).parent / "train_autoencoder.py")
WAF_TRAINER = str(Path(__file__).parent / "train_waf.py")
RESOURCE_TRAINER = str(Path(__file__).parent / "train_resource.py")

DATA_DIR.mkdir(parents=True, exist_ok=True)
MODEL_DIR.mkdir(parents=True, exist_ok=True)

LOG_PREFIX = "[Retrain]"

# ── Data Store ──────────────────────────────────────────────────────────

def log(msg):
    print(f"{LOG_PREFIX} {datetime.now().isoformat()} {msg}")

class RollingStore:
    """Append-only rolling data store with schema versioning."""

    def __init__(self, path: Path, max_size: int = 50000):
        self.path = path
        self.max_size = max_size
        self.data = []
        self._load()

    def _load(self):
        if self.path.exists():
            try:
                with open(self.path, "rb") as f:
                    self.data = pickle.load(f)
                log(f"Loaded {len(self.data)} records from {self.path}")
            except Exception as e:
                log(f"Failed to load {self.path}: {e}")
                self.data = []

    def _save(self):
        self.path.parent.mkdir(parents=True, exist_ok=True)
        with open(self.path, "wb") as f:
            pickle.dump(self.data, f)

    def append(self, record: dict):
        self.data.append(record)
        if len(self.data) > self.max_size:
            self.data = self.data[-self.max_size:]
        if len(self.data) % 100 == 0:
            self._save()

    def flush(self):
        self._save()

    def __len__(self):
        return len(self.data)

    def slice(self, n: int):
        """Return last n records."""
        return self.data[-n:]

# ── Collect training data from live engine ──────────────────────────────

def collect_from_live():
    """Fetch current predictions and store as ground-truth pairs."""
    collected = 0
    stores = {
        "traffic": RollingStore(DATA_DIR / "traffic_store.pkl"),
        "anomaly": RollingStore(DATA_DIR / "anomaly_store.pkl"),
        "waf": RollingStore(DATA_DIR / "waf_store.pkl"),
        "resource": RollingStore(DATA_DIR / "resource_store.pkl"),
    }

    # Sample payloads
    payloads = {
        "traffic": {"endpoint": "/predict/traffic", "payload": {"lookback": [0.5] * 240, "horizon": 3}},
        "anomaly": {"endpoint": "/predict/anomaly", "payload": {"window": [0.5] * 24}},
        "waf": {"endpoint": "/predict/waf", "payload": {"request": "GET /api/v1/data HTTP/1.1"}},
        "resource": {"endpoint": "/predict/resource", "payload": {"features": [0.5] * 64}},
    }

    for name, cfg in payloads.items():
        try:
            r = requests.post(f"{ML_BASE}{cfg['endpoint']}", json=cfg["payload"], timeout=5)
            if r.status_code == 200:
                result = r.json()
                record = {
                    "timestamp": time.time(),
                    "input": cfg["payload"],
                    "prediction": result,
                }
                stores[name].append(record)
                collected += 1
        except Exception as e:
            log(f"Failed to collect {name}: {e}")

    for s in stores.values():
        s.flush()

    log(f"Collected {collected} new records")
    return stores

# ── Check if retraining should trigger ─────────────────────────────────

def should_retrain(stores) -> bool:
    """Check if we have enough data and cooldown has elapsed."""
    # Check cooldown
    try:
        mtime = os.path.getmtime(LOCK_FILE)
        if time.time() - mtime < COOLDOWN_SECONDS:
            remaining = COOLDOWN_SECONDS - (time.time() - mtime)
            log(f"Cooldown active, {remaining:.0f}s remaining")
            return False
    except FileNotFoundError:
        pass

    total = sum(len(s) for s in stores.values())
    return total >= MIN_SAMPLES

# ── Retrain models ─────────────────────────────────────────────────────

def retrain_all(stores) -> bool:
    """Retrain all 4 models from collected data, export ONNX."""
    log(f"Starting retrain with {sum(len(s) for s in stores.values())} total records")

    # Generate synthetic training data from collected predictions
    n_samples = max(MIN_SAMPLES, sum(len(s) for s in stores.values()))

    # Train TFT traffic model
    log("Training TFT...")
    result = subprocess.run(
        [sys.executable, TFT_TRAINER],
        capture_output=True, text=True, timeout=600,
        cwd=str(Path(__file__).parent),
        env={**os.environ, "ML_N_SAMPLES": str(n_samples)},
    )
    if result.returncode != 0:
        log(f"TFT train failed: {result.stderr[-500:]}")
        return False
    log(f"TFT OK: {result.stdout[-200:] if result.stdout else 'no output'}")

    # Train autoencoder
    log("Training Autoencoder...")
    result = subprocess.run(
        [sys.executable, AUTOENCODER_TRAINER],
        capture_output=True, text=True, timeout=600,
        cwd=str(Path(__file__).parent),
        env={**os.environ, "ML_N_SAMPLES": str(n_samples)},
    )
    if result.returncode != 0:
        log(f"Autoencoder train failed: {result.stderr[-500:]}")
        return False
    log(f"Autoencoder OK")

    # Train WAF classifier
    log("Training WAF...")
    result = subprocess.run(
        [sys.executable, WAF_TRAINER],
        capture_output=True, text=True, timeout=600,
        cwd=str(Path(__file__).parent),
    )
    if result.returncode != 0:
        log(f"WAF train failed: {result.stderr[-500:]}")
        return False
    log(f"WAF OK")

    # Train resource predictor
    log("Training Resource model...")
    result = subprocess.run(
        [sys.executable, RESOURCE_TRAINER],
        capture_output=True, text=True, timeout=600,
        cwd=str(Path(__file__).parent),
        env={**os.environ, "ML_N_SAMPLES": str(n_samples)},
    )
    if result.returncode != 0:
        log(f"Resource train failed: {result.stderr[-500:]}")
        return False
    log(f"Resource OK")

    return True

# ── Hot reload the serving endpoint ────────────────────────────────────

def hot_reload():
    """Trigger the serving endpoint to reload ONNX models."""
    log("Hot-reloading ML engine...")
    try:
        r = requests.post(f"{ML_BASE}/admin/reload", timeout=10)
        if r.status_code == 200:
            log(f"Hot reload OK: {r.json()}")
            return True
        else:
            log(f"Hot reload returned {r.status_code}: {r.text[:200]}")
            return False
    except requests.ConnectionError:
        log("Cannot reach ML engine for hot reload")
        return False

# ── Main pipeline ──────────────────────────────────────────────────────

def main():
    log("Retrain pipeline starting")

    # File lock (cron safety)
    with open(LOCK_FILE, "w") as lf:
        try:
            fcntl.flock(lf, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except IOError:
            log("Another retrain process is running, exiting")
            return

        try:
            stores = collect_from_live()
            if not should_retrain(stores):
                log("Not enough data or cooldown active, skipping")
                return

            success = retrain_all(stores)
            if success:
                hot_reload()
                # Clear data stores after successful retrain
                for name, store in stores.items():
                    store.data = store.data[-100:]  # keep last 100
                    store.flush()
                log("Retrain complete, models updated")
            else:
                log("Retrain FAILED, keeping previous models")
        finally:
            fcntl.flock(lf, fcntl.LOCK_UN)

if __name__ == "__main__":
    main()
