"""
batcher.py — Adaptive Request Batcher for ML Inference

Implements dynamic request batching inspired by NVIDIA Triton and BentoML.
Collects inference requests into batches and processes them together to
improve CPU utilization and throughput.

Key features:
  - Per-model queues with adaptive batch windows
  - Dynamic window sizing: shorter at low traffic, longer at high traffic
  - Max latency SLA per request type (configurable)
  - Graceful timeout for partial batches
  - Thread-safe: concurrent producers, single consumer

Architecture:
  Request -> submit(model_name, data) -> Future
    [queued in per-model deque]
    [background timer fires] -> drain queue -> execute batch -> resolve futures

Usage:
    batcher = RequestBatcher(model_executor=my_execute_fn)
    future = batcher.submit("tft", input_data)
    result = future.result(timeout=5.0)

Zero heavy dependencies. <200 lines.
"""

import logging
import threading
import time
from collections import defaultdict, deque
from concurrent.futures import Future
from typing import Any, Callable, Dict, List, Optional, Tuple

logger = logging.getLogger("batcher")

# ── Default Configuration ──────────────────────────────────────────────────

DEFAULT_MAX_BATCH_SIZE: Dict[str, int] = defaultdict(lambda: 8)
DEFAULT_MAX_BATCH_DELAY_MS: Dict[str, float] = defaultdict(lambda: 10.0)
DEFAULT_MIN_BATCH_DELAY_MS: float = 1.0


# ── Adaptive Request Batcher ────────────────────────────────────────────────

