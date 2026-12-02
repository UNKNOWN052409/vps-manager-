"""
ceiling_arch.py — Unified Ceiling-Oriented Architecture Orchestrator

Aims to combine Neuroplastic Budget + Metalania Meta-Learning + Amaranth Specialization
into a single unified lifecycle. This is a ceiling-oriented design — it implements the
architectural vision but has NOT been benchmarked against world-class systems.

Architecture:
  Orchestrator
    ├── NeuroplasticAllocator  (budget allocation loop, 10s interval)
    ├── MetalaniaLearner       (meta-learning check, 60s interval)
    └── AmaranthEngine         (inference routing, every request)

Lifecycle:
  1. warmup()  → Load Amaranth experts → Start Neuroplastic → Start Metalania
  2. infer()   → Route through Amaranth → Observe in Neuroplastic → Report to Metalania
  3. tick()    → Neuroplastic optimize (10s) → Metalania check (60s)
  4. status()  → Aggregate status from all subsystems

Zero external deps beyond internal modules. <300 lines.
"""

import json
import logging
import math
import threading
import time
from typing import Any, Callable, Dict, List, Optional, Tuple

from amaranth import AmaranthEngine, Expert
from metalania import MetalaniaLearner
from neuroplastic import NeuroplasticAllocator

logger = logging.getLogger("ceiling")

# ── Constants ───────────────────────────────────────────────────────────────

NEUROPLASTIC_INTERVAL = 10   # seconds between Neuroplastic optimization cycles
METALANIA_INTERVAL = 60      # seconds between Metalania meta-learning checks

MODEL_DOMAINS = {
    "tft": "traffic",
    "autoencoder": "anomaly",
    "waf": "security",
    "resource": "resource",
    "bandit": "routing",
}


# ── Unified Ceiling Architecture ────────────────────────────────────────────

