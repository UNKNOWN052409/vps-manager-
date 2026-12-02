"""WAF ML Classifier — Detects SQL injection, XSS, and web attacks.

Feature vector (16-dim):
0:  contains_sql_keywords   (0/1)
1:  contains_xss_tags       (0/1)
2:  contains_script_tags    (0/1)
3:  path_length             (int, normalized)
4:  query_param_count       (int, normalized)
5:  avg_param_length        (float, normalized)
6:  max_param_length        (float, normalized)
7:  special_char_ratio      (0-1)
8:  has_encoded_chars       (0/1)
9:  has_single_quote        (0/1)
10: has_double_dash         (0/1)
11: has_equals_in_param     (0/1)
12: user_agent_length       (int, normalized)
13: is_common_path          (0/1)
14: method_get              (0/1)
15: method_post             (0/1)

Output: 0 = benign, 1 = malicious, 2 = suspicious
"""

import numpy as np
import pickle
from pathlib import Path
from sklearn.ensemble import RandomForestClassifier
from sklearn.preprocessing import StandardScaler
from sklearn.pipeline import Pipeline

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "waf.onnx"
PIPELINE_PATH = MODEL_DIR / "pipeline.pkl"


def _gen_benign(rng, n):
    """Generate benign HTTP request feature vectors."""
    data = np.zeros((n, 16), dtype=np.float32)
    data[:, 0] = 0.0  # no SQL
    data[:, 1] = 0.0  # no XSS
    data[:, 2] = 0.0  # no script
    data[:, 3] = rng.uniform(0.1, 0.6, size=n)  # normal path lengths
    data[:, 4] = rng.poisson(lam=2, size=n).clip(0, 10).astype(np.float32) / 10.0
    data[:, 5] = rng.uniform(0.05, 0.3, size=n)
    data[:, 6] = rng.uniform(0.1, 0.5, size=n)
    data[:, 7] = rng.uniform(0.0, 0.3, size=n)
    data[:, 8] = rng.choice([0, 1], size=n, p=[0.95, 0.05]).astype(np.float32)
    data[:, 9] = 0.0
    data[:, 10] = 0.0
    data[:, 11] = rng.uniform(0.0, 0.3, size=n)
    data[:, 12] = rng.uniform(0.1, 0.4, size=n)
    data[:, 13] = rng.choice([0, 1], size=n, p=[0.3, 0.7]).astype(np.float32)
    data[:, 14] = rng.choice([0, 1], size=n, p=[0.4, 0.6]).astype(np.float32)
    data[:, 15] = 1.0 - data[:, 14]
    return data, np.zeros(n, dtype=np.int64)


def _gen_attack(rng, n):
    """Generate malicious HTTP request feature vectors."""
    data = np.zeros((n, 16), dtype=np.float32)
    # SQL injection patterns
    sql_mask = rng.choice([0, 1], size=n, p=[0.3, 0.7]).astype(bool)
    xss_mask = ~sql_mask & rng.choice([0, 1], size=n, p=[0.4, 0.6]).astype(bool)

    data[sql_mask, 0] = 1.0
    data[sql_mask, 1] = 0.0
    data[sql_mask, 2] = 0.0
    data[sql_mask, 4] = rng.poisson(lam=5, size=sql_mask.sum()).clip(0, 20).astype(np.float32) / 10.0
    data[sql_mask, 5] = rng.uniform(0.3, 0.9, size=sql_mask.sum())
    data[sql_mask, 9] = 1.0
    data[sql_mask, 10] = 1.0
    data[sql_mask, 11] = 1.0

    xss_count = xss_mask.sum()
    data[xss_mask, 0] = 0.0
    data[xss_mask, 1] = 1.0
    data[xss_mask, 2] = 1.0
    data[xss_mask, 4] = rng.poisson(lam=3, size=xss_count).clip(0, 15).astype(np.float32) / 10.0
    data[xss_mask, 5] = rng.uniform(0.4, 1.0, size=xss_count)
    data[xss_mask, 8] = rng.choice([0, 1], size=xss_count, p=[0.3, 0.7]).astype(np.float32)
    data[xss_mask, 9] = rng.uniform(0.0, 0.3, size=xss_count)

    both = n - sql_mask.sum() - xss_mask.sum()
    if both > 0:
        idx = ~sql_mask & ~xss_mask
        data[idx, 0] = rng.choice([0, 1], size=both, p=[0.5, 0.5]).astype(np.float32)
        data[idx, 1] = rng.choice([0, 1], size=both, p=[0.5, 0.5]).astype(np.float32)

    labels = np.full(n, 2, dtype=np.int64)  # suspicious
    labels[sql_mask] = 1  # malicious
    labels[xss_mask] = 1  # malicious
    return data, labels


def train_and_export(force: bool = False):
    if MODEL_PATH.exists() and not force:
        print(f"Model exists at {MODEL_PATH}")
        return MODEL_PATH

    MODEL_DIR.mkdir(parents=True, exist_ok=True)
    rng = np.random.default_rng(42)

    benign_x, benign_y = _gen_benign(rng, 2000)
    attack_x, attack_y = _gen_attack(rng, 1000)
    X = np.vstack([benign_x, attack_x])
    y = np.concatenate([benign_y, attack_y])

    # Shuffle
    idx = rng.permutation(len(X))
    X, y = X[idx], y[idx]

    pipe = Pipeline([
        ("scaler", StandardScaler()),
        ("clf", RandomForestClassifier(n_estimators=50, max_depth=12, random_state=42, n_jobs=1)),
    ])
    pipe.fit(X, y)
    acc = pipe.score(X, y)
    print(f"Training accuracy: {acc:.3f}")

    # Save scikit-learn pipeline for fallback
    with open(PIPELINE_PATH, "wb") as f:
        pickle.dump(pipe, f)

    # Export to ONNX
    try:
        from skl2onnx import to_onnx
        onx = to_onnx(pipe, X[:1].astype(np.float32), target_opset=17)
        with open(MODEL_PATH, "wb") as f:
            f.write(onx.SerializeToString())
        print(f"ONNX model exported: {MODEL_PATH} ({MODEL_PATH.stat().st_size / 1024:.1f} KB)")
    except ImportError:
        print("skl2onnx not installed; using pickle fallback")

    return MODEL_PATH


if __name__ == "__main__":
    train_and_export(force=True)
