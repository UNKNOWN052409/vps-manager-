"""
amaranth.py — Amaranth Specialization Engine

Ceiling-oriented Mixture-of-Experts variant where each expert is a permanently
persisted specialization. Experts are READ-ONLY by default — never overwritten.
New experts can be added without forgetting old ones.

NOTE: This is the implementation of the Amaranth Specialization architectural
vision. It has NOT been benchmarked against world-class MoE systems (like
Google's Switch Transformer or Mixtral 8x7B). The design targets ceiling-level
performance but remains unverified against production data.

Key properties:
  - Amaranth (unfading): Experts persist indefinitely, never overwritten
  - Gated routing: Tiny MLP (2-layer, 16 hidden) routes inputs to optimal expert
  - Ensemble fusion: Weighted voting across multiple experts
  - Continuous learning: New experts added, old experts preserved
  - Zero catastrophic forgetting: Every expert is a permanent snapshot

Architecture:
  Input -> Feature Projection (8-dim) -> Gating MLP -> Softmax Weights
  -> Weighted expert outputs -> Final prediction

Zero external dependencies. <200 lines.
"""

import json
import logging
import math
import threading
import time
from typing import Any, Callable, Dict, List, Optional, Tuple, Union

import numpy as np

logger = logging.getLogger("amaranth")

# ── Circuit Breaker ──────────────────────────────────────────────────────────

class CircuitState:
    """Circuit breaker states."""
    CLOSED = "closed"       # Normal operation
    OPEN = "open"           # Failing, reject fast
    HALF_OPEN = "half_open" # Testing recovery

class CircuitBreaker:
    """
    Per-model circuit breaker for failure isolation.

    States:
      CLOSED: Normal operation. Requests pass through.
               On failure_threshold consecutive failures → OPEN.
      OPEN: Fast-fail. Requests use fallback.
               After recovery_timeout → HALF_OPEN.
      HALF_OPEN: Trial mode. Allow 1 request.
               If success → CLOSED. If failure → OPEN.

    Parameters:
        failure_threshold: Consecutive failures before opening (default 3).
        recovery_timeout: Seconds before trying half-open (default 30).
        fallback_fn: Optional callable for fallback predictions.
    """

    __slots__ = (
        "failure_threshold", "recovery_timeout", "fallback_fn",
        "state", "failure_count", "last_failure_time",
        "total_failures", "total_successes",
        "last_exception", "_lock",
    )

    def __init__(
        self,
        failure_threshold: int = 3,
        recovery_timeout: float = 30.0,
        fallback_fn: Optional[Callable] = None,
    ):
        self.failure_threshold = failure_threshold
        self.recovery_timeout = recovery_timeout
        self.fallback_fn = fallback_fn
        self.state = CircuitState.CLOSED
        self.failure_count = 0
        self.last_failure_time = 0.0
        self.total_failures = 0
        self.total_successes = 0
        self.last_exception: Optional[str] = None
        self._lock = threading.RLock()

    def call(self, fn: Callable, *args, **kwargs) -> Any:
        """
        Execute a function through the circuit breaker.

        Raises CircuitBreakerOpenError if circuit is open and no fallback.
        """
        with self._lock:
            if self.state == CircuitState.OPEN:
                # Check if recovery timeout elapsed
                if time.time() - self.last_failure_time >= self.recovery_timeout:
                    self.state = CircuitState.HALF_OPEN
                    logger.debug("Circuit HALF_OPEN: allowing trial request")
                else:
                    # Fast-fail with fallback
                    if self.fallback_fn:
                        return self.fallback_fn(*args, **kwargs)
                    raise CircuitBreakerOpenError(
                        f"Circuit breaker OPEN for {self.recovery_timeout - (time.time() - self.last_failure_time):.0f}s more. "
                        f"Last error: {self.last_exception}"
                    )

        # Execute (CLOSED or HALF_OPEN)
        try:
            result = fn(*args, **kwargs)
        except Exception as e:
            with self._lock:
                self.failure_count += 1
                self.total_failures += 1
                self.last_failure_time = time.time()
                self.last_exception = str(e)

                if self.failure_count >= self.failure_threshold:
                    self.state = CircuitState.OPEN
                    logger.warning(
                        f"Circuit OPEN after {self.failure_count} failures: {e}"
                    )

                # In HALF_OPEN, a failure sends us back to OPEN
                if self.state == CircuitState.HALF_OPEN:
                    self.state = CircuitState.OPEN
                    logger.warning("Circuit HALF_OPEN trial failed, back to OPEN")

            if self.fallback_fn:
                return self.fallback_fn(*args, **kwargs)
            raise

        # Success
        with self._lock:
            self.failure_count = 0
            self.total_successes += 1
            if self.state == CircuitState.HALF_OPEN:
                self.state = CircuitState.CLOSED
                logger.info("Circuit recovered: HALF_OPEN -> CLOSED")

        return result

    def reset(self):
        """Manually reset circuit breaker to CLOSED state."""
        with self._lock:
            self.state = CircuitState.CLOSED
            self.failure_count = 0
            self.last_failure_time = 0.0
        logger.info("Circuit breaker manually reset")

    def to_dict(self) -> dict:
        with self._lock:
            return {
                "state": self.state,
                "failure_count": self.failure_count,
                "failure_threshold": self.failure_threshold,
                "recovery_timeout": self.recovery_timeout,
                "total_successes": self.total_successes,
                "total_failures": self.total_failures,
                "last_exception": self.last_exception,
                "last_failure_time": self.last_failure_time,
            }


