"""
train_resource.py -- CatBoost resource usage predictor.

Predicts CPU, RAM, and disk usage N steps ahead using gradient boosting
on engineered time-series features.

Features used:
- Hour of day, day of week, day of month
- Rolling averages (1h, 6h, 24h) of CPU, RAM, disk, connections
- Rate of change (1st difference)
- Time since last peak

CatBoost is chosen because:
- Handles categorical features natively (day of week, hour)
- GPU not needed -- runs fine on 1-core CPU
- Robust to outliers
- Native ONNX export
"""

import numpy as np
import pandas as pd
import os
import sys
from datetime import datetime

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))

DATA_DIR = os.path.join(os.path.dirname(__file__), "..", "data")
MODELS_DIR = os.path.join(os.path.dirname(__file__), "..", "models")
os.makedirs(MODELS_DIR, exist_ok=True)

try:
    from catboost import CatBoostRegressor, Pool
    CATBOOST_AVAILABLE = True
except ImportError:
    CATBOOST_AVAILABLE = False
    print("[WARNING]  catboost not installed. Run: pip install catboost")

try:
    from skl2onnx import convert_sklearn
    from skl2onnx.common.data_types import FloatTensorType
    SKL2ONNX_AVAILABLE = True
except ImportError:
    SKL2ONNX_AVAILABLE = False


def engineer_resource_features(df: pd.DataFrame, lookback: int = 12) -> (np.ndarray, np.ndarray, np.ndarray, np.ndarray):
    """
    Create feature matrix and targets for resource prediction.

    Features for each timestep:
    - Time features: hour (sin/cos), day_of_week, day_of_month
    - Current values: cpu_pct, ram_pct, disk_pct, active_connections
    - Rolling stats (6, 12, 24 steps): mean, std, min, max
    - Rate of change: diff of each metric over last 3, 6 steps
    - Peak distance: steps since last peak in each metric

    Targets (horizon=6 steps ahead):
    - cpu_pct_t+6, ram_pct_t+6, (disk_pct_t+6 for disk mode)
    """
    df = df.copy()

    # Parse timestamps if needed
    if "timestamp" in df.columns and not pd.api.types.is_datetime64_any_dtype(df["timestamp"]):
        df["timestamp"] = pd.to_datetime(df["timestamp"])

    # Time features
    if "timestamp" in df.columns:
        hour = df["timestamp"].dt.hour
        df["hour_sin"] = np.sin(2 * np.pi * hour / 24)
        df["hour_cos"] = np.cos(2 * np.pi * hour / 24)
        df["day_of_week"] = df["timestamp"].dt.dayofweek
        df["day_of_month"] = df["timestamp"].dt.day
    else:
        df["hour_sin"] = 0
        df["hour_cos"] = 0
        df["day_of_week"] = 0
        df["day_of_month"] = 0

    # Rolling features
    for col in ["cpu_pct", "ram_pct", "disk_pct", "active_connections"]:
        if col not in df.columns:
            continue
        for w in [6, 12, 24]:
            df[f"{col}_mean_{w}"] = df[col].rolling(w, min_periods=1).mean()
            df[f"{col}_std_{w}"] = df[col].rolling(w, min_periods=1).std().fillna(0)
            df[f"{col}_min_{w}"] = df[col].rolling(w, min_periods=1).min()
            df[f"{col}_max_{w}"] = df[col].rolling(w, min_periods=1).max()

    # Rate of change
    for col in ["cpu_pct", "ram_pct", "disk_pct"]:
        if col not in df.columns:
            continue
        df[f"{col}_diff_3"] = df[col].diff(3).fillna(0)
        df[f"{col}_diff_6"] = df[col].diff(6).fillna(0)

    # Peak distance
    for col in ["cpu_pct", "ram_pct"]:
        if col not in df.columns:
            continue
        peak = (df[col] == df[col].rolling(12, min_periods=1).max()).astype(int)
        distance = np.zeros(len(df))
        last_peak = 0
        for i in range(len(df)):
            if peak.iloc[i]:
                last_peak = 0
            else:
                last_peak += 1
            distance[i] = last_peak
        df[f"{col}_since_peak"] = distance

    # Drop NaN rows from rolling ops
    df = df.dropna()

    # Feature column list
    base_features = ["hour_sin", "hour_cos", "day_of_week", "day_of_month",
                     "cpu_pct", "ram_pct", "disk_pct", "active_connections"]
    rolling_features = [c for c in df.columns if any(x in c for x in ["_mean_", "_std_", "_min_", "_max_", "_diff_", "_since_peak"])]

    feature_cols = [c for c in base_features + rolling_features if c in df.columns]

    # Targets: N steps ahead
    horizon = 6
    df["cpu_target"] = df["cpu_pct"].shift(-horizon)
    df["ram_target"] = df["ram_pct"].shift(-horizon)

    df = df.dropna()

    X = df[feature_cols].values.astype(np.float32)
    y_cpu = df["cpu_target"].values.astype(np.float32)
    y_ram = df["ram_target"].values.astype(np.float32)

    return X, y_cpu, y_ram, feature_cols


