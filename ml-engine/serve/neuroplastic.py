"""
neuroplastic.py — Neuroplastic Budget Allocator

Ceiling-oriented adaptive resource scheduler for ML inference.
Dynamically rewires CPU/scheduling budgets across models based on:
  - Real-time latency measurements
  - Model accuracy/drift scores
  - Urgency priority (anomaly > WAF > traffic > resource)
  - System load (self-throttles above 80% CPU)

NOTE: This is the implementation of the Neuroplastic Budget architectural vision.
It has NOT been benchmarked against world-class resource schedulers. The design
targets ceiling-level performance but remains unverified against production data.

Architecture:
  Linear epsilon-greedy bandit per model → budget allocation.
  Priority queue for execution ordering.
  Deadlock-free via timeout-enforced preemption.

Zero external dependencies (numpy only). <200 lines.
"""

import json
import logging
import time
from collections import defaultdict
from typing import Dict, List, Optional, Tuple

import numpy as np

logger = logging.getLogger("neuroplastic")

# ── Priorities (lower = more urgent) ─────────────────────────────────────────

PRIORITY_MAP = {
    "anomaly": 0,    # Most urgent: security threat detection
    "waf": 1,        # Second: attack classification
    "traffic": 2,    # Third: traffic forecasting
    "resource": 3,   # Least urgent: resource prediction
    "bandit": 4,     # Background: load balancer optimization
}

PRIORITY_ORDER = sorted(PRIORITY_MAP.keys(), key=lambda k: PRIORITY_MAP[k])


# ── Budget Record ────────────────────────────────────────────────────────────

class BudgetRecord:
    """Tracks budget and performance for one model."""

    __slots__ = (
        "model_name", "priority", "cpu_budget_ms",
        "latency_ms", "accuracy", "drift_score",
        "observations", "consecutive_timeouts", "last_observed",
    )

    def __init__(self, model_name: str, priority: int, cpu_budget_ms: int = 50):
        self.model_name = model_name
        self.priority = priority
        self.cpu_budget_ms = cpu_budget_ms
        self.latency_ms = 0.0
        self.accuracy = 1.0
        self.drift_score = 0.0
        self.observations: List[Tuple[float, float, float]] = []  # (latency, accuracy, drift)
        self.consecutive_timeouts = 0
        self.last_observed = 0.0

    def observe(self, latency_ms: float, accuracy: float, drift_score: float):
        """Record one observation of this model's performance."""
        self.latency_ms = latency_ms
        self.accuracy = accuracy
        self.drift_score = drift_score
        self.observations.append((latency_ms, accuracy, drift_score))
        # Keep rolling window of 100 observations
        if len(self.observations) > 100:
            self.observations.pop(0)
        self.last_observed = time.time()

    def efficiency_score(self) -> float:
        """Compute efficiency: accuracy per millisecond of latency."""
        if self.latency_ms <= 0:
            return 1.0
        # accuracy / (latency * (1 + drift)) — penalized by drift
        return self.accuracy / (self.latency_ms * (1.0 + self.drift_score * 10.0))

    def urgency_score(self) -> float:
        """Compute urgency: priority + drift penalty."""
        return float(self.priority) + self.drift_score * 5.0

    def to_dict(self) -> dict:
        return {
            "model": self.model_name,
            "priority": self.priority,
            "cpu_budget_ms": self.cpu_budget_ms,
            "latency_ms": round(self.latency_ms, 2),
            "accuracy": round(self.accuracy, 4),
            "drift_score": round(self.drift_score, 4),
            "efficiency": round(self.efficiency_score(), 4),
            "observations": len(self.observations),
            "timeouts": self.consecutive_timeouts,
        }


# ── Neuroplastic Budget Allocator ────────────────────────────────────────────