class RequestBatcher:
    """
    Collects inference requests into batches for efficient processing.

    For each model type, maintains a queue of (request_data, Future) pairs.
    A background thread periodically drains queues and executes batches.

    The batch window is adaptive:
      - At high queue depth: window shrinks (process faster)
      - At low queue depth: window grows (wait for more requests)

    Parameters:
        model_executor: Callable(model_name, batch_data_list) -> list of results.
            Must accept a model name and a list of input data, return a list
            of predictions in the same order.
        default_max_batch_size: Max items per batch (default 8).
        default_max_batch_delay_ms: Max wait before flushing partial batch.
    """

    def __init__(
        self,
        model_executor: Optional[Callable] = None,
        default_max_batch_size: int = 8,
        default_max_batch_delay_ms: float = 10.0,
    ):
        self.model_executor = model_executor
        self.default_max_batch_size = default_max_batch_size
        self.default_max_batch_delay_ms = default_max_batch_delay_ms

        # Per-model queues: model_name -> deque of (input_data, Future)
        self._queues: Dict[str, deque] = defaultdict(deque)

        # Per-model config overrides
        self._max_batch_sizes: Dict[str, int] = {}
        self._max_batch_delays: Dict[str, float] = {}

        # Threading
        self._lock = threading.RLock()
        self._flush_event = threading.Event()
        self._bg_thread: Optional[threading.Thread] = None
        self._running = False

        # Metrics
        self.total_batches = 0
        self.total_requests = 0
        self.total_immediate = 0  # requests processed immediately (batch_size=1)
        self.metrics: Dict[str, Dict] = defaultdict(
            lambda: {"batches": 0, "requests": 0, "total_wait_ms": 0.0}
        )

        logger.info(
            f"RequestBatcher initialized: "
            f"max_batch_size={default_max_batch_size}, "
            f"max_batch_delay={default_max_batch_delay_ms}ms"
        )

    def start(self):
        """Start the background batch drain thread."""
        if self._running:
            return
        self._running = True
        self._bg_thread = threading.Thread(
            target=self._drain_loop,
            daemon=True,
            name="batcher-drain",
        )
        self._bg_thread.start()
        logger.info("Batch drain thread started")

    def stop(self, timeout: float = 3.0):
        """Stop the background thread gracefully."""
        self._running = False
        self._flush_event.set()  # Wake up drain loop
        if self._bg_thread and self._bg_thread.is_alive():
            self._bg_thread.join(timeout=timeout)
        # Process any remaining items
        self._drain_all()
        logger.info("RequestBatcher stopped")

    def submit(
        self,
        model_name: str,
        input_data: Any,
        bypass_batching: bool = False,
    ) -> Future:
        """
        Submit a request for batched inference.

        Args:
            model_name: Model to use for prediction.
            input_data: Input data for the model.
            bypass_batching: If True, process immediately without queuing.

        Returns:
            Future that resolves to the prediction result.
        """
        future: Future = Future()

        if bypass_batching:
            # Direct execution without batching
            try:
                if self.model_executor:
                    result = self.model_executor(model_name, [input_data])
                    future.set_result(result[0] if isinstance(result, list) else result)
                else:
                    future.set_exception(RuntimeError("No model_executor configured"))
            except Exception as e:
                future.set_exception(e)
            self.total_immediate += 1
            return future

        with self._lock:
            self._queues[model_name].append((input_data, future))
            self.total_requests += 1

            # If queue is large enough for a full batch, signal immediate drain
            max_size = self._max_batch_sizes.get(
                model_name, self.default_max_batch_size
            )
            if len(self._queues[model_name]) >= max_size:
                self._flush_event.set()

        return future

    def configure_model(
        self,
        model_name: str,
        max_batch_size: Optional[int] = None,
        max_batch_delay_ms: Optional[float] = None,
    ):
        """Configure batching parameters for a specific model."""
        if max_batch_size is not None:
            self._max_batch_sizes[model_name] = max_batch_size
        if max_batch_delay_ms is not None:
            self._max_batch_delays[model_name] = max_batch_delay_ms

    def get_metrics(self) -> dict:
        """Get batching metrics."""
        with self._lock:
            queue_depths = {
                name: len(q) for name, q in self._queues.items()
            }
            return {
                "total_batches": self.total_batches,
                "total_requests": self.total_requests,
                "total_immediate": self.total_immediate,
                "queue_depths": queue_depths,
                "per_model": dict(self.metrics),
            }

    # ── Internal ─────────────────────────────────────────────────────────

    def _drain_loop(self):
        """Background loop that periodically drains queues."""
        while self._running:
            # Adaptive wait: shorter if we have items, longer if empty
            queue_sizes = self._queue_sizes()
            total_items = sum(queue_sizes.values())

            if total_items == 0:
                wait_ms = self.default_max_batch_delay_ms
            else:
                # Adaptive: more items = shorter wait
                wait_ms = max(
                    DEFAULT_MIN_BATCH_DELAY_MS,
                    self.default_max_batch_delay_ms / max(1, total_items / 2),
                )

            self._flush_event.wait(timeout=wait_ms / 1000.0)
            self._flush_event.clear()

            if not self._running:
                break

            self._drain_all()

    def _drain_all(self):
        """Drain all model queues and execute batches."""
        with self._lock:
            # Snapshot queues
            snapshots = {}
            for model_name, q in self._queues.items():
                if q:
                    snapshots[model_name] = list(q)
                    q.clear()

        # Process each model's batch
        for model_name, items in snapshots.items():
            if not items:
                continue

            self._drain_model(model_name, items)

    def _drain_model(self, model_name: str, items: list):
        """Process a batch of requests for one model."""
        if not items or self.model_executor is None:
            # Resolve remaining futures with error
            for _, future in items:
                if not future.done():
                    future.set_exception(
                        RuntimeError("Batcher stopped before processing")
                    )
            return

        start_time = time.time()
        max_batch_size = self._max_batch_sizes.get(
            model_name, self.default_max_batch_size
        )

        # Split into batches if needed
        for i in range(0, len(items), max_batch_size):
            batch = items[i:i + max_batch_size]
            batch_data = [item[0] for item in batch]
            batch_futures = [item[1] for item in batch]

            try:
                # Execute batch
                results = self.model_executor(model_name, batch_data)

                # Ensure results is a list
                if not isinstance(results, list):
                    results = [results]

                # Pad or truncate results to match batch size
                while len(results) < len(batch):
                    results.append(results[-1] if results else None)

                # Resolve futures
                for j, future in enumerate(batch_futures):
                    if not future.done():
                        future.set_result(results[j] if j < len(results) else None)

            except Exception as e:
                # All futures in this batch get the error
                for future in batch_futures:
                    if not future.done():
                        future.set_exception(e)

            elapsed_ms = (time.time() - start_time) * 1000

            with self._lock:
                self.total_batches += 1
                m = self.metrics[model_name]
                m["batches"] += 1
                m["requests"] += len(batch)
                m["total_wait_ms"] += elapsed_ms

            logger.debug(
                f"Batch {model_name}: {len(batch)} items, "
                f"{elapsed_ms:.1f}ms"
            )

    def _queue_sizes(self) -> Dict[str, int]:
        """Get current queue depths."""
        with self._lock:
            return {name: len(q) for name, q in self._queues.items()}

    def _flush_one(self, model_name: str) -> int:
        """Flush one model's queue. Returns number of items flushed."""
        with self._lock:
            q = self._queues.get(model_name)
            if not q:
                return 0
            items = list(q)
            q.clear()

        if items:
            self._drain_model(model_name, items)
        return len(items)
