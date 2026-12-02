"""Resource Predictor — Forecasts CPU, RAM, and disk usage trends.

CatBoost-style gradient boosting on engineered time-series features.
Exports to ONNX for low-latency serving (target <1ms per prediction).

Feature vector (16-dim):
0:  cpu_percent_avg      (0-100, normalized)
1:  cpu_percent_max      (0-100, normalized)
2:  ram_percent_avg      (0-100, normalized)
3:  ram_percent_max      (0-100, normalized)
4:  disk_percent_avg     (0-100, normalized)
5:  disk_io_read_mbps    (float, normalized)
6:  disk_io_write_mbps   (float, normalized)
7:  net_rx_mbps          (float, normalized)
8:  net_tx_mbps          (float, normalized)
9:  process_count        (int, normalized)
10: load_1m              (float, normalized)
11: load_5m              (float, normalized)
12: hour_of_day          (0-23, normalized)
13: day_of_week           (0-6, normalized)
14: days_since_provision (int, normalized)
15: growth_trend_slope   (float, normalized)

Output: predicted_cpu, predicted_ram, predicted_disk (each 0-100)
"""

import numpy as np
import pickle
from pathlib import Path
from sklearn.ensemble import GradientBoostingRegressor
from sklearn.multioutput import MultiOutputRegressor
from sklearn.pipeline import Pipeline
from sklearn.preprocessing import StandardScaler

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "resource.onnx"
PIPELINE_PATH = MODEL_DIR / "pipeline.pkl"


def generate_data(n: int = 2000, seed: int = 42) -> tuple:
    rng = np.random.default_rng(seed)
    X = np.zeros((n, 16), dtype=np.float32)
    Y = np.zeros((n, 3), dtype=np.float32)

    for i in range(n):
        # Base resource usage with trend and noise
        cpu_base = rng.uniform(10, 60)
        ram_base = rng.uniform(20, 70)
        disk_base = rng.uniform(15, 50)

        # Time features
        hour = rng.integers(0, 24)
        day = rng.integers(0, 7)
        days_up = rng.integers(1, 365)
        trend = rng.uniform(-0.5, 1.0)  # growth or decline

        X[i, 0] = cpu_base + trend * 5 + rng.normal(0, 5)
        X[i, 1] = X[i, 0] + rng.uniform(5, 20)
        X[i, 2] = ram_base + trend * 3 + rng.normal(0, 3)
        X[i, 3] = X[i, 2] + rng.uniform(3, 15)
        X[i, 4] = disk_base + trend * days_up / 100 + rng.normal(0, 2)
        X[i, 5] = rng.exponential(scale=50, size=1)[0]
        X[i, 6] = rng.exponential(scale=20, size=1)[0]
        X[i, 7] = rng.exponential(scale=100, size=1)[0]
        X[i, 8] = rng.exponential(scale=50, size=1)[0]
        X[i, 9] = rng.poisson(lam=150 + cpu_base)
        X[i, 10] = rng.exponential(scale=1.0) + cpu_base / 100
        X[i, 11] = X[i, 10] * rng.uniform(0.7, 1.0)
        X[i, 12] = hour
        X[i, 13] = day
        X[i, 14] = days_up
        X[i, 15] = trend

        # Targets: near-future CPU, RAM, disk (slightly elevated from current)
        Y[i, 0] = min(100, X[i, 0] + rng.uniform(-3, 8))
        Y[i, 1] = min(100, X[i, 2] + rng.uniform(-2, 5))
        Y[i, 2] = min(100, X[i, 4] + rng.uniform(-1, 3))

    # Normalize time features
    X[:, 12] /= 24.0
    X[:, 13] /= 7.0
    X[:, 14] /= 365.0

    return X, Y


def train_and_export(force: bool = False):
    if MODEL_PATH.exists() and not force:
        print(f"Model exists at {MODEL_PATH}")
        return MODEL_PATH

    MODEL_DIR.mkdir(parents=True, exist_ok=True)
    X, Y = generate_data()

    pipe = Pipeline([
        ("scaler", StandardScaler()),
        ("reg", MultiOutputRegressor(
            GradientBoostingRegressor(n_estimators=100, max_depth=6, learning_rate=0.1, random_state=42)
        )),
    ])
    pipe.fit(X, Y)
    r2 = pipe.score(X, Y)
    print(f"Training R2: {r2:.3f}")

    with open(PIPELINE_PATH, "wb") as f:
        pickle.dump(pipe, f)
    print(f"Pipeline saved: {PIPELINE_PATH}")

    # Try ONNX export
    try:
        from skl2onnx import to_onnx
        onx = to_onnx(pipe, X[:1].astype(np.float32), target_opset=17)
        with open(MODEL_PATH, "wb") as f:
            f.write(onx.SerializeToString())
        print(f"ONNX exported: {MODEL_PATH} ({MODEL_PATH.stat().st_size / 1024:.1f} KB)")
    except ImportError:
        print("skl2onnx not available; using pickle fallback")

    return MODEL_PATH


if __name__ == "__main__":
    train_and_export(force=True)