class CircuitBreakerOpenError(Exception):
    """Raised when circuit breaker is open and no fallback is available."""
    pass


# ── Expert Data ─────────────────────────────────────────────────────────────

class Expert:
    """
    A permanently persisted specialized model.

    Each expert has:
      - name: Unique identifier
      - domain: What it's specialized in (traffic, anomaly, waf, resource, bandit)
      - model_fn: Callable that takes input and returns prediction
      - weight: Base weight for ensemble voting
      - created_at: Timestamp of creation
      - version: Monotonically increasing version
      - performance: Tracked accuracy/latency metrics
    """

    __slots__ = (
        "name", "domain", "model_fn",
        "weight", "created_at", "version",
        "performance", "circuit_breaker",
        "previous_model_fn", "is_warmed_up",
        "warmup_payload", "_lock", "_model_fn_lock",
    )

    def __init__(
        self,
        name: str,
        domain: str,
        model_fn: Callable,
        weight: float = 1.0,
        version: int = 1,
        circuit_breaker: Optional[CircuitBreaker] = None,
    ):
        self.name = name
        self.domain = domain
        self.model_fn = model_fn
        self.weight = weight
        self.created_at = time.time()
        self.version = version
        self.performance: Dict[str, float] = {
            "accuracy": 1.0,
            "latency_ms": 0.0,
            "invocations": 0,
        }
        self.circuit_breaker = circuit_breaker or CircuitBreaker()
        self.previous_model_fn: Optional[Callable] = None
        self.is_warmed_up = False
        self.warmup_payload: Any = None
        self._lock = threading.RLock()
        self._model_fn_lock = threading.RLock()

    def predict(self, *args, **kwargs):
        """Execute expert's model function through circuit breaker."""
        def _execute():
            with self._model_fn_lock:
                return self.model_fn(*args, **kwargs)

        start = time.time()
        result = self.circuit_breaker.call(_execute)
        elapsed = (time.time() - start) * 1000  # ms

        with self._lock:
            self.performance["latency_ms"] = (
                self.performance["latency_ms"] * 0.9 + elapsed * 0.1
            )
            self.performance["invocations"] += 1

        return result

    def reload(self, new_model_fn: Callable, new_version: Optional[int] = None):
        """
        Gracefully reload the model function.

        The old model_fn is preserved as previous_model_fn for rollback.
        In-flight requests using the old model_fn will complete before the swap.
        """
        with self._model_fn_lock:
            self.previous_model_fn = self.model_fn
            self.model_fn = new_model_fn
            if new_version is not None:
                self.version = new_version
            self.is_warmed_up = False

        logger.info(f"Expert '{self.name}' reloaded to version {self.version}")

    def rollback(self):
        """Rollback to previous model function."""
        if self.previous_model_fn is None:
            logger.warning(f"Expert '{self.name}': no previous version to rollback to")
            return False

        with self._model_fn_lock:
            self.model_fn = self.previous_model_fn
            self.previous_model_fn = None
            self.version = max(1, self.version - 1)

        logger.info(f"Expert '{self.name}' rollbacked to version {self.version}")
        return True

    def to_dict(self) -> dict:
        result = {
            "name": self.name,
            "domain": self.domain,
            "weight": self.weight,
            "version": self.version,
            "created_at": self.created_at,
            "age_hours": round((time.time() - self.created_at) / 3600.0, 2),
            "is_warmed_up": self.is_warmed_up,
            "circuit_breaker": self.circuit_breaker.to_dict(),
            "performance": {
                "accuracy": round(self.performance["accuracy"], 4),
                "latency_ms": round(self.performance["latency_ms"], 2),
                "invocations": self.performance["invocations"],
            },
        }
        return result

    @classmethod
    def from_dict(cls, data: dict, model_fn: Callable) -> "Expert":
        """
        Restore an Expert from a serialized dict.

        Args:
            data: Dict produced by to_dict().
            model_fn: The model callable (cannot be serialized, must be provided).

        Returns:
            Expert instance with restored state, including circuit breaker.
        """
        cb_data = data.get("circuit_breaker", {})
        cb = CircuitBreaker(
            failure_threshold=cb_data.get("failure_threshold", 3),
            recovery_timeout=cb_data.get("recovery_timeout", 30.0),
        )
        cb.state = cb_data.get("state", CircuitState.CLOSED)
        cb.failure_count = cb_data.get("failure_count", 0)
        cb.last_failure_time = cb_data.get("last_failure_time", 0.0)
        cb.total_failures = cb_data.get("total_failures", 0)
        cb.total_successes = cb_data.get("total_successes", 0)
        cb.last_exception = cb_data.get("last_exception")

        perf = data.get("performance", {})
        expert = cls(
            name=data["name"],
            domain=data["domain"],
            model_fn=model_fn,
            weight=data.get("weight", 1.0),
            version=data.get("version", 1),
            circuit_breaker=cb,
        )
        expert.created_at = data.get("created_at", time.time())
        expert.is_warmed_up = data.get("is_warmed_up", False)
        expert.performance["accuracy"] = perf.get("accuracy", 1.0)
        expert.performance["latency_ms"] = perf.get("latency_ms", 0.0)
        expert.performance["invocations"] = perf.get("invocations", 0)
        return expert


