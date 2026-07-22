"""
metalania.py — Metalania Meta-Learner

Ceiling-oriented meta-learning layer for ML model lifecycle management.
Observes all sub-models, learns their learning dynamics, and:
  - Forecasts which model needs retraining next (via recurrent predictor)
  - Suggests optimal hyperparameters (via population-based warm-start)
  - Detects data/concept drift across model distributions
  - Tracks model version genealogy (which train run produced which weights)

NOTE: This is the implementation of the Metalania architectural vision.
It has NOT been benchmarked against world-class meta-learning systems.
The GRU predictor is a simplified online learner, not a production-grade
meta-learning system. Design targets ceiling-level but is unverified.

Architecture:
  Tiny GRU (8 hidden) for retraining prediction.
  Population-based warm-start for hyperparameter optimization.
  EWMA-based drift detection with adaptive threshold.

Zero external dependencies (numpy only). <250 lines.
"""

import json
import logging
import math
import time
from collections import defaultdict, deque
from typing import Any, Dict, List, Optional, Tuple

import numpy as np

from neuroplastic import PRIORITY_MAP

logger = logging.getLogger("metalania")

# ── Default Hyperparameter Spaces ───────────────────────────────────────────

HYPERPARAMETER_SPACES = {
    "tft": {
        "learning_rate": {"min": 0.0001, "max": 0.01, "type": "log"},
        "hidden_size": {"min": 16, "max": 128, "type": "int"},
        "dropout": {"min": 0.0, "max": 0.5, "type": "float"},
        "batch_size": {"min": 16, "max": 128, "type": "int"},
    },
    "autoencoder": {
        "learning_rate": {"min": 0.0001, "max": 0.01, "type": "log"},
        "latent_dim": {"min": 2, "max": 32, "type": "int"},
        "dropout": {"min": 0.0, "max": 0.3, "type": "float"},
    },
    "waf": {
        "C": {"min": 0.01, "max": 10.0, "type": "log"},
        "gamma": {"min": 0.001, "max": 1.0, "type": "log"},
        "n_estimators": {"min": 50, "max": 500, "type": "int"},
    },
    "resource": {
        "learning_rate": {"min": 0.001, "max": 0.3, "type": "log"},
        "depth": {"min": 4, "max": 10, "type": "int"},
        "l2_leaf_reg": {"min": 1.0, "max": 10.0, "type": "float"},
    },
    "bandit": {
        "epsilon": {"min": 0.01, "max": 0.5, "type": "float"},
        "alpha": {"min": 0.001, "max": 0.1, "type": "log"},
    },
}


# ── Drift Detector ──────────────────────────────────────────────────────────

class DriftDetector:
    """
    EWMA-based drift detection with adaptive threshold.

    Tracks a metric over time and signals when it deviates significantly
    from the rolling baseline. Uses exponentially weighted moving average
    with adaptive confidence bounds.
    """

    def __init__(self, alpha: float = 0.05, threshold_sigma: float = 3.0):
        self.alpha = alpha
        self.threshold_sigma = threshold_sigma
        self.ewma: Optional[float] = None
        self.ewmvar: Optional[float] = None
        self.n = 0
        self.alarms = 0

    def update(self, value: float) -> Tuple[bool, float]:
        """
        Update drift detector with new value.

        Returns:
            (is_drift, drift_score): Whether this value indicates drift,
            and the normalized drift magnitude (0-1).
        """
        self.n += 1

        if self.ewma is None:
            self.ewma = value
            self.ewmvar = 0.0
            return False, 0.0

        # EWMA update
        prev_ewma = self.ewma
        self.ewma = self.alpha * value + (1 - self.alpha) * self.ewma
        self.ewmvar = self.alpha * (value - prev_ewma) ** 2 + (1 - self.alpha) * self.ewmvar

        # Compute z-score
        std = math.sqrt(max(self.ewmvar, 1e-10))
        z_score = abs(value - self.ewma) / std

        if z_score > self.threshold_sigma:
            self.alarms += 1
            drift_score = min(1.0, (z_score - self.threshold_sigma) / self.threshold_sigma)
            return True, drift_score

        return False, float(z_score / self.threshold_sigma)