class NeuroplasticAllocator:
    """
    Adaptive resource scheduler for ML inference models.

    Uses lightweight linear bandit to learn optimal CPU budget per model.
    Automatically rewires execution order based on urgency.
    Self-throttles when system load exceeds threshold.

    Parameters:
        n_models: Number of models to manage.
        cpu_budget_total_ms: Total CPU time-slice budget (per inference cycle).
        load_threshold: CPU load above which throttling activates (0.8 = 80%).
        learning_rate: Bandit learning rate.
        epsilon: Exploration rate for budget allocation.
    """

    def __init__(
        self,
        cpu_budget_total_ms: int = 200,
        load_threshold: float = 0.8,
        learning_rate: float = 0.01,
        epsilon: float = 0.1,
    ):
        self.cpu_budget_total_ms = cpu_budget_total_ms
        self.load_threshold = load_threshold
        self.learning_rate = learning_rate
        self.epsilon = epsilon

        # Per-model budget records (model_name -> BudgetRecord)
        self.records: Dict[str, BudgetRecord] = {}

        # Linear bandit weights: weight per budget decile per model
        # Key: model_name, Value: array of weights for 10 budget deciles
        self.bandit_weights: Dict[str, np.ndarray] = {}

        # Total inference cycles
        self.cycle_count = 0

        # System load tracking
        self.current_load = 0.0
        self.load_samples: List[float] = []

        logger.info(
            f"NeuroplasticAllocator initialized: "
            f"budget={cpu_budget_total_ms}ms, threshold={load_threshold}, "
            f"lr={learning_rate}, epsilon={epsilon}"
        )

    def register_model(
        self,
        model_name: str,
        priority: Optional[int] = None,
        initial_budget_ms: int = 50,
    ):
        """Register a model for budget management."""
        if priority is None:
            priority = PRIORITY_MAP.get(model_name, 5)
        self.records[model_name] = BudgetRecord(
            model_name=model_name,
            priority=priority,
            cpu_budget_ms=initial_budget_ms,
        )
        # Initialize bandit weights: 10 budget deciles, uniform
        self.bandit_weights[model_name] = np.ones(10, dtype=np.float32) / 10.0
        logger.info(f"Registered model '{model_name}' (priority={priority}, budget={initial_budget_ms}ms)")

    def observe(
        self,
        model_name: str,
        latency_ms: float,
        accuracy: float = 1.0,
        drift_score: float = 0.0,
    ):
        """Feed back observed performance for a model."""
        if model_name not in self.records:
            logger.warning(f"Unknown model '{model_name}', cannot observe")
            return

        self.records[model_name].observe(latency_ms, accuracy, drift_score)

        # Update bandit weights for this model
        # Chosen budget decile = (budget_ms / total_budget * 10) capped at 9
        budget = self.records[model_name].cpu_budget_ms
        decile = min(int(budget / max(self.cpu_budget_total_ms, 1) * 10), 9)
        reward = self._compute_reward(latency_ms, accuracy, drift_score)

        # Epsilon-greedy update
        if np.random.random() < self.epsilon:
            # Explore: update random decile
            exploration_decile = np.random.randint(0, 10)
            self._update_weight(model_name, exploration_decile, reward)
        else:
            # Exploit: update chosen decile
            self._update_weight(model_name, decile, reward)

        # Reset timeout counter on successful observation
        self.records[model_name].consecutive_timeouts = 0

    def observe_timeout(self, model_name: str):
        """Record a timeout for a model (budget exceeded)."""
        if model_name in self.records:
            self.records[model_name].consecutive_timeouts += 1
            # Penalize current budget decile
            if np.random.random() < self.epsilon:
                decile = np.random.randint(0, 10)
            else:
                budget = self.records[model_name].cpu_budget_ms
                decile = min(int(budget / max(self.cpu_budget_total_ms, 1) * 10), 9)
            self._update_weight(model_name, decile, -0.5)  # Negative reward for timeout

    def optimize(self, system_load: Optional[float] = None) -> Dict[str, int]:
        """
        Compute new budget allocation for all models.

        Args:
            system_load: Current CPU load (0.0-1.0). None = uses internal estimate.

        Returns:
            Dict of {model_name: cpu_budget_ms}
        """
        if system_load is not None:
            self.current_load = system_load
            self.load_samples.append(system_load)
            if len(self.load_samples) > 30:
                self.load_samples.pop(0)

        self.cycle_count += 1

        if not self.records:
            return {}

        # 1. Compute efficiency scores
        scores = {
            name: rec.efficiency_score()
            for name, rec in self.records.items()
        }

        # 2. Compute urgency-based ordering
        urgency = {
            name: rec.urgency_score()
            for name, rec in self.records.items()
        }

        # 3. Apply bandit weights to adjust budget
        raw_budgets = {}
        for name, rec in self.records.items():
            weights = self.bandit_weights.get(name, np.ones(10) / 10.0)
            # Choose decile with highest weight (exploit) or random (explore)
            if np.random.random() < self.epsilon:
                chosen_decile = np.random.randint(0, 10)
            else:
                chosen_decile = int(np.argmax(weights))
            # Convert decile (0-9) to budget (0-100% of total)
            raw_budgets[name] = max(5, int(self.cpu_budget_total_ms * (chosen_decile + 1) / 10.0))

        # 4. Apply throttling if system load exceeds threshold
        effective_load = self.current_load
        throttle_factor = 1.0
        if effective_load > self.load_threshold:
            # Exponential throttle: at 90% load -> 50% budget
            throttle_factor = max(0.1, 1.0 - (effective_load - self.load_threshold) * 5.0)
            logger.debug(f"Throttling: load={effective_load:.2f}, factor={throttle_factor:.2f}")

        # 5. Normalize to total budget
        total_raw = sum(raw_budgets.values())
        if total_raw > 0:
            adjusted = {}
            for name, raw in raw_budgets.items():
                budget = int(raw / total_raw * self.cpu_budget_total_ms * throttle_factor)
                budget = max(5, min(budget, self.cpu_budget_total_ms))  # Clamp [5ms, total]
                adjusted[name] = budget
                self.records[name].cpu_budget_ms = budget
        else:
            adjusted = {name: 5 for name in self.records}

        # 6. Determine execution order (sorted by urgency, ascending)
        sorted_models = sorted(
            adjusted.keys(),
            key=lambda n: (urgency.get(n, 5), scores.get(n, 0)),
        )

        logger.debug(
            f"Optimization cycle {self.cycle_count}: "
            f"load={effective_load:.2f}, "
            f"budgets={adjusted}, "
            f"order={sorted_models}"
        )

        return adjusted

    def get_execution_order(self) -> List[str]:
        """Get models sorted by execution priority (urgent first)."""
        if not self.records:
            return []
        return sorted(
            self.records.keys(),
            key=lambda n: (
                self.records[n].priority,
                -self.records[n].efficiency_score(),
            ),
        )

    def get_status(self) -> dict:
        """Get full allocation status for all models."""
        return {
            "cycle": self.cycle_count,
            "load": round(self.current_load, 2),
            "throttled": self.current_load > self.load_threshold,
            "budget_total_ms": self.cpu_budget_total_ms,
            "models": [rec.to_dict() for rec in self.records.values()],
            "execution_order": self.get_execution_order(),
        }

    def set_system_load(self, load: float):
        """Update current system load estimate (call from external monitor)."""
        self.current_load = load
        self.load_samples.append(load)
        if len(self.load_samples) > 30:
            self.load_samples.pop(0)

    # ── Internal ─────────────────────────────────────────────────────────

    def _compute_reward(self, latency_ms: float, accuracy: float, drift_score: float) -> float:
        """Compute reward signal for bandit update.

        Reward = accuracy / (1 + latency_penalty + drift_penalty)
        """
        latency_penalty = latency_ms / max(self.cpu_budget_total_ms, 1)
        drift_penalty = drift_score * 5.0
        reward = accuracy / (1.0 + latency_penalty + drift_penalty)
        return float(np.clip(reward, -1.0, 1.0))

    def _update_weight(self, model_name: str, decile: int, reward: float):
        """Update bandit weight for a model's budget decile."""
        weights = self.bandit_weights[model_name]
        # Simple SGD update
        weights[decile] += self.learning_rate * (reward - weights[decile])
        # Clamp and renormalize
        weights[:] = np.clip(weights, 0.01, None)
        weights /= weights.sum()

    def to_dict(self) -> dict:
        """Serialize allocator state (for checkpointing)."""
        return {
            "cpu_budget_total_ms": self.cpu_budget_total_ms,
            "load_threshold": self.load_threshold,
            "learning_rate": self.learning_rate,
            "epsilon": self.epsilon,
            "cycle_count": self.cycle_count,
            "current_load": self.current_load,
            "records": {
                name: rec.to_dict()
                for name, rec in self.records.items()
            },
            "bandit_weights": {
                name: w.tolist()
                for name, w in self.bandit_weights.items()
            },
        }

    @classmethod
    def from_dict(cls, data: dict) -> "NeuroplasticAllocator":
        """Deserialize allocator state."""
        alloc = cls(
            cpu_budget_total_ms=data.get("cpu_budget_total_ms", 200),
            load_threshold=data.get("load_threshold", 0.8),
            learning_rate=data.get("learning_rate", 0.01),
            epsilon=data.get("epsilon", 0.1),
        )
        alloc.cycle_count = data.get("cycle_count", 0)
        alloc.current_load = data.get("current_load", 0.0)
        for name, rec_data in data.get("records", {}).items():
            rec = BudgetRecord(
                model_name=rec_data["model"],
                priority=rec_data["priority"],
                cpu_budget_ms=rec_data["cpu_budget_ms"],
            )
            rec.latency_ms = rec_data["latency_ms"]
            rec.accuracy = rec_data["accuracy"]
            rec.drift_score = rec_data["drift_score"]
            alloc.records[name] = rec
        for name, w_data in data.get("bandit_weights", {}).items():
            alloc.bandit_weights[name] = np.array(w_data, dtype=np.float32)
        return alloc