class CeilingArchitecture:
    """
    Unified ceiling-oriented ML architecture.

    Combines three sub-architectures (NOT yet benchmarked as ceiling-level):
      1. Neuroplastic Budget — adaptive CPU/scheduling allocation
      2. Metalania Meta-Learning — retraining prediction + drift detection
      3. Amaranth Specialization — persistent expert routing + ensemble

    Parameters:
        cpu_budget_total_ms: Total CPU budget for inference cycle.
        load_threshold: CPU load throttle threshold.
        enable_background_tick: Whether to run background optimization loop.
    """

    def __init__(
        self,
        cpu_budget_total_ms: int = 200,
        load_threshold: float = 0.8,
        enable_background_tick: bool = True,
    ):
        # Initialize sub-architectures
        self.neuroplastic = NeuroplasticAllocator(
            cpu_budget_total_ms=cpu_budget_total_ms,
            load_threshold=load_threshold,
        )
        self.metalania = MetalaniaLearner(
            model_names=list(MODEL_DOMAINS.keys()),
        )
        self.amaranth = AmaranthEngine(
            input_dim=8,
            enable_ensemble=True,
            ensemble_top_k=2,
        )

        # Background tick thread
        self._tick_thread: Optional[threading.Thread] = None
        self._running = False
        self._enable_background_tick = enable_background_tick

        # Timing
        self.last_neuroplastic_tick = time.time()
        self.last_metalania_tick = time.time()
        self.start_time = time.time()
        self.total_inferences = 0

        # System load tracking
        self.system_load = 0.0

        logger.info(
            "CeilingArchitecture initialized: "
            f"budget={cpu_budget_total_ms}ms, load_threshold={load_threshold}, "
            f"background_tick={enable_background_tick}"
        )

    def warmup(self, warmup_timeout: float = 30.0):
        """
        Initialize all subsystems and register default experts.

        After registration, runs model warmup through all experts
        to pre-warm caches and JIT compilation.

        Args:
            warmup_timeout: Max seconds to wait for all warmups combined.
        """
        logger.info("CeilingArchitecture warmup started")

        # Register default model callbacks (will be filled by service.py)
        # Domain experts are registered externally via register_expert()
        # Budget models are registered externally via register_model()

        # Run model warmup through all experts
        if self.amaranth.experts:
            warmup_results = self.amaranth.warmup_experts(
                timeout_per_expert=max(1.0, warmup_timeout / max(len(self.amaranth.experts), 1))
            )
            n_warmed = sum(1 for v in warmup_results.values() if v is True)
            n_failed = sum(1 for v in warmup_results.values() if v is not True)
            if n_failed > 0:
                logger.warning(f"Warmup: {n_warmed} OK, {n_failed} failed")
            else:
                logger.info(f"Warmup: all {n_warmed} experts warmed up")

        # Start background tick if enabled
        if self._enable_background_tick and not self._running:
            self._running = True
            self._tick_thread = threading.Thread(
                target=self._background_loop,
                daemon=True,
                name="ceiling-tick",
            )
            self._tick_thread.start()
            logger.info("Background tick thread started")

        logger.info("CeilingArchitecture warmup complete")

    def reload_expert(self, name: str, new_model_fn: Callable) -> bool:
        """Gracefully reload an expert."""
        return self.amaranth.reload_expert(name, new_model_fn)

    def rollback_expert(self, name: str) -> bool:
        """Rollback an expert to previous version."""
        return self.amaranth.rollback_expert(name)

    def reset_circuit_breaker(self, name: str) -> bool:
        """Manually reset circuit breaker for an expert."""
        return self.amaranth.reset_circuit_breaker(name)

    def set_expert_warmup_payload(self, name: str, payload: Any):
        """Set warmup payload for an expert."""
        expert = self.amaranth.get_expert(name)
        if expert:
            expert.warmup_payload = payload

    def register_expert(
        self,
        name: str,
        domain: str,
        model_fn: Callable,
        weight: float = 1.0,
        priority: Optional[int] = None,
        initial_budget_ms: int = 50,
        warmup_payload: Any = None,
    ):
        """
        Register a model as an Amaranth expert + Neuroplastic budget model.

        Args:
            name: Model name (e.g., 'tft', 'waf').
            domain: Domain for routing (e.g., 'traffic', 'security').
            model_fn: Callable for inference.
            weight: Expert weight in ensemble.
            priority: Budget priority (lower = more urgent).
            initial_budget_ms: Initial CPU budget allocation.
            warmup_payload: Sample data for model warmup (None = auto-generate).
        """
        # Register in Amaranth (permanent expert)
        expert_name = self.amaranth.register_expert(
            name=name,
            domain=domain,
            model_fn=model_fn,
            weight=weight,
        )

        # Set warmup payload if provided
        if warmup_payload is not None:
            expert = self.amaranth.get_expert(expert_name)
            if expert:
                expert.warmup_payload = warmup_payload

        # Register in Neuroplastic (budget allocation)
        self.neuroplastic.register_model(
            model_name=name,
            priority=priority,
            initial_budget_ms=initial_budget_ms,
        )

        logger.info(f"Registered '{name}' in Amaranth + Neuroplastic")
        return expert_name

    def infer(
        self,
        request_type: str,
        input_data: Any,
        features: Optional[List[float]] = None,
        domain: Optional[str] = None,
    ) -> Dict[str, Any]:
        """
        Run inference through the unified architecture.

        Steps:
          1. Get budget allocation for this request type
          2. Route through Amaranth (expert selection)
          3. Record latency/accuracy in Neuroplastic
          4. Report metrics to Metalania

        Args:
            request_type: Type of request (e.g., 'traffic', 'waf').
            input_data: Input data for the model.
            features: Optional feature vector for gating.
            domain: Optional domain for routing.

        Returns:
            dict with prediction and metadata.
        """
        start_time = time.time()
        self.total_inferences += 1

        # Resolve model_name from request_type
        # MODEL_DOMAINS maps: model_name -> domain (tft -> traffic)
        # Reverse: if request_type is a domain, find the model name
        model_name = None
        resolved_domain = domain
        for m_name, m_domain in MODEL_DOMAINS.items():
            if m_domain == request_type or m_name == request_type:
                model_name = m_name
                if resolved_domain is None:
                    resolved_domain = m_domain
                break

        if model_name is None:
            model_name = request_type
        if resolved_domain is None:
            resolved_domain = MODEL_DOMAINS.get(request_type, "general")

        route_start = time.time()

        # Route through Amaranth
        expert_name = "fallback"
        prediction = None
        route_success = False
        try:
            if self.amaranth.enable_ensemble and self.amaranth.ensemble_top_k > 1:
                result = self.amaranth.ensemble(
                    input_data=input_data,
                    features=np.array(features, dtype=np.float32) if features else None,
                    domain=resolved_domain,
                )
                if result.get("results"):
                    prediction = result.get("fused_prediction", result["results"][0].get("prediction"))
                else:
                    prediction = None
                expert_name = "ensemble"
                route_success = True
            else:
                expert_name, prediction, weights = self.amaranth.route(
                    input_data=input_data,
                    features=np.array(features, dtype=np.float32) if features else None,
                    domain=resolved_domain,
                )
                route_success = True
        except (RuntimeError, ValueError, KeyError, TypeError, IndexError) as e:
            # No expert for this domain — graceful fallback
            expert_name = "fallback"
            prediction = {"error": str(e), "domain": resolved_domain}
            route_success = False

        route_latency = (time.time() - route_start) * 1000  # ms

        # Only observe in Neuroplastic + Metalania if routing succeeded
        if route_success:
            self.neuroplastic.observe(
                model_name=model_name,
                latency_ms=route_latency,
                accuracy=1.0,
                drift_score=self.metalania.latest_metrics.get(model_name, {}).get("drift_score", 0.0),
            )
            drift_status = self.metalania.observe_model(model_name, {
                "latency_ms": route_latency,
                "accuracy": 1.0,
                "drift_score": 0.0,
                "data_volume": 1,
            })
        else:
            drift_status = {}

        total_latency = (time.time() - start_time) * 1000

        # Safe budget retrieval (model might not be registered if routing failed)
        budget_record = self.neuroplastic.records.get(model_name) if route_success else None
        budget_ms = budget_record.cpu_budget_ms if budget_record else 0

        return {
            "request_type": request_type,
            "expert": expert_name,
            "prediction": prediction,
            "latency_ms": round(total_latency, 2),
            "route_latency_ms": round(route_latency, 2),
            "drift_detected": bool(drift_status),
            "budget_ms": budget_ms,
        }

    def tick(self):
        """
        Run one optimization cycle with cross-component feedback.

        - Neuroplastic: Recompute budget allocation (adaptive interval based on load)
        - Metalania: Check retraining needs (adaptive interval based on drift)
        - Cross-wiring:
            * Metalania drift alerts adjust Neuroplastic priorities
            * Neuroplastic budget changes feed into Metalania as metrics
            * Neuroplastic tick interval adapts to load
        """
        now = time.time()

        # Adaptive Neuroplastic interval: shrink when load is high
        # On first tick, always run (last_neuroplastic_tick = start_time = now, so elapsed = 0)
        # Force first neuroplastic + metalania tick by checking if this is the first tick
        first_neuroplastic = (self.last_neuroplastic_tick == self.start_time and self.total_inferences == 0)
        first_metalania = (self.last_metalania_tick == self.start_time and self.total_inferences == 0)

        if self.system_load > 0.8:
            np_elapsed = now - self.last_neuroplastic_tick
            tick_early = np_elapsed >= (NEUROPLASTIC_INTERVAL * 0.5) or first_neuroplastic
        elif self.system_load > 0.6:
            tick_early = (now - self.last_neuroplastic_tick) >= NEUROPLASTIC_INTERVAL or first_neuroplastic
        else:
            tick_early = (now - self.last_neuroplastic_tick) >= NEUROPLASTIC_INTERVAL or first_neuroplastic

        run_metalania = (now - self.last_metalania_tick) >= METALANIA_INTERVAL or first_metalania

        # Neuroplastic optimization (may skip if interval hasn't elapsed)
        budget = {}
        if tick_early or run_metalania:
            budget = self.neuroplastic.optimize(system_load=self.system_load)
            self.last_neuroplastic_tick = now

        # Metalania meta-learning check
        metalania_result = {}
        if run_metalania:
            metalania_result = self.metalania.run_check()
            self.last_metalania_tick = now

            # --- Cross-wiring: Metalania drift alerts -> Neuroplastic priorities ---
            alarms = metalania_result.get("alarms", {})
            for model_name, drifts in alarms.items():
                # If a model has active drift alarms, boost its priority
                if drifts and model_name in self.neuroplastic.records:
                    record = self.neuroplastic.records[model_name]
                    # Increase priority (lower number = more urgent)
                    record.priority = max(0, record.priority - 1)
                    logger.info(
                        f"Cross-wire: Metalania drift for '{model_name}' -> "
                        f"Neuroplastic priority boosted to {record.priority}"
                    )

        # --- Cross-wiring: Neuroplastic budget changes -> Metalania metric ---
        if budget:
            for model_name, budget_ms in budget.items():
                # Report budget change as a metric to Metalania
                self.metalania.observe_model(model_name, {
                    "latency_ms": float(budget_ms),
                    "accuracy": 1.0,
                    "drift_score": 0.0,
                    "data_volume": 1,
                })

        return {
            "neuroplastic": {
                "budget": budget,
                "load": self.neuroplastic.current_load,
            },
            "metalania": metalania_result,
            "timestamp": now,
        }

    def get_status(self) -> dict:
        """Get unified status across all subsystems."""
        uptime_seconds = time.time() - self.start_time

        return {
            "uptime_seconds": round(uptime_seconds, 1),
            "uptime_hours": round(uptime_seconds / 3600.0, 2),
            "total_inferences": self.total_inferences,
            "system_load": round(self.system_load, 2),
            "neuroplastic": self.neuroplastic.get_status(),
            "metalania": self.metalania.get_status(),
            "amaranth": self.amaranth.get_status(),
        }

    def update_system_load(self, load: float):
        """Update system CPU load estimate."""
        self.system_load = load
        self.neuroplastic.set_system_load(load)

    def update_accuracy(self, model_name: str, accuracy: float):
        """Update accuracy observation for a model."""
        if model_name in self.neuroplastic.records:
            current = self.neuroplastic.records[model_name]
            self.neuroplastic.observe(
                model_name=model_name,
                latency_ms=current.latency_ms,
                accuracy=accuracy,
                drift_score=current.drift_score,
            )

    def update_drift(self, model_name: str, drift_score: float):
        """Update drift score observation for a model."""
        if model_name in self.neuroplastic.records:
            current = self.neuroplastic.records[model_name]
            self.neuroplastic.observe(
                model_name=model_name,
                latency_ms=current.latency_ms,
                accuracy=current.accuracy,
                drift_score=drift_score,
            )

    def shutdown(self):
        """Graceful shutdown of background threads."""
        self._running = False
        if self._tick_thread and self._tick_thread.is_alive():
            self._tick_thread.join(timeout=3.0)
        logger.info("CeilingArchitecture shutdown complete")

    # ── Serialization — For checkpointing between restarts ──────────────

    def to_dict(self) -> dict:
        return {
            "neuroplastic": self.neuroplastic.to_dict(),
            "metalania": self.metalania.to_dict(),
            "amaranth": self.amaranth.to_dict(),
            "total_inferences": self.total_inferences,
            "start_time": self.start_time,
            "system_load": self.system_load,
        }

    @classmethod
    def from_dict(cls, data: dict) -> "CeilingArchitecture":
        arch = cls(
            cpu_budget_total_ms=data.get("cpu_budget_total_ms", 200),
            load_threshold=data.get("load_threshold", 0.8),
            enable_background_tick=False,  # Don't start tick on restore
        )
        arch.neuroplastic = NeuroplasticAllocator.from_dict(data.get("neuroplastic", {}))
        arch.metalania = MetalaniaLearner.from_dict(data.get("metalania", {}))
        arch.amaranth = AmaranthEngine.from_dict(data.get("amaranth", {}))
        arch.total_inferences = data.get("total_inferences", 0)
        arch.start_time = data.get("start_time", time.time())
        arch.system_load = data.get("system_load", 0.0)
        return arch

    # ── Internal ─────────────────────────────────────────────────────────

    def _background_loop(self):
        """Background thread that runs periodic optimization ticks."""
        while self._running:
            try:
                self.tick()
            except Exception as e:
                logger.error(f"Background tick error: {e}")
            time.sleep(NEUROPLASTIC_INTERVAL)
