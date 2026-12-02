"""Anomaly Detection Autoencoder -- ONNX-served model.

Detects anomalous HTTP request patterns using reconstruction error.
Trained on normal traffic features, flags high-error samples as anomalies.
Output: anomaly_score (0.0 = normal, 1.0 = definitely anomalous).
"""

import numpy as np
import torch
import torch.nn as nn
from pathlib import Path

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "autoencoder.onnx"
INPUT_DIM = 16
LATENT_DIM = 4

class AnomalyAutoencoder(nn.Module):
    """Simple undercomplete autoencoder for anomaly detection."""

    def __init__(self, input_dim: int = INPUT_DIM, latent_dim: int = LATENT_DIM):
        super().__init__()
        self.encoder = nn.Sequential(
            nn.Linear(input_dim, 12),
            nn.ReLU(),
            nn.Linear(12, latent_dim),
        )
        self.decoder = nn.Sequential(
            nn.Linear(latent_dim, 12),
            nn.ReLU(),
            nn.Linear(12, input_dim),
        )

    def forward(self, x: torch.Tensor) -> tuple[torch.Tensor, torch.Tensor]:
        """Return (reconstructed, anomaly_score). Both are required by ONNX export."""
        reconstructed = self.decoder(self.encoder(x))
        # Per-sample MSE = anomaly_score
        mse = torch.mean((x - reconstructed) ** 2, dim=1)
        return reconstructed, mse


def generate_synthetic_data(n_samples: int = 5000, seed: int = 42) -> np.ndarray:
    """Generate synthetic normal HTTP request feature vectors.

    Features (16-dim):
    0: request_rate (req/s, 0-1000)
    1: bytes_per_sec (0-50MB)
    2: unique_ips (count, 0-500)
    3: error_rate (0-0.5)
    4: avg_response_time_ms (0-5000)
    5: p99_response_time_ms (0-10000)
    6: connection_rate (conn/s, 0-100)
    7: bytes_per_request (100-50000)
    8: request_size_cv (0-2)
    9: time_since_last_peak_hours (0-48)
    10: ssl_handshake_time_ms (0-1000)
    11: header_size_bytes (200-5000)
    12: query_param_count (0-50)
    13: path_depth (1-10)
    14: method_entropy (0-3)
    15: hour_of_day (0-23)
    """
    rng = np.random.default_rng(seed)

    data = np.zeros((n_samples, INPUT_DIM), dtype=np.float32)
    data[:, 0] = rng.exponential(scale=50, size=n_samples).clip(0, 1000)
    data[:, 1] = rng.exponential(scale=1_000_000, size=n_samples).clip(0, 50_000_000)
    data[:, 2] = rng.poisson(lam=20, size=n_samples).clip(0, 500).astype(np.float32)
    data[:, 3] = rng.beta(1, 50, size=n_samples).clip(0, 0.5)
    data[:, 4] = rng.exponential(scale=200, size=n_samples).clip(0, 5000)
    data[:, 5] = data[:, 4] * rng.uniform(1.5, 5.0, size=n_samples)
    data[:, 6] = rng.exponential(scale=10, size=n_samples).clip(0, 100)
    data[:, 7] = rng.lognormal(mean=7.5, sigma=0.5, size=n_samples).clip(100, 50000)
    data[:, 8] = rng.exponential(scale=0.5, size=n_samples).clip(0, 2)
    data[:, 9] = rng.exponential(scale=4, size=n_samples).clip(0, 48)
    data[:, 10] = rng.exponential(scale=50, size=n_samples).clip(0, 1000)
    data[:, 11] = rng.normal(loc=800, scale=200, size=n_samples).clip(200, 5000)
    data[:, 12] = rng.poisson(lam=5, size=n_samples).clip(0, 50).astype(np.float32)
    data[:, 13] = rng.poisson(lam=3, size=n_samples).clip(1, 10).astype(np.float32)
    data[:, 14] = rng.exponential(scale=1.0, size=n_samples).clip(0, 3)
    data[:, 15] = rng.integers(0, 24, size=n_samples).astype(np.float32)

    return data


def train_and_export(
    n_epochs: int = 50,
    batch_size: int = 64,
    lr: float = 1e-3,
    n_samples: int = 5000,
    force: bool = False,
) -> Path:
    """Train autoencoder on synthetic data and export to ONNX."""
    if MODEL_PATH.exists() and not force:
        print(f"Model already exists at {MODEL_PATH}")
        return MODEL_PATH

    MODEL_DIR.mkdir(parents=True, exist_ok=True)

    data = generate_synthetic_data(n_samples=n_samples)
    tensor_data = torch.tensor(data)

    dataset = torch.utils.data.TensorDataset(tensor_data)
    loader = torch.utils.data.DataLoader(dataset, batch_size=batch_size, shuffle=True)

    model = AnomalyAutoencoder()
    optimizer = torch.optim.Adam(model.parameters(), lr=lr)
    criterion = nn.MSELoss()

    model.train()
    for epoch in range(n_epochs):
        total_loss = 0.0
        for batch in loader:
            x = batch[0]
            reconstructed, _ = model(x)
            loss = criterion(reconstructed, x)
            optimizer.zero_grad()
            loss.backward()
            optimizer.step()
            total_loss += loss.item()
        if (epoch + 1) % 10 == 0:
            print(f"Epoch {epoch + 1}/{n_epochs}, Loss: {total_loss / len(loader):.6f}")

    # Export to ONNX
    model.eval()
    dummy_input = torch.randn(1, INPUT_DIM)
    torch.onnx.export(
        model,
        dummy_input,
        str(MODEL_PATH),
        input_names=["input"],
        output_names=["reconstructed", "anomaly_score"],
        dynamic_axes={
            "input": {0: "batch_size"},
            "reconstructed": {0: "batch_size"},
            "anomaly_score": {0: "batch_size"},
        },
        opset_version=17,
    )
    print(f"Model exported to {MODEL_PATH} ({MODEL_PATH.stat().st_size / 1024:.1f} KB)")
    return MODEL_PATH


if __name__ == "__main__":
    train_and_export(force=True)