# ── Retraining Predictor (GRU) ──────────────────────────────────────────────

class RetrainingPredictor:
    """
    Lightweight recurrent predictor for retraining scheduling.

    Uses a single-layer GRU with 8 hidden units trained online.
    Predicts: (1) which model needs retraining, (2) how urgent it is.

    Architecture: input(5) -> GRU(8) -> Dense(5) -> softmax(model_logits)
    Trained online: each retraining event is a training signal.
    """

    def __init__(self, model_names: List[str], hidden_size: int = 8):
        self.model_names = model_names
        self.model_to_idx = {name: i for i, name in enumerate(model_names)}
        self.n_models = len(model_names)
        self.hidden_size = hidden_size

        # GRU weights: input(5) -> hidden(8)
        # Input: [latency_norm, accuracy, drift, retrain_recency, data_volume]
        input_size = 5

        # GRU cell weights (Xavier init)
        scale = math.sqrt(2.0 / (input_size + hidden_size))
        self.W_z = np.random.randn(hidden_size, input_size).astype(np.float32) * scale
        self.U_z = np.random.randn(hidden_size, hidden_size).astype(np.float32) * scale
        self.b_z = np.zeros(hidden_size, dtype=np.float32)

        self.W_r = np.random.randn(hidden_size, input_size).astype(np.float32) * scale
        self.U_r = np.random.randn(hidden_size, hidden_size).astype(np.float32) * scale
        self.b_r = np.zeros(hidden_size, dtype=np.float32)

        self.W_h = np.random.randn(hidden_size, input_size).astype(np.float32) * scale
        self.U_h = np.random.randn(hidden_size, hidden_size).astype(np.float32) * scale
        self.b_h = np.zeros(hidden_size, dtype=np.float32)

        # Output layer: hidden(8) -> logits(n_models)
        self.W_out = np.random.randn(self.n_models, hidden_size).astype(np.float32) * 0.01
        self.b_out = np.zeros(self.n_models, dtype=np.float32)

        # Hidden state
        self.h = np.zeros(hidden_size, dtype=np.float32)

        # Training history
        self.training_examples: List[Tuple[np.ndarray, int]] = []
        self.loss_history: List[float] = []

        # Learning rate
        self.lr = 0.001

    def forward(self, x: np.ndarray) -> Tuple[np.ndarray, np.ndarray]:
        """
        Forward pass through GRU.

        Args:
            x: Input vector (5,).

        Returns:
            (hidden_state, logits): GRU hidden state and output logits.
        """
        z = self._sigmoid(self.W_z @ x + self.U_z @ self.h + self.b_z)
        r = self._sigmoid(self.W_r @ x + self.U_r @ self.h + self.b_r)
        h_hat = np.tanh(self.W_h @ x + self.U_h @ (r * self.h) + self.b_h)
        self.h = (1 - z) * self.h + z * h_hat

        logits = self.W_out @ self.h + self.b_out
        return self.h, logits

    def predict(self, features: np.ndarray) -> Tuple[str, float, np.ndarray]:
        """
        Predict which model needs retraining.

        Args:
            features: Input feature vector (5,).

        Returns:
            (model_name, confidence, all_logits): Predicted model, confidence, and all logits.
        """
        _, logits = self.forward(features)
        probs = self._softmax(logits)
        best_idx = int(np.argmax(probs))
        return self.model_names[best_idx], float(probs[best_idx]), probs

    def train(self, features: np.ndarray, target_model: str):
        """
        Online training step.

        Args:
            features: Input feature vector (5,).
            target_model: Model that actually needed retraining.
        """
        if target_model not in self.model_to_idx:
            return

        target_idx = self.model_to_idx[target_model]
        target = np.zeros(self.n_models, dtype=np.float32)
        target[target_idx] = 1.0

        # Forward
        _, logits = self.forward(features)
        probs = self._softmax(logits)

        # Cross-entropy loss
        loss = -np.sum(target * np.log(probs + 1e-10))
        self.loss_history.append(float(loss))
        if len(self.loss_history) > 100:
            self.loss_history.pop(0)

        # Backward (gradient descent)
        d_logits = probs - target  # (n_models,)
        d_h = self.W_out.T @ d_logits  # (hidden,)

        # GRU backward (simplified for online learning)
        # Update output layer
        self.W_out -= self.lr * np.outer(d_logits, self.h)
        self.b_out -= self.lr * d_logits

        # Update GRU gates (approximate gradient)
        self.W_h -= self.lr * np.outer(d_h, features) * 0.1
        self.U_h -= self.lr * np.outer(d_h, self.h) * 0.1
        self.b_h -= self.lr * d_h * 0.1

        # Store example
        self.training_examples.append((features.copy(), target_idx))
        if len(self.training_examples) > 500:
            self.training_examples.pop(0)

    def get_loss(self) -> float:
        """Get average loss over recent history."""
        if not self.loss_history:
            return 0.0
        return float(np.mean(self.loss_history[-50:]))

    def reset_hidden(self):
        """Reset hidden state (call between independent sequences)."""
        self.h = np.zeros(self.hidden_size, dtype=np.float32)

    @staticmethod
    def _sigmoid(x: np.ndarray) -> np.ndarray:
        return 1.0 / (1.0 + np.exp(-np.clip(x, -20, 20)))

    @staticmethod
    def _softmax(x: np.ndarray) -> np.ndarray:
        e_x = np.exp(x - np.max(x))
        return e_x / (e_x.sum() + 1e-10)

    def to_dict(self) -> dict:
        return {
            "model_names": self.model_names,
            "hidden_size": self.hidden_size,
            "W_z": self.W_z.tolist(), "U_z": self.U_z.tolist(), "b_z": self.b_z.tolist(),
            "W_r": self.W_r.tolist(), "U_r": self.U_r.tolist(), "b_r": self.b_r.tolist(),
            "W_h": self.W_h.tolist(), "U_h": self.U_h.tolist(), "b_h": self.b_h.tolist(),
            "W_out": self.W_out.tolist(), "b_out": self.b_out.tolist(),
            "h": self.h.tolist(),
            "loss_history": self.loss_history[-100:],
        }

    @classmethod
    def from_dict(cls, data: dict) -> "RetrainingPredictor":
        pred = cls(data["model_names"], data["hidden_size"])
        pred.W_z = np.array(data["W_z"], dtype=np.float32)
        pred.U_z = np.array(data["U_z"], dtype=np.float32)
        pred.b_z = np.array(data["b_z"], dtype=np.float32)
        pred.W_r = np.array(data["W_r"], dtype=np.float32)
        pred.U_r = np.array(data["U_r"], dtype=np.float32)
        pred.b_r = np.array(data["b_r"], dtype=np.float32)
        pred.W_h = np.array(data["W_h"], dtype=np.float32)
        pred.U_h = np.array(data["U_h"], dtype=np.float32)
        pred.b_h = np.array(data["b_h"], dtype=np.float32)
        pred.W_out = np.array(data["W_out"], dtype=np.float32)
        pred.b_out = np.array(data["b_out"], dtype=np.float32)
        pred.h = np.array(data["h"], dtype=np.float32)
        pred.loss_history = data.get("loss_history", [])
        return pred


