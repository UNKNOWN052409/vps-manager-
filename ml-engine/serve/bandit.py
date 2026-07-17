"""
Contextual Bandit for VPS load balancing.
Uses epsilon-greedy exploration with linear reward prediction.
Actions: round_robin (0), least_connections (1), fastest_response (2)
Context: [cpu_load, ram_usage, active_conns, avg_latency, p95_latency]

Zero external dependencies beyond numpy. ~100 lines.
"""

import json
import numpy as np
from typing import List, Optional

# ── Action IDs ───────────────────────────────────────────────────────────────

ACTIONS = {
    0: "round_robin",
    1: "least_connections",
    2: "fastest_response",
}

ACTION_KEYS = ["round_robin", "least_connections", "fastest_response"]

# ── Contextual Bandit ────────────────────────────────────────────────────────


class ContextualBandit:
    """
    Linear epsilon-greedy contextual bandit for load balancing.

    For each context vector (5 features), it predicts which load balancing
    strategy will minimize response time. Uses online learning — each
    prediction can be followed by a reward feedback call.

    n_features: dimension of context vector (default 5)
    n_actions: number of strategies (3)
    epsilon: exploration rate (default 0.1 = 10% random)
    alpha: SGD learning rate for weight updates (default 0.01)
    """

    def __init__(
        self,
        n_features: int = 5,
        n_actions: int = 3,
        epsilon: float = 0.1,
        alpha: float = 0.01,
    ):
        self.n_features = n_features
        self.n_actions = n_actions
        self.epsilon = epsilon
        self.alpha = alpha

        # Weights: [n_actions, n_features] — linear model per action
        self.weights = np.zeros((n_actions, n_features), dtype=np.float32)

        # Training stats
        self.n_predictions = 0
        self.n_explored = 0
        self.total_reward = 0.0

    def predict(self, context: List[float], explore: bool = True) -> int:
        """
        Choose the best action for the given context.

        Args:
            context: [cpu, ram, conns, latency, p95_latency] — all 0-1 scaled.
            explore: if False, always exploit (no epsilon chance).

        Returns:
            action_id (0, 1, or 2)
        """
        x = np.array(context, dtype=np.float32).reshape(1, -1)
        scores = self.weights @ x.T  # [n_actions, 1]
        best_action = int(np.argmax(scores))

        self.n_predictions += 1

        if explore and np.random.random() < self.epsilon:
            best_action = int(np.random.randint(0, self.n_actions))
            self.n_explored += 1

        return best_action

    def learn(
        self,
        context: List[float],
        action: int,
        reward: float,
    ) -> None:
        """
        Online update: improve weights for the chosen action.

        Uses SGD: w_a += alpha * (reward - w_a · x) * x

        Args:
            context: context vector from the prediction.
            action: which action was taken.
            reward: observed reward (higher = better, e.g. 1/response_time).
        """
        x = np.array(context, dtype=np.float32)
        w = self.weights[action]
        # Predicted reward for this action
        pred = float(w @ x)
        # SGD update: w += alpha * (reward - pred) * x
        self.weights[action] += self.alpha * (reward - pred) * x
        self.total_reward += reward

    def get_action_name(self, action_id: int) -> str:
        return ACTIONS.get(action_id, f"unknown_{action_id}")

    def get_stats(self) -> dict:
        """Return training statistics."""
        return {
            "n_predictions": self.n_predictions,
            "n_explored": self.n_explored,
            "exploration_rate": (
                self.n_explored / self.n_predictions if self.n_predictions else 0
            ),
            "avg_reward": (
                self.total_reward / self.n_predictions if self.n_predictions else 0
            ),
            "action_weights": self.weights.tolist(),
        }

    def save(self, path: str) -> None:
        """Save model weights to JSON."""
        with open(path, "w") as f:
            json.dump(
                {
                    "weights": self.weights.tolist(),
                    "n_predictions": self.n_predictions,
                    "total_reward": self.total_reward,
                    "n_explored": self.n_explored,
                },
                f,
            )

    @classmethod
    def load(cls, path: str) -> "ContextualBandit":
        """Load model weights from JSON."""
        with open(path) as f:
            data = json.loads(f.read())
        cb = cls()
        cb.weights = np.array(data["weights"], dtype=np.float32)
        cb.n_predictions = data.get("n_predictions", 0)
        cb.total_reward = data.get("total_reward", 0.0)
        cb.n_explored = data.get("n_explored", 0)
        return cb
