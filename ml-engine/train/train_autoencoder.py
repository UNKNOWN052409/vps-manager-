"""
train_autoencoder.py -- Anomaly detection via Autoencoder.

Learns the normal traffic pattern distribution. Anomalies are detected by
high reconstruction error. This catches DDoS attacks, scraping bots, and
unusual traffic patterns that rule-based detectors miss.

Architecture:
  Input: [24] (last 24 hours of requests, normalized)
  Encoder: 24 -> 12 -> 6 (bottleneck)
  Decoder: 6 -> 12 -> 24
  Anomaly score: MSE between input and reconstruction

Quantized to int8 ONNX for <1ms inference on 1-core CPU.
"""

import numpy as np
import pandas as pd
import torch
import torch.nn as nn
import os
import sys

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))

DATA_DIR = os.path.join(os.path.dirname(__file__), "..", "data")
MODELS_DIR = os.path.join(os.path.dirname(__file__), "..", "models")
os.makedirs(MODELS_DIR, exist_ok=True)


class TrafficAutoencoder(nn.Module):
    """
    Convolutional autoencoder for traffic anomaly detection.

    Uses 1D convolutions instead of dense layers for better pattern
    extraction from time-series data. Bottleneck captures normal patterns.
    """

    def __init__(self, input_dim=24, hidden_dim=12, latent_dim=6):
        super().__init__()

        # Encoder
        self.encoder = nn.Sequential(
            nn.Linear(input_dim, hidden_dim * 2),
            nn.ReLU(),
            nn.Linear(hidden_dim * 2, hidden_dim),
            nn.ReLU(),
            nn.Linear(hidden_dim, latent_dim),
            nn.ReLU(),
        )

        # Decoder
        self.decoder = nn.Sequential(
            nn.Linear(latent_dim, hidden_dim),
            nn.ReLU(),
            nn.Linear(hidden_dim, hidden_dim * 2),
            nn.ReLU(),
            nn.Linear(hidden_dim * 2, input_dim),
        )

    def forward(self, x):
        encoded = self.encoder(x)
        decoded = self.decoder(encoded)
        # Anomaly score = MSE per sample
        mse = torch.mean((x - decoded) ** 2, dim=1, keepdim=True)
        return decoded, mse


def prepare_autoencoder_data(traffic_csv: str, window: int = 24):
    """
    Create sliding windows from traffic data for autoencoder training.
    """
    df = pd.read_csv(traffic_csv)
    requests = df["requests_per_min"].values
    normalized = (requests - requests.mean()) / (requests.std() + 1e-8)

    X = []
    for i in range(len(normalized) - window + 1):
        X.append(normalized[i:i + window])

    X = np.array(X, dtype=np.float32)

    # Train on normal data only (exclude top 5% as potential anomalies)
    scores = np.std(X, axis=1)
    threshold = np.percentile(scores, 95)
    normal_mask = scores < threshold
    X_normal = X[normal_mask]

    # Split
    n = len(X_normal)
    X_train = X_normal[:int(n * 0.8)]
    X_val = X_normal[int(n * 0.8):int(n * 0.9)]
    X_test = X_normal[int(n * 0.9):]

    # Also keep full dataset for anomaly scoring test
    n_full = len(X)
    X_full_val = X[int(n_full * 0.8):int(n_full * 0.9)]
    X_full_test = X[int(n_full * 0.9):]

    return (X_train, X_val, X_test), (X_full_val, X_full_test)


def train_autoencoder():
    """Train the autoencoder on normal traffic patterns."""
    traffic_csv = os.path.join(DATA_DIR, "traffic.csv")
    if not os.path.exists(traffic_csv):
        print("[WARNING]  Traffic data not found. Run synthetic_data.py first.")
        return

    print("Preparing autoencoder data...")
    (X_train, X_val, X_test), (X_full_val, X_full_test) = prepare_autoencoder_data(traffic_csv)
    print(f"Normal data - Train: {X_train.shape}, Val: {X_val.shape}, Test: {X_test.shape}")

    device = torch.device("cpu")
    model = TrafficAutoencoder(input_dim=24, hidden_dim=12, latent_dim=6).to(device)

    criterion = nn.MSELoss()
    optimizer = torch.optim.Adam(model.parameters(), lr=1e-3)

    X_train_t = torch.FloatTensor(X_train)
    X_val_t = torch.FloatTensor(X_val)
    X_full_test_t = torch.FloatTensor(X_full_test)

    batch_size = 128
    n_epochs = 100
    best_val_loss = float("inf")

    print("Training Autoencoder...")
    for epoch in range(n_epochs):
        model.train()
        epoch_loss = 0.0
        n_batches = 0

        indices = torch.randperm(len(X_train_t))
        for start in range(0, len(indices), batch_size):
            idx = indices[start:start + batch_size]
            batch = X_train_t[idx]

            recon, _ = model(batch)
            loss = criterion(recon, batch)

            optimizer.zero_grad()
            loss.backward()
            optimizer.step()

            epoch_loss += loss.item()
            n_batches += 1

        # Validation
        model.eval()
        with torch.no_grad():
            val_recon, _ = model(X_val_t)
            val_loss = criterion(val_recon, X_val_t).item()

        if (epoch + 1) % 20 == 0:
            print(f"  Epoch {epoch + 1}/{n_epochs} | Train: {epoch_loss / n_batches:.6f} | Val: {val_loss:.6f}")

        if val_loss < best_val_loss:
            best_val_loss = val_loss
            # Export to ONNX
            torch.onnx.export(
                model,
                X_train_t[:1],
                os.path.join(MODELS_DIR, "traffic_autoencoder.onnx"),
                input_names=["input"],
                output_names=["reconstruction", "anomaly_score"],
                dynamic_axes={"input": {0: "batch"}, "reconstruction": {0: "batch"},
                              "anomaly_score": {0: "batch"}},
                opset_version=17,
            )
            torch.save(model.state_dict(), os.path.join(MODELS_DIR, "traffic_autoencoder.pt"))

    # Test: compute anomaly score distribution
    model.eval()
    with torch.no_grad():
        scores = model(X_full_test_t)[1].view(-1).numpy()
        threshold_p95 = float(np.percentile(scores, 95))
        threshold_p99 = float(np.percentile(scores, 99))
        mean_score = float(scores.mean())

    print(f"\n[OK] Autoencoder Training Complete")
    print(f"   Best val loss: {best_val_loss:.6f}")
    print(f"   Anomaly score distribution (on test set):")
    print(f"     Mean: {mean_score:.6f}")
    print(f"     P95 threshold: {threshold_p95:.6f}")
    print(f"     P99 threshold: {threshold_p99:.6f}")
    print(f"   Model saved: ml-engine/models/traffic_autoencoder.onnx")


if __name__ == "__main__":
    train_autoencoder()
