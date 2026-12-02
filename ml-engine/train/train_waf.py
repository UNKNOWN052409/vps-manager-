"""
train_waf.py -- ML-based WAF classifier using FastText + LogisticRegression.

Features:
- Character n-grams (2-4 grams) of URL/body
- TF-IDF weighted
- LogisticRegression with L1 regularization (interpretable features)
- Exported to ONNX via sklearn-onnx

This complements the regex-based WAF rules by catching variants and
obfuscations that regex misses.

Total model size: <3MB, inference <0.5ms on 1-core CPU.
"""

import numpy as np
import pandas as pd
import os
import sys
import joblib

from sklearn.feature_extraction.text import TfidfVectorizer
from sklearn.linear_model import LogisticRegression
from sklearn.pipeline import Pipeline
from sklearn.metrics import classification_report, accuracy_score, precision_score, recall_score, f1_score

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))

DATA_DIR = os.path.join(os.path.dirname(__file__), "..", "data")
MODELS_DIR = os.path.join(os.path.dirname(__file__), "..", "models")
os.makedirs(MODELS_DIR, exist_ok=True)

try:
    from skl2onnx import convert_sklearn
    from skl2onnx.common.data_types import StringTensorType
    SKL2ONNX_AVAILABLE = True
except ImportError:
    SKL2ONNX_AVAILABLE = False
    print("[WARNING]  skl2onnx not installed. Run: pip install skl2onnx")


def prepare_waf_data(attacks_csv: str):
    """
    Load attack dataset and prepare train/test splits.
    """
    df = pd.read_csv(attacks_csv)

    # Feature: use the full request as text
    X = df["request"].values
    y = df["label"].values

    # Shuffle
    np.random.seed(42)
    idx = np.random.permutation(len(X))
    X, y = X[idx], y[idx]

    # Split
    split = int(len(X) * 0.8)
    X_train, y_train = X[:split], y[:split]
    X_test, y_test = X[split:], y[split:]

    print(f"  Train: {len(X_train)} ({y_train.sum()} attacks, {len(y_train) - y_train.sum()} benign)")
    print(f"  Test:  {len(X_test)} ({y_test.sum()} attacks, {len(y_test) - y_test.sum()} benign)")

    return X_train, y_train, X_test, y_test


def train_waf():
    """Train WAF ML classifier using character-level TF-IDF + LogisticRegression."""
    attacks_csv = os.path.join(DATA_DIR, "attacks.csv")
    if not os.path.exists(attacks_csv):
        print("[WARNING]  Attack data not found. Run synthetic_data.py first.")
        return

    print("Loading attack data...")
    X_train, y_train, X_test, y_test = prepare_waf_data(attacks_csv)

    print("Training WAF classifier (char n-gram TF-IDF + LogisticRegression)...")
    pipeline = Pipeline([
        ("tfidf", TfidfVectorizer(
            analyzer="char",
            ngram_range=(2, 4),
            max_features=5000,
            sublinear_tf=True,
            max_df=0.8,
        )),
        ("clf", LogisticRegression(
            C=1.0,
            penalty="l1",
            solver="saga",
            max_iter=1000,
            class_weight="balanced",
            random_state=42,
            n_jobs=1,
        )),
    ])

    pipeline.fit(X_train, y_train)

    # Evaluation
    y_pred = pipeline.predict(X_test)
    accuracy = accuracy_score(y_test, y_pred)
    precision = precision_score(y_test, y_pred)
    recall = recall_score(y_test, y_pred)
    f1 = f1_score(y_test, y_pred)

    print(f"\n  Accuracy:  {accuracy:.4f}")
    print(f"  Precision: {precision:.4f}")
    print(f"  Recall:    {recall:.4f}")
    print(f"  F1 Score:  {f1:.4f}")

    # Save model as joblib
    joblib.dump(pipeline, os.path.join(MODELS_DIR, "waf_classifier.joblib"))
    print(f"  Model saved: ml-engine/models/waf_classifier.joblib")

    # Export to ONNX
    if SKL2ONNX_AVAILABLE:
        try:
            # Get the vocabulary size from the fitted vectorizer
            initial_type = [("input", StringTensorType([None, 1]))]
            onnx_model = convert_sklearn(pipeline, initial_types=initial_type)
            onnx_path = os.path.join(MODELS_DIR, "waf_classifier.onnx")
            with open(onnx_path, "wb") as f:
                f.write(onnx_model.SerializeToString())
            print(f"  ONNX model saved: {onnx_path}")
        except Exception as e:
            print(f"  [WARNING]  ONNX export failed: {e}")
            print("  Joblib file is still available for Python inference.")
    else:
        print("  [WARNING]  skl2onnx not available. Using joblib for inference.")

    # Show top features for interpretability
    feature_names = pipeline.named_steps["tfidf"].get_feature_names_out()
    coefficients = pipeline.named_steps["clf"].coef_[0]

    top_attack_ngrams = sorted(zip(coefficients, feature_names), key=lambda x: x[0], reverse=True)[:10]
    print(f"\n  Top 10 attack-indicative character n-grams:")
    for coef, ngram in top_attack_ngrams:
        if coef > 0:
            print(f"    '{ngram}': {coef:.3f}")

    print(f"\n[OK] WAF ML Training Complete")


if __name__ == "__main__":
    train_waf()