# ── Metalania Meta-Learner ──────────────────────────────────────────────────

class MetalaniaLearner:
    """
    Meta-learning layer that observes all sub-models optimizes their lifecycle.

    Components:
      - Per-model drift detectors (EWMA)
      - Retraining predictor (GRU)
      - Hyperparameter optimizer (population-based warm-start)
      - Model genealogy tracking

    Parameters:
        model_names: List of model names to manage.
        retrain_check_interval: Seconds between retraining checks.
        hp_population_size: Number of hyperparameter samples per optimization.
    """

    def __init__(
        self,
        model_names: Optional[List[str]] = None,
        retrain_check_interval: int = 60,
        hp_population_size: int = 20,
    ):
        self.model_names = model_names or list(PRIORITY_MAP.keys())
        self.retrain_check_interval = retrain_check_interval
        self.hp_population_size = hp_population_size

        # Adaptive interval tracking
        self._auto_interval = False
        self._base_interval = float(retrain_check_interval)
        self._current_interval = float(retrain_check_interval)
        self._drift_burst_window: List[float] = []  # timestamps of recent drift alarms
        self._last_interval_adjust = time.time()

        # Drift detectors per model per metric
        self.drift_detectors: Dict[str, Dict[str, DriftDetector]] = {
            name: {
                "latency": DriftDetector(),
                "accuracy": DriftDetector(threshold_sigma=2.5),
                "drift": DriftDetector(threshold_sigma=2.0),
            }
            for name in self.model_names
        }

        # Retraining predictor
        self.predictor = RetrainingPredictor(self.model_names)

        # Model genealogy: version tracking
        self.genealogy: Dict[str, List[dict]] = {
            name: [] for name in self.model_names
        }

        # Latest metrics
        self.latest_metrics: Dict[str, dict] = {}

        # Hyperparameter memory (best found so far)
        self.best_hps: Dict[str, dict] = {
            name: {} for name in self.model_names
        }

        # History of HP performance: {model_name: [(hyperparams_dict, accuracy_delta, timestamp)]}
        self._hp_performance: Dict[str, List[Tuple[dict, float, float]]] = {
            name: [] for name in self.model_names
        }

        # Last check time
        self.last_check = time.time()

        # Total checks
        self.check_count = 0

        logger.info(
            f"MetalaniaLearner initialized: "
            f"models={self.model_names}, check_interval={retrain_check_interval}s, "
            f"hp_population={hp_population_size}"
        )

    def observe_model(self, model_name: str, metrics: dict):
        """
        Feed observed metrics for a model.

        Expected metrics keys:
          - latency_ms: Inference latency in milliseconds
          - accuracy: Model accuracy (0.0-1.0)
          - drift_score: Data drift score (0.0-1.0)
          - data_volume: Number of training samples (optional)

        Returns:
            dict with drift status for each metric.
        """
        # Dynamically register drift detectors for unknown models
        if model_name not in self.drift_detectors:
            logger.info(f"Auto-registering drift detectors for model '{model_name}'")
            self.drift_detectors[model_name] = {
                "latency": DriftDetector(),
                "accuracy": DriftDetector(threshold_sigma=2.5),
                "drift": DriftDetector(threshold_sigma=2.0),
            }
            if model_name not in self.model_names:
                self.model_names.append(model_name)
            if model_name not in self.genealogy:
                self.genealogy[model_name] = []

        self.latest_metrics[model_name] = metrics

        drift_status = {}
        for metric_name, detector in self.drift_detectors[model_name].items():
            value = metrics.get(metric_name, 0.0)
            is_drift, score = detector.update(value)
            if is_drift:
                drift_status[metric_name] = {
                    "drift": True,
                    "score": round(score, 4),
                    "alarms": detector.alarms,
                }

        return drift_status

    def should_retrain(self, model_name: str) -> Tuple[bool, float]:
        """
        Check if a model needs retraining.

        Returns:
            (should_retrain, urgency): Whether retraining is needed and how urgent (0-1).
        """
        metrics = self.latest_metrics.get(model_name, {})

        # Factor 1: Accuracy drop
        accuracy = metrics.get("accuracy", 1.0)
        acc_urgency = max(0.0, 1.0 - accuracy)

        # Factor 2: Drift score
        drift = metrics.get("drift_score", 0.0)
        drift_urgency = min(1.0, drift * 5.0)

        # Factor 3: Consecutive drift alarms
        alarm_count = sum(
            d.alarms
            for d in self.drift_detectors.get(model_name, {}).values()
        )
        alarm_urgency = min(1.0, alarm_count / 10.0)

        # Factor 4: Time since last retrain
        genealogy = self.genealogy.get(model_name, [])
        if genealogy:
            last_retrain = genealogy[-1].get("timestamp", 0)
            hours_since = (time.time() - last_retrain) / 3600.0
            time_urgency = min(1.0, hours_since / 48.0)  # 48 hours = urgency 1.0
        else:
            time_urgency = 1.0  # Never retrained = urgent

        urgency = max(acc_urgency, drift_urgency, alarm_urgency, time_urgency)
        return urgency > 0.3, round(urgency, 4)

    def predict_next_retraining(self) -> Tuple[Optional[str], float]:
        """
        Predict which model needs retraining next.

        Uses GRU predictor on latest model features.

        Returns:
            (model_name, confidence): Predicted model and confidence.
        """
        # Build feature vector from latest metrics
        features = self._build_feature_vector()
        if features is None:
            return None, 0.0

        model_name, confidence, _ = self.predictor.predict(features)
        return model_name, confidence

    def suggest_hyperparams(self, model_name: str) -> dict:
        """
        Suggest optimal hyperparameters for a model.

        Uses population-based warm-start: returns best known params
        with some noise for exploration.
        """
        space = HYPERPARAMETER_SPACES.get(model_name)
        if space is None:
            return {}

        # Start from best known or default
        best = self.best_hps.get(model_name, {})
        if not best:
            best = self._sample_defaults(model_name, space)

        # Add population-based exploration noise
        suggestions = {}
        for hp_name, hp_config in space.items():
            value = best.get(hp_name, hp_config.get("default", 0.0))
            if hp_config["type"] == "float":
                noise = np.random.uniform(-0.1, 0.1) * value
                suggestions[hp_name] = max(hp_config["min"], min(hp_config["max"], value + noise))
            elif hp_config["type"] == "log":
                log_val = math.log(max(value, 1e-10))
                noise = np.random.uniform(-0.2, 0.2) * log_val
                exp_val = math.exp(log_val + noise)
                suggestions[hp_name] = max(hp_config["min"], min(hp_config["max"], exp_val))
            elif hp_config["type"] == "int":
                noise = np.random.randint(-2, 3)
                suggestions[hp_name] = max(hp_config["min"], min(hp_config["max"], int(value) + noise))
            else:
                suggestions[hp_name] = value

        logger.debug(f"Suggested hyperparams for '{model_name}': {suggestions}")
        return suggestions

    def record_retraining(self, model_name: str, hyperparams: dict, metrics_after: dict):
        """
        Record a retraining event in the genealogy.

        This trains the GRU predictor on what was needed
        and stores HP performance data for future auto-suggestions.

        Args:
            model_name: Which model was retrained.
            hyperparams: Hyperparameters used for retraining.
            metrics_after: Metrics after retraining (expects 'accuracy' key).
        """
        if model_name not in self.genealogy:
            return

        # Compute accuracy delta if we have previous metrics
        before_accuracy = self.latest_metrics.get(model_name, {}).get('accuracy', 0.0)
        after_accuracy = metrics_after.get('accuracy', 0.0)
        accuracy_delta = after_accuracy - before_accuracy

        # Record in genealogy
        entry = {
            "timestamp": time.time(),
            "hyperparams": hyperparams,
            "metrics_after": metrics_after,
            "accuracy_delta": round(accuracy_delta, 4),
            "version": len(self.genealogy[model_name]) + 1,
        }
        self.genealogy[model_name].append(entry)

        # Store HP performance for history mining
        self._hp_performance[model_name].append(
            (hyperparams.copy(), accuracy_delta, time.time())
        )
        # Keep last 50 entries per model
        if len(self._hp_performance[model_name]) > 50:
            self._hp_performance[model_name].pop(0)

        # Update best hyperparams based on history mining
        self._update_best_hps_from_history(model_name)

        # Train GRU predictor on this event
        features = self._build_feature_vector()
        if features is not None:
            self.predictor.train(features, model_name)

        logger.info(
            f"Retraining recorded for '{model_name}': "
            f"version={entry['version']}, acc_delta={accuracy_delta:+.3f}"
        )

    def _update_best_hps_from_history(self, model_name: str):
        """
        Mine genealogy and HP performance history to find the best HP config
        for a model. Updates self.best_hps[model_name] with the config that
        produced the highest average accuracy_delta.
        """
        history = self._hp_performance.get(model_name, [])
        if not history:
            return

        # Group by hyperparam config (use stringified version for comparison)
        config_groups: Dict[str, List[float]] = {}
        config_map: Dict[str, dict] = {}
        for hps, delta, _ in history:
            key = json.dumps(hps, sort_keys=True)
            if key not in config_groups:
                config_groups[key] = []
                config_map[key] = hps
            config_groups[key].append(delta)

        # Find config with highest average delta
        best_key = None
        best_avg = -float('inf')
        for key, deltas in config_groups.items():
            avg = sum(deltas) / len(deltas)
            if avg > best_avg and len(deltas) >= 1:
                best_avg = avg
                best_key = key

        if best_key and best_key in config_map:
            self.best_hps[model_name] = config_map[best_key].copy()
            logger.debug(
                f"Updated best_hps for '{model_name}' from history "
                f"(avg_delta={best_avg:.4f}, configs={len(config_groups)})"
            )

    def set_auto_interval(self, enabled: bool = True):
        """
        Enable adaptive check interval.

        When enabled, retrain_check_interval dynamically adjusts:
        - If drift alarms are frequent (>1 per 30s): interval shrinks down to 10s
        - If no alarms for 2+ cycles: interval grows up to 300s
        """
        self._auto_interval = enabled
        if enabled:
            self._current_interval = self._base_interval
            logger.info(f"Auto-interval enabled: base={self._base_interval:.0f}s")

    def _adjust_interval(self, now: float, drift_alarm_count: int):
        """Adjust check interval based on recent drift alarm frequency."""
        if not self._auto_interval:
            return

        # Track drift alarm timestamps in a rolling 120s window
        if drift_alarm_count > 0:
            for _ in range(drift_alarm_count):
                self._drift_burst_window.append(now)

        # Prune old entries
        cutoff = now - 120.0
        self._drift_burst_window = [t for t in self._drift_burst_window if t > cutoff]

        # Only adjust every 10s minimum
        if now - self._last_interval_adjust < 10.0:
            return
        self._last_interval_adjust = now

        alarms_per_min = len(self._drift_burst_window) * (60.0 / 120.0)

        if alarms_per_min >= 2.0:
            # Drifting fast: shrink interval
            self._current_interval = max(10.0, self._current_interval * 0.7)
        elif alarms_per_min <= 0.25:
            # Stable: grow interval
            self._current_interval = min(300.0, self._current_interval * 1.3)
        # else: hold steady

        self.retrain_check_interval = int(round(self._current_interval))

    def get_current_interval(self) -> int:
        """Get the current (possibly adaptive) check interval in seconds."""
        return self.retrain_check_interval

    def get_all_drift(self) -> Dict[str, dict]:
        """Get drift status for all models."""
        result = {}
        for model_name in self.model_names:
            drifts = {}
            for metric_name, detector in self.drift_detectors[model_name].items():
                if detector.alarms > 0:
                    drifts[metric_name] = {
                        "alarms": detector.alarms,
                        "ewma": round(detector.ewma, 4) if detector.ewma else None,
                    }
            if drifts:
                result[model_name] = drifts
        return result

    def get_status(self) -> dict:
        """Get full meta-learner status."""
        retrain_needs = {}
        for name in self.model_names:
            needs, urgency = self.should_retrain(name)
            if needs:
                retrain_needs[name] = urgency

        next_model, confidence = self.predict_next_retraining()

        return {
            "model_count": len(self.model_names),
            "check_count": self.check_count,
            "predictor_loss": round(self.predictor.get_loss(), 6),
            "drift_alarms": {
                name: sum(1 for d in dets.values() if d.alarms > 0)
                for name, dets in self.drift_detectors.items()
            },
            "retrain_needed": retrain_needs,
            "next_predicted": {
                "model": next_model,
                "confidence": round(confidence, 4),
            } if next_model else None,
            "genealogy_versions": {
                name: len(entries)
                for name, entries in self.genealogy.items()
            },
        }

    def run_check(self) -> Dict[str, Any]:
        """
        Run a full meta-learning check cycle.

        Called periodically (every ~60s by the orchestrator).

        Returns:
            dict with check results.
        """
        self.check_count += 1
        self.last_check = time.time()

        results = {"check": self.check_count, "retrain_needed": {}, "alarms": {}}

        # Check each model for retraining needs
        for model_name in self.model_names:
            needs, urgency = self.should_retrain(model_name)
            if needs:
                hps = self.suggest_hyperparams(model_name)
                results["retrain_needed"][model_name] = {
                    "urgency": urgency,
                    "suggested_hps": hps,
                }

        # Predict next retraining
        next_model, confidence = self.predict_next_retraining()
        results["next_predicted"] = {
            "model": next_model,
            "confidence": round(confidence, 4),
        }

        # Get all drift alarms
        results["alarms"] = self.get_all_drift()

        # Adaptive interval adjustment based on drift alarm frequency
        total_alarms = sum(
            len(metrics) for metrics in results["alarms"].values()
        )
        self._adjust_interval(time.time(), total_alarms)
        if self._auto_interval:
            results["current_interval"] = self.retrain_check_interval

        logger.debug(
            f"Metalania check {self.check_count}: "
            f"retrain={list(results['retrain_needed'].keys())}, "
            f"alarms={total_alarms}, interval={self.retrain_check_interval}s"
        )
        return results

    # ── Internal ─────────────────────────────────────────────────────────

    def _build_feature_vector(self) -> Optional[np.ndarray]:
        """Build feature vector for retraining predictor from latest metrics."""
        if not self.latest_metrics:
            return None

        features = np.zeros(5, dtype=np.float32)

        # Average normalized latency across models
        latencies = [
            m.get("latency_ms", 0)
            for m in self.latest_metrics.values()
        ]
        features[0] = min(1.0, np.mean(latencies) / 200.0) if latencies else 0.0

        # Average accuracy
        accuracies = [
            m.get("accuracy", 1.0)
            for m in self.latest_metrics.values()
        ]
        features[1] = float(np.mean(accuracies)) if accuracies else 1.0

        # Average drift
        drifts = [
            m.get("drift_score", 0)
            for m in self.latest_metrics.values()
        ]
        features[2] = float(np.mean(drifts)) if drifts else 0.0

        # Recency of last retrain (0 = just retrained, 1 = never)
        recencies = []
        for name in self.model_names:
            genealogy = self.genealogy.get(name, [])
            if genealogy:
                hours_since = (time.time() - genealogy[-1]["timestamp"]) / 3600.0
                recencies.append(min(1.0, hours_since / 48.0))
            else:
                recencies.append(1.0)
        features[3] = float(np.mean(recencies)) if recencies else 1.0

        # Data volume (normalized)
        volumes = [
            m.get("data_volume", 0)
            for m in self.latest_metrics.values()
        ]
        features[4] = min(1.0, np.mean(volumes) / 10000.0) if volumes else 0.0

        return features

    @staticmethod
    def _sample_defaults(model_name: str, space: dict) -> dict:
        """Sample default hyperparameters from space."""
        defaults = {}
        for hp_name, hp_config in space.items():
            if hp_config["type"] == "float":
                defaults[hp_name] = (hp_config["min"] + hp_config["max"]) / 2.0
            elif hp_config["type"] == "log":
                log_min = math.log(max(hp_config["min"], 1e-10))
                log_max = math.log(max(hp_config["max"], 1e-10))
                defaults[hp_name] = math.exp((log_min + log_max) / 2.0)
            elif hp_config["type"] == "int":
                defaults[hp_name] = (hp_config["min"] + hp_config["max"]) // 2
            else:
                defaults[hp_name] = hp_config.get("default", 0.0)
        return defaults

    def to_dict(self) -> dict:
        return {
            "model_names": self.model_names,
            "check_count": self.check_count,
            "last_check": self.last_check,
            "best_hps": self.best_hps,
            "genealogy": self.genealogy,
            "predictor": self.predictor.to_dict(),
        }

    @classmethod
    def from_dict(cls, data: dict) -> "MetalaniaLearner":
        learner = cls(
            model_names=data.get("model_names"),
            retrain_check_interval=data.get("retrain_check_interval", 60),
            hp_population_size=data.get("hp_population_size", 20),
        )
        learner.check_count = data.get("check_count", 0)
        learner.last_check = data.get("last_check", 0)
        learner.best_hps = data.get("best_hps", {})
        learner.genealogy = data.get("genealogy", {})
        if "predictor" in data:
            learner.predictor = RetrainingPredictor.from_dict(data["predictor"])
        return learner
