"""Traffic Prediction Model — Feed-forward network for time-series forecasting.

Trains on synthetic request rate patterns with hourly/daily seasonality.
Exports to ONNX for serving. Model produces point forecast + prediction interval.
"""

import numpy as np
import torch
import torch.nn as nn
from pathlib import Path

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "tft.onnx"
HISTORY_LEN = 48  # look back 48 time steps
PREDICT_LEN = 12  # predict 12 steps ahead

class TrafficFFN(nn.Module):
    """Feed-forward network with prediction intervals.
    Forward returns (mean, lower, upper) for each forecast step.
    """
    def __init__(self, history_len: int = HISTORY_LEN, hidden: int = 64, pred_len: int = PREDICT_LEN):
        super().__init__()
        self.net = nn.Sequential(
            nn.Linear(history_len, hidden),
            nn.ReLU(),
            nn.Dropout(0.1),
            nn.Linear(hidden, hidden),
            nn.ReLU(),
            nn.Dropout(0.1),
            nn.Linear(hidden, pred_len * 3),  # mean, lower, upper
        )
        self.pred_len = pred_len

    def forward(self, x: torch.Tensor) -> tuple:
        out = self.net(x)
        mean = out[:, :self.pred_len]
        log_std = out[:, self.pred_len:2*self.pred_len]
        lower = mean - torch.exp(log_std) * 1.96
        upper = mean + torch.exp(log_std) * 1.96
        return mean, lower, upper

def generate_synthetic_series(n_series: int = 1000, seq_len: int = HISTORY_LEN + PREDICT_LEN, seed: int = 42) -> np.ndarray:
    """Generate synthetic traffic data with hourly/daily patterns."""
    rng = np.random.default_rng(seed)
    data = np.zeros((n_series, seq_len), dtype=np.float32)
    for i in range(n_series):
        base = rng.uniform(10, 200)
        hourly_amp = rng.uniform(0.1, 0.5)
        trend = rng.uniform(-0.5, 0.5)
        noise = rng.uniform(1, 5)
        for t in range(seq_len):
            hourly = math.sin(2 * math.pi * t / 24) * hourly_amp
            weekly = math.sin(2 * math.pi * t / 168) * hourly_amp * 0.5
            trend_component = trend * t / seq_len
            data[i, t] = max(0, base * (1 + hourly + weekly + trend_component) + rng.normal(0, noise))
    return data

def train_and_export(n_epochs: int = 100, batch_size: int = 64, lr: float = 1e-3, force: bool = False):
    if MODEL_PATH.exists() and not force:
        print(f"Model already exists at {MODEL_PATH}")
        return MODEL_PATH
    MODEL_DIR.mkdir(parents=True, exist_ok=True)
    data = generate_synthetic_series()
    x = torch.tensor(data[:, :HISTORY_LEN], dtype=torch.float32)
    y = torch.tensor(data[:, HISTORY_LEN:HISTORY_LEN+PREDICT_LEN], dtype=torch.float32)
    dataset = torch.utils.data.TensorDataset(x, y)
    loader = torch.utils.data.DataLoader(dataset, batch_size=batch_size, shuffle=True)
    model = TrafficFFN()
    optimizer = torch.optim.Adam(model.parameters(), lr=lr)
    criterion = nn.MSELoss()
    model.train()
    for epoch in range(n_epochs):
        total_loss = 0.0
        for batch_x, batch_y in loader:
            mean, lower, upper = model(batch_x)
            loss = criterion(mean, batch_y) + 0.01 * torch.mean((lower - batch_y).clamp(min=0) + (batch_y - upper).clamp(min=0))
            optimizer.zero_grad()
            loss.backward()
            optimizer.step()
            total_loss += loss.item()
        if (epoch + 1) % 10 == 0:
            print(f"Epoch {epoch + 1}/{n_epochs}, Loss: {total_loss / len(loader):.4f}")
    model.eval()
    dummy = torch.randn(1, HISTORY_LEN)
    torch.onnx.export(model, dummy, str(MODEL_PATH),
        input_names=["input"],
        output_names=["prediction", "lower", "upper"],
        dynamic_axes={"input": {0: "batch"}, "prediction": {0: "batch"}, "lower": {0: "batch"}, "upper": {0: "batch"}},
        opset_version=17,
    )
    print(f"Model exported: {MODEL_PATH} ({MODEL_PATH.stat().st_size / 1024:.1f} KB)")
    return MODEL_PATH

if __name__ == "__main__":
    import math
    train_and_export(force=True)