"""Load Balancer Optimizer — Contextual Bandit for backend routing.

Learns which backend to route each request to based on context features.
Uses an epsilon-greedy policy with online incremental updates.

Feature vector (16-dim per request):
0:  backend_id              (0-9, normalized)
1:  cpu_load                (0-100, normalized)
2:  ram_used                (0-100, normalized)
3:  active_connections      (int, normalized)
4:  current_latency_ms      (float, normalized)
5:  recent_error_rate       (0-1)
6:  request_rate            (req/s, normalized)
7:  hour_of_day             (0-23, normalized)
8:  request_size_kb         (float, normalized)
9:  path_complexity         (0-1)
10: backend_health_score    (0-1)
11: last_response_time_ms   (float, normalized)
12: concurrent_requests     (int, normalized)
13: disk_iowait             (0-100, normalized)
14: network_rtt_ms          (float, normalized)
15: cache_hit_rate          (0-1)

Action: which backend to route to (0-9).
Reward: -latency_ms/1000 (negative because lower is better).
"""

import json
import pickle
import random
from pathlib import Path

import numpy as np
from sklearn.linear_model import SGDRegressor
from sklearn.preprocessing import StandardScaler
from sklearn.pipeline import Pipeline

MODEL_DIR = Path(__file__).parent / "models"
MODEL_PATH = MODEL_DIR / "bandit.onnx"
PIPELINE_PATH = MODEL_DIR / "bandit.pkl"
NUM_ACTIONS = 10
FEATURE_DIM = 16


class ContextualBandit:
    """Epsilon-greedy contextual bandit with online learning.

    Maintains one model per action (backend). Selects action with highest
    predicted reward, with epsilon probability of random exploration.
    """

    def __init__(self, n_actions: int = NUM_ACTIONS, n_features: int = FEATURE_DIM, epsilon: float = 0.1, lr: float = 1e-3):
        self.n_actions = n_actions
        self.n_features = n_features
        self.epsilon = epsilon
        self.lr = lr
        # One linear model per action predicting expected reward
        self.models = [SGDRegressor(learning_rate="constant", eta0=lr, max_iter=1, tol=None, random_state=42 + i) for i in range(n_actions)]
        self.scalers = [StandardScaler() for _ in range(n_actions)]
        self._initialized = [False] * n_actions
        self.step = 0

    def select_action(self, context: np.ndarray) -> int:
        self.step += 1
        if random.random() < self.epsilon:
            return random.randint(0, self.n_actions - 1)

        context = context.reshape(1, -1)
        rewards = np.zeros(self.n_actions)
        for a in range(self.n_actions):
            if self._initialized[a]:
                x = self.scalers[a].transform(context)
                rewards[a] = self.models[a].predict(x)[0]
            else:
                rewards[a] = 0.0  # unknown action, score 0
        return int(np.argmax(rewards))

    def update(self, context: np.ndarray, action: int, reward: float):
        context = context.reshape(1, -1)
        if not self._initialized[action]:
            self.scalers[action].partial_fit(context)
            self.models[action].partial_fit(self.scalers[action].transform(context), [reward])
            self._initialized[action] = True
        else:
            x = self.scalers[action].transform(context)
            self.models[action].partial_fit(x, [reward])


def train_synthetic_bandit(n_steps: int = 5000) -> ContextualBandit:
    """Train bandit on synthetic data: simulated backend performance."""
    rng = np.random.default_rng(42)
    bandit = ContextualBandit()

    for _ in range(n_steps):
        context = np.zeros(FEATURE_DIM, dtype=np.float32)
        context[0] = rng.integers(0, 10)
        context[1] = rng.uniform(0, 100)
        context[2] = rng.uniform(0, 100)
        context[3] = rng.poisson(lam=50)
        context[4] = rng.exponential(scale=100)
        context[5] = rng.beta(1, 20)
        context[6] = rng.exponential(scale=200)
        context[7] = rng.integers(0, 24)
        context[8] = rng.lognormal(mean=3, sigma=1)
        context[9] = rng.uniform(0, 1)
        context[10] = rng.uniform(0.5, 1.0)
        context[11] = context[4] * rng.uniform(0.8, 1.2)
        context[12] = rng.poisson(lam=10)
        context[13] = rng.exponential(scale=5)
        context[14] = rng.exponential(scale=20)
        context[15] = rng.uniform(0.5, 1.0)

        action = bandit.select_action(context)
        # Simulated reward: lower latency for better backends
        backend_quality = 1.0 - context[0] / NUM_ACTIONS
        noise = rng.normal(0, 0.05)
        reward = -context[4] / 1000 * (1.0 - backend_quality * 0.5) + noise
        bandit.update(context, action, reward)

    return bandit


def train_and_export(force: bool = False):
    if MODEL_PATH.exists() and not force:
        print(f"Model exists at {MODEL_PATH}")
        return MODEL_PATH

    MODEL_DIR.mkdir(parents=True, exist_ok=True)
    bandit = train_synthetic_bandit()

    # Save pickle (bandit is stateful, hard to export to ONNX cleanly)
    with open(PIPELINE_PATH, "wb") as f:
        pickle.dump(bandit, f)
    print(f"Bandit saved: {PIPELINE_PATH}")

    return MODEL_PATH


if __name__ == "__main__":
    train_and_export(force=True)