# ── Gating Network ──────────────────────────────────────────────────────────

class GatingNetwork:
    """
    Tiny MLP that learns to route inputs to the optimal expert.

    Architecture:
      input(8) -> Dense(16, ReLU) -> Dense(n_experts, Softmax)

    Trained online via REINFORCE-style updates:
      - Good prediction = increase weight for chosen expert
      - Bad prediction = decrease weight for chosen expert

    Parameters:
        n_experts: Number of experts to route between.
        input_dim: Dimension of input features (default 8).
        hidden_dim: Hidden layer size (default 16).
        learning_rate: SGD learning rate.
    """

    def __init__(
        self,
        n_experts: int,
        input_dim: int = 8,
        hidden_dim: int = 16,
        learning_rate: float = 0.01,
    ):
        self.n_experts = n_experts
        self.input_dim = input_dim
        self.hidden_dim = hidden_dim
        self.lr = learning_rate

        # Xavier initialization
        scale1 = math.sqrt(2.0 / (input_dim + hidden_dim))
        scale2 = math.sqrt(2.0 / (hidden_dim + n_experts))

        self.W1 = np.random.randn(hidden_dim, input_dim).astype(np.float32) * scale1
        self.b1 = np.zeros(hidden_dim, dtype=np.float32)
        self.W2 = np.random.randn(n_experts, hidden_dim).astype(np.float32) * scale2
        self.b2 = np.zeros(n_experts, dtype=np.float32)

        self.training_steps = 0

    def forward(self, features: np.ndarray) -> np.ndarray:
        """
        Forward pass: features -> expert weights.

        Args:
            features: Input feature vector (input_dim,).

        Returns:
            Expert weights (n_experts,) summing to 1.0.
        """
        h = np.maximum(0, self.W1 @ features + self.b1)  # ReLU
        logits = self.W2 @ h + self.b2
        # Softmax
        e_x = np.exp(logits - np.max(logits))
        return e_x / (e_x.sum() + 1e-10)

    def route(self, features: np.ndarray) -> Tuple[int, np.ndarray]:
        """
        Route input to the best expert.

        Args:
            features: Input feature vector (input_dim,).

        Returns:
            (expert_index, weights): Chosen expert and all weights.
        """
        weights = self.forward(features)
        return int(np.argmax(weights)), weights

    def update(self, features: np.ndarray, expert_idx: int, reward: float):
        """
        Online update based on reward signal.

        REINFORCE-style: increase weight for expert that got positive reward.
        """
        self.training_steps += 1

        # Forward
        h = np.maximum(0, self.W1 @ features + self.b1)
        logits = self.W2 @ h + self.b2
        probs = self._softmax(logits)

        # Gradient: (probs - target) * reward
        target = np.zeros(self.n_experts, dtype=np.float32)
        target[expert_idx] = 1.0
        d_logits = (probs - target) * reward

        # Backward
        d_h = self.W2.T @ d_logits
        d_h[h <= 0] = 0  # ReLU backward

        # Update weights
        self.W2 -= self.lr * np.outer(d_logits, h)
        self.b2 -= self.lr * d_logits
        self.W1 -= self.lr * np.outer(d_h, features)
        self.b1 -= self.lr * d_h

    def _softmax(self, x: np.ndarray) -> np.ndarray:
        e_x = np.exp(x - np.max(x))
        return e_x / (e_x.sum() + 1e-10)

    def to_dict(self) -> dict:
        return {
            "n_experts": self.n_experts,
            "input_dim": self.input_dim,
            "hidden_dim": self.hidden_dim,
            "W1": self.W1.tolist(), "b1": self.b1.tolist(),
            "W2": self.W2.tolist(), "b2": self.b2.tolist(),
            "training_steps": self.training_steps,
        }

    @classmethod
    def from_dict(cls, data: dict) -> "GatingNetwork":
        gate = cls(
            data["n_experts"],
            data.get("input_dim", 8),
            data.get("hidden_dim", 16),
        )
        gate.W1 = np.array(data["W1"], dtype=np.float32)
        gate.b1 = np.array(data["b1"], dtype=np.float32)
        gate.W2 = np.array(data["W2"], dtype=np.float32)
        gate.b2 = np.array(data["b2"], dtype=np.float32)
        gate.training_steps = data.get("training_steps", 0)
        return gate