def train_resource_predictor():
    """Train CatBoost resource predictors."""
    resource_csv = os.path.join(DATA_DIR, "resources.csv")
    if not os.path.exists(resource_csv):
        print("[WARNING]  Resource data not found. Run synthetic_data.py first.")
        return

    if not CATBOOST_AVAILABLE:
        print("[WARNING]  CatBoost not installed. Cannot train.")
        return

    print("Loading resource data...")
    df = pd.read_csv(resource_csv)
    print(f"  Rows: {len(df)}")

    X, y_cpu, y_ram, feature_cols = engineer_resource_features(df)
    print(f"  Features: {X.shape[1]}")
    print(f"  Samples: {X.shape[0]}")

    # Split
    split = int(len(X) * 0.8)
    X_train, X_test = X[:split], X[split:]
    y_cpu_train, y_cpu_test = y_cpu[:split], y_cpu[split:]
    y_ram_train, y_ram_test = y_ram[:split], y_ram[split:]

    print("Training CPU predictor...")
    cpu_model = CatBoostRegressor(
        iterations=500,
        learning_rate=0.05,
        depth=4,
        l2_leaf_reg=3.0,
        random_seed=42,
        verbose=False,
        thread_count=1,  # single thread for speed
    )
    cpu_model.fit(X_train, y_cpu_train, eval_set=(X_test, y_cpu_test), verbose=50)

    cpu_pred = cpu_model.predict(X_test)
    cpu_mae = float(np.mean(np.abs(cpu_pred - y_cpu_test)))
    cpu_rmse = float(np.sqrt(np.mean((cpu_pred - y_cpu_test) ** 2)))

    print(f"\n  CPU Test MAE: {cpu_mae:.2f}%")
    print(f"  CPU Test RMSE: {cpu_rmse:.2f}%")

    print("Training RAM predictor...")
    ram_model = CatBoostRegressor(
        iterations=500,
        learning_rate=0.05,
        depth=4,
        l2_leaf_reg=3.0,
        random_seed=42,
        verbose=False,
        thread_count=1,
    )
    ram_model.fit(X_train, y_ram_train, eval_set=(X_test, y_ram_test), verbose=50)

    ram_pred = ram_model.predict(X_test)
    ram_mae = float(np.mean(np.abs(ram_pred - y_ram_test)))
    ram_rmse = float(np.sqrt(np.mean((ram_pred - y_ram_test) ** 2)))

    print(f"\n  RAM Test MAE: {ram_mae:.2f}%")
    print(f"  RAM Test RMSE: {ram_rmse:.2f}%")

    # Save models
    cpu_model.save_model(os.path.join(MODELS_DIR, "resource_cpu.cbm"))
    ram_model.save_model(os.path.join(MODELS_DIR, "resource_ram.cbm"))
    print(f"\n  CPU model saved: ml-engine/models/resource_cpu.cbm")
    print(f"  RAM model saved: ml-engine/models/resource_ram.cbm")

    # Save feature names for inference
    import json
    with open(os.path.join(MODELS_DIR, "resource_features.json"), "w") as f:
        json.dump(feature_cols, f)

    # Export to ONNX
    if SKL2ONNX_AVAILABLE:
        try:
            cpu_model.save_model(os.path.join(MODELS_DIR, "resource_cpu.onnx"), format="onnx")
            ram_model.save_model(os.path.join(MODELS_DIR, "resource_ram.onnx"), format="onnx")
            print(f"  ONNX models exported")
        except Exception as e:
            print(f"  [WARNING]  ONNX export: {e}")

    print(f"\n[OK] Resource Predictor Training Complete")


if __name__ == "__main__":
    train_resource_predictor()