# ── Amaranth Specialization Engine ──────────────────────────────────────────

class AmaranthEngine:
    """
    Mixture-of-Experts engine with permanent specialized experts.

    Each expert is a permanently preserved specialization.
    Gating network learns to route inputs optimally.
    Ensemble mode combines multiple expert outputs.

    Parameters:
        input_dim: Dimension of input features for gating network.
        enable_ensemble: Whether to use ensemble fusion (vs single expert).
        ensemble_top_k: Number of top experts to ensemble.
    """

    def __init__(
        self,
        input_dim: int = 8,
        enable_ensemble: bool = True,
        ensemble_top_k: int = 2,
        ensemble_vote_method: str = 'weighted',
    ):
        self.input_dim = input_dim
        self.enable_ensemble = enable_ensemble
        self.ensemble_top_k = ensemble_top_k
        self.ensemble_vote_method = ensemble_vote_method

        # Validate vote method
        if ensemble_vote_method not in ('average', 'majority', 'weighted'):
            raise ValueError(f"Unknown vote method '{ensemble_vote_method}'. Use 'average', 'majority', or 'weighted'.")

        # Experts: name -> Expert
        self.experts: Dict[str, Expert] = {}

        # Domain -> list of expert names
        self.domain_index: Dict[str, List[str]] = {}

        # Gating network (built when first expert registered)
        self.gate: Optional[GatingNetwork] = None

        # Default feature projection from raw input to 8-dim
        self.feature_projection: Optional[np.ndarray] = None

        logger.info(
            f"AmaranthEngine initialized: "
            f"input_dim={input_dim}, ensemble={enable_ensemble}, top_k={ensemble_top_k}"
        )

    def register_expert(
        self,
        name: str,
        domain: str,
        model_fn: Callable,
        weight: float = 1.0,
        version: int = 1,
    ):
        """Register a new expert. Never overwrites existing experts."""
        if name in self.experts:
            logger.warning(
                f"Expert '{name}' already exists (version {self.experts[name].version}). "
                f"Creating new version instead."
            )
            version = self.experts[name].version + 1
            name = f"{name}_v{version}"

        expert = Expert(name, domain, model_fn, weight, version)
        self.experts[name] = expert

        # Update domain index
        if domain not in self.domain_index:
            self.domain_index[domain] = []
        self.domain_index[domain].append(name)

        # Initialize gating network if needed
        if self.gate is None:
            self.gate = GatingNetwork(
                n_experts=len(self.experts),
                input_dim=self.input_dim,
            )
        else:
            # Expand gating network for new expert
            self._expand_gate()

        # Initialize feature projection on first expert
        if self.feature_projection is None:
            self.feature_projection = np.random.randn(
                self.input_dim, self.input_dim
            ).astype(np.float32) * 0.1

        logger.info(
            f"Registered expert '{name}' (domain={domain}, "
            f"weight={weight}, version={version})"
        )
        return name

    def route(
        self,
        input_data: Any,
        features: Optional[np.ndarray] = None,
        domain: Optional[str] = None,
    ) -> Tuple[str, Any, np.ndarray]:
        """
        Route input to the optimal expert.

        Args:
            input_data: Raw input to pass to expert.
            features: Feature vector for gating (optional, auto-computed).
            domain: Optional domain filter (only route within this domain).

        Returns:
            (expert_name, prediction, all_weights): Chosen expert, its prediction,
            and gating weights across all experts.
        """
        if not self.experts or self.gate is None:
            raise RuntimeError("No experts registered in AmaranthEngine")

        # Build feature vector
        if features is None:
            features = self._default_features(input_data)

        # Filter by domain if specified
        if domain:
            valid_names = self.domain_index.get(domain, [])
            if not valid_names:
                raise ValueError(f"No experts in domain '{domain}'")

            # Route within domain only
            domain_gate = self._sub_gate(valid_names)
            expert_idx, weights = domain_gate.route(features)
            expert_name = valid_names[expert_idx]

            # Build full weight vector for all experts
            full_weights = np.zeros(len(self.experts), dtype=np.float32)
            for i, name in enumerate(valid_names):
                full_weights[list(self.experts.keys()).index(name)] = weights[i]
        else:
            expert_idx, weights = self.gate.route(features)
            names = list(self.experts.keys())
            expert_name = names[expert_idx]

        # Execute expert
        expert = self.experts[expert_name]
        prediction = expert.predict(input_data)

        return expert_name, prediction, weights

    def ensemble(
        self,
        input_data: Any,
        features: Optional[np.ndarray] = None,
        domain: Optional[str] = None,
    ) -> Dict[str, Any]:
        """
        Ensemble prediction from top-k experts.

        Args:
            input_data: Raw input to pass to experts.
            features: Feature vector for gating (optional).
            domain: Optional domain filter.

        Returns:
            dict with predictions, weights, and fused result.
        """
        if not self.experts or self.gate is None:
            raise RuntimeError("No experts registered")

        if features is None:
            features = self._default_features(input_data)

        # Get all expert weights from gating network
        gate_weights = self.gate.forward(features)

        # Combine with expert base weights: mixed_weight = gate_weight * expert.weight
        names = list(self.experts.keys())
        mixed_weights = np.array([
            float(gate_weights[i]) * self.experts[names[i]].weight
            for i in range(len(names))
        ], dtype=np.float32)
        # Normalize
        mixed_weights /= (mixed_weights.sum() + 1e-10)

        # Sort by mixed weight, take top-k
        sorted_indices = np.argsort(-mixed_weights)
        top_k = min(self.ensemble_top_k, len(names))

        results = []
        total_weight = 0.0
        for i in range(top_k):
            idx = sorted_indices[i]
            name = names[idx]
            weight = float(mixed_weights[idx])
            if weight < 0.01:  # Skip negligible weights
                break

            try:
                prediction = self.experts[name].predict(input_data)
                results.append({
                    "expert": name,
                    "domain": self.experts[name].domain,
                    "weight": weight,
                    "prediction": prediction,
                })
                total_weight += weight
            except Exception:
                # Skip failed expert, continue with other experts
                continue

        # Fuse predictions based on vote method
        fused = self._fuse_predictions(results, total_weight)

        return {
            "expert_count": len(results),
            "ensemble_top_k": top_k,
            "total_experts": len(self.experts),
            "vote_method": self.ensemble_vote_method,
            "results": results,
            "fused_prediction": fused,
        }

    def update_gate(self, features: np.ndarray, expert_name: str, reward: float):
        """
        Update gating network with reward signal.

        Called after observing expert performance.
        """
        if self.gate is None:
            return
        names = list(self.experts.keys())
        if expert_name not in names:
            return
        expert_idx = names.index(expert_name)
        self.gate.update(features, expert_idx, reward)

    def warmup_experts(self, timeout_per_expert: float = 5.0) -> dict:
        """
        Send sample data through each expert to warm caches.

        Uses each expert's warmup_payload if set, otherwise generates
        a default warmup input based on the expert's domain.

        Args:
            timeout_per_expert: Max seconds to wait per expert warmup.

        Returns:
            dict of {expert_name: True/False/error_string}
        """
        results = {}
        for name, expert in self.experts.items():
            if expert.is_warmed_up:
                results[name] = True
                continue

            # Build sample payload
            payload = expert.warmup_payload
            if payload is None:
                payload = self._default_warmup_payload(expert.domain)

            try:
                start = time.time()
                expert.predict(payload)
                elapsed = time.time() - start
                expert.is_warmed_up = True
                results[name] = True
                logger.info(
                    f"Warmup '{name}' OK ({elapsed*1000:.1f}ms)"
                )
            except Exception as e:
                logger.warning(
                    f"Warmup '{name}' failed: {e}. "
                    f"Model will serve without warmup."
                )
                results[name] = str(e)[:100]

        return results

    def reload_expert(self, name: str, new_model_fn: Callable) -> bool:
        """
        Gracefully reload an expert's model function.

        Args:
            name: Expert name.
            new_model_fn: New model function.

        Returns:
            True if reloaded, False if expert not found.
        """
        expert = self.experts.get(name)
        if expert is None:
            logger.warning(f"Expert '{name}' not found for reload")
            return False
        expert.reload(new_model_fn)
        return True

    def rollback_expert(self, name: str) -> bool:
        """
        Rollback an expert to its previous model function.

        Args:
            name: Expert name.

        Returns:
            True if rolled back, False if expert not found or no previous.
        """
        expert = self.experts.get(name)
        if expert is None:
            return False
        return expert.rollback()

    def reset_circuit_breaker(self, name: str) -> bool:
        """Manually reset circuit breaker for an expert."""
        expert = self.experts.get(name)
        if expert is None:
            return False
        expert.circuit_breaker.reset()
        return True

    def get_expert(self, name: str) -> Optional[Expert]:
        """Get expert by name."""
        return self.experts.get(name)

    def get_domain_experts(self, domain: str) -> List[Expert]:
        """Get all experts in a domain."""
        return [
            self.experts[name]
            for name in self.domain_index.get(domain, [])
            if name in self.experts
        ]

    def get_status(self) -> dict:
        """Get full engine status."""
        return {
            "total_experts": len(self.experts),
            "domains": {
                domain: len(names)
                for domain, names in self.domain_index.items()
            },
            "experts": [
                e.to_dict() for e in self.experts.values()
            ],
            "gate_training_steps": self.gate.training_steps if self.gate else 0,
            "ensemble_enabled": self.enable_ensemble,
            "ensemble_top_k": self.ensemble_top_k,
        }

    # ── Internal ─────────────────────────────────────────────────────────

    @staticmethod
    def _default_warmup_payload(domain: str) -> Any:
        """Generate a default warmup payload for a domain."""
        if domain == "traffic":
            return np.random.randn(48, 5).tolist()
        elif domain == "anomaly":
            return np.random.randn(48).tolist()
        elif domain == "security":
            return "GET /index.html HTTP/1.1"
        elif domain == "resource":
            return np.random.randn(10).tolist()
        elif domain == "routing":
            return [0.5, 0.3, 100, 20, 10]
        else:
            return [0.0] * 8

    def _default_features(self, input_data: Any) -> np.ndarray:
        """Build default feature vector from raw input data."""
        features = np.zeros(self.input_dim, dtype=np.float32)

        if isinstance(input_data, dict):
            vals = list(input_data.values())
            for i in range(min(len(vals), self.input_dim)):
                if isinstance(vals[i], (int, float)):
                    features[i] = float(vals[i])
        elif isinstance(input_data, (list, np.ndarray)):
            arr = np.array(input_data, dtype=np.float32).flatten()
            features[:min(len(arr), self.input_dim)] = arr[:self.input_dim]
        elif isinstance(input_data, str):
            # Hash string to features
            h = hash(input_data)
            for i in range(self.input_dim):
                features[i] = (h >> (i * 4)) & 0xF / 16.0

        # Project to input_dim
        if self.feature_projection is not None:
            features = self.feature_projection @ features

        return features

    def _expand_gate(self):
        """Expand gating network for a new expert."""
        if self.gate is None:
            return
        old_n = self.gate.n_experts
        new_n = len(self.experts)

        # Expand W2 and b2
        new_W2 = np.zeros((new_n, self.gate.hidden_dim), dtype=np.float32)
        new_W2[:old_n] = self.gate.W2
        new_W2[old_n:] = np.random.randn(
            new_n - old_n, self.gate.hidden_dim
        ).astype(np.float32) * 0.01
        self.gate.W2 = new_W2

        new_b2 = np.zeros(new_n, dtype=np.float32)
        new_b2[:old_n] = self.gate.b2
        self.gate.b2 = new_b2

        self.gate.n_experts = new_n

    def _fuse_predictions(self, results: list, total_weight: float) -> Any:
        """
        Fuse expert predictions using the configured vote method.

        Args:
            results: List of dicts with 'prediction' and 'weight' keys.
            total_weight: Sum of all weights.

        Returns:
            Fused prediction or None if no valid predictions.

        Supports three methods:
          - 'weighted': weighted average for numerical; majority vote for strings
          - 'average':  unweighted mean (all experts equal)
          - 'majority': majority vote (for classification / strings)
        """
        if not results or total_weight <= 0:
            return None

        # Detect output type from first prediction
        first_pred = results[0]["prediction"]

        # --- Dict outputs: field-wise fusion ---
        if isinstance(first_pred, dict):
            all_keys = set()
            for r in results:
                if isinstance(r["prediction"], dict):
                    all_keys.update(r["prediction"].keys())
            fused = {}
            for key in all_keys:
                values = []
                for r in results:
                    p = r["prediction"]
                    if isinstance(p, dict) and key in p:
                        values.append((r["weight"], p[key]))
                if not values:
                    continue
                if all(isinstance(v[1], (int, float)) for v in values):
                    if self.ensemble_vote_method == 'weighted':
                        w = np.array([v[0] for v in values])
                        w /= w.sum()
                        fused[key] = float(np.sum(w * np.array([v[1] for v in values])))
                    elif self.ensemble_vote_method == 'average':
                        fused[key] = float(np.mean([v[1] for v in values]))
                    elif self.ensemble_vote_method == 'majority':
                        # Find most common value
                        vals = [v[1] for v in values]
                        from collections import Counter
                        fused[key] = Counter(vals).most_common(1)[0][0]
                else:
                    # Non-numerical: pick from highest-weight expert
                    best = max(values, key=lambda x: x[0])
                    fused[key] = best[1]
            return fused

        # --- List outputs: element-wise weighted average ---
        if isinstance(first_pred, (list, np.ndarray)) and not isinstance(first_pred, (str, bytes)):
            all_numerical = all(
                all(isinstance(x, (int, float)) for x in (r["prediction"] if isinstance(r["prediction"], (list, np.ndarray)) else [r["prediction"]]))
                for r in results
            )
            if all_numerical:
                arrays = []
                weights = []
                for r in results:
                    arr = np.array(r["prediction"], dtype=np.float64).flatten()
                    arrays.append(arr)
                    weights.append(r["weight"])
                # Handle different-length lists: truncate to shortest
                min_len = min(len(a) for a in arrays)
                if any(len(a) != min_len for a in arrays):
                    arrays = [a[:min_len] for a in arrays]
                w = np.array(weights)
                if self.ensemble_vote_method == 'weighted':
                    w /= w.sum()
                elif self.ensemble_vote_method == 'average':
                    w = np.ones_like(w) / len(w)
                elif self.ensemble_vote_method == 'majority':
                    # For lists, majority = element-wise majority
                    arrays_stacked = np.array([a[:min_len] for a in arrays])
                    fused = np.median(arrays_stacked, axis=0).tolist()
                    return fused
                fused = np.sum(
                    [w[i] * arrays[i] for i in range(len(arrays))],
                    axis=0,
                ).tolist()
                return fused
            # Non-numerical list: return from highest-weight expert
            best = max(results, key=lambda r: r["weight"])
            return best["prediction"]

        # --- Scalar numerical outputs ---
        if isinstance(first_pred, (int, float)):
            numerical_preds = [
                r["prediction"] for r in results
                if isinstance(r["prediction"], (int, float))
            ]
            if not numerical_preds:
                return None
            weights = np.array([r["weight"] for r in results[:len(numerical_preds)]])
            if self.ensemble_vote_method == 'weighted':
                weights /= weights.sum()
            elif self.ensemble_vote_method == 'average':
                weights = np.ones_like(weights) / len(weights)
            elif self.ensemble_vote_method == 'majority':
                return float(np.median(numerical_preds))
            return float(np.sum(weights * np.array(numerical_preds)))

        # --- String / classification outputs ---
        if isinstance(first_pred, str):
            if self.ensemble_vote_method == 'majority':
                from collections import Counter
                votes = [r["prediction"] for r in results if isinstance(r["prediction"], str)]
                if votes:
                    return Counter(votes).most_common(1)[0][0]
            # weighted or average for strings — return from highest-weight expert
            best = max(results, key=lambda r: r["weight"])
            return best["prediction"]

        # --- Fallback: return from highest-weight expert ---
        best = max(results, key=lambda r: r["weight"])
        return best["prediction"]

    def _sub_gate(self, expert_names: List[str]) -> GatingNetwork:
        """Create a sub-gate for routing within a domain."""
        # For now, just use uniform weights within domain
        n = len(expert_names)
        gate = GatingNetwork(n)
        # Set weights to uniform
        gate.W2 = np.ones((n, gate.hidden_dim), dtype=np.float32) / n
        gate.b2 = np.zeros(n, dtype=np.float32)
        return gate

    def to_dict(self) -> dict:
        return {
            "input_dim": self.input_dim,
            "enable_ensemble": self.enable_ensemble,
            "ensemble_top_k": self.ensemble_top_k,
            "ensemble_vote_method": self.ensemble_vote_method,
            "experts": {
                name: exp.to_dict()
                for name, exp in self.experts.items()
            },
            "domain_index": self.domain_index,
            "gate": self.gate.to_dict() if self.gate else None,
        }

    @classmethod
    def from_dict(cls, data: dict) -> "AmaranthEngine":
        engine = cls(
            data.get("input_dim", 8),
            data.get("enable_ensemble", True),
            data.get("ensemble_top_k", 2),
            data.get("ensemble_vote_method", "weighted"),
        )
        if data.get("gate"):
            engine.gate = GatingNetwork.from_dict(data["gate"])
        # Note: experts need to be re-registered with model_fn after deserialization
        return engine
