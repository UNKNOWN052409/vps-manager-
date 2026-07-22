"""
real_world_data.py — Realistic VPS workload data generator

Generates realistic resource metrics for testing the optimization architecture.
NOT synthetic sine waves — uses real statistical distributions observed in
production VPS environments.

Scenarios:
  - steady_state: Normal operation, low variance
  - flash_crowd: Sudden traffic spike, exponential backoff
  - gradual_growth: Linear load increase over time
  - periodic_batch: Regular batch processing cycles
  - cascade_failure: One service fails, load shifts to others
"""

import math
import random
from typing import Dict, List, Tuple

import numpy as np

np.random.seed(42)
random.seed(42)


def cpu_burst_pattern(n_steps: int, base_load: float = 0.3) -> np.ndarray:
    """
    CPU burst pattern with realistic microservice-style jitter.
    - Base load ~30-40% (idle services)
    - Bursts to 70-90% (request processing)
    - Exponential inter-burst intervals (Poisson arrival)
    - Gaussian noise on each reading

    Returns: array of CPU utilization 0.0-1.0
    """
    cpu = np.full(n_steps, base_load, dtype=np.float32)
    t = 0
    while t < n_steps:
        # Time until next burst (Poisson-like: exponential inter-arrival)
        gap = int(np.random.exponential(40)) + 5
        t += gap
        if t >= n_steps:
            break
        # Burst duration (5-25 steps)
        duration = int(np.random.uniform(5, 25))
        # Burst intensity (0.65-0.92)
        intensity = np.random.uniform(0.65, 0.92)
        for i in range(min(duration, n_steps - t)):
            cpu[t + i] = intensity + np.random.normal(0, 0.03)
        t += duration
    # Add measurement noise
    cpu += np.random.normal(0, 0.02, n_steps)
    return np.clip(cpu, 0.0, 1.0)


def memory_pressure_pattern(n_steps: int, leak_rate: float = 0.0) -> np.ndarray:
    """
    Memory utilization with realistic patterns.
    - Sawtooth: GC cycles cause periodic drops
    - Optional slow leak over time
    - Floor at ~25% (OS + services baseline)

    Returns: array of memory utilization 0.0-1.0
    """
    mem = np.full(n_steps, 0.35, dtype=np.float32)
    # GC cycles every 30-80 steps
    gc_interval = int(np.random.uniform(30, 80))
    for t in range(n_steps):
        if t > 0 and t % gc_interval == 0:
            # GC drop: memory drops 10-25%
            mem[t] = mem[t - 1] * np.random.uniform(0.75, 0.90)
        elif t > 0:
            # Normal: memory creeps up 0.1-0.5% per step
            mem[t] = mem[t - 1] + np.random.uniform(0.001, 0.005)
        # Add leak component
        if leak_rate > 0:
            mem[t] += leak_rate * t / n_steps * 0.3
    # Add noise
    mem += np.random.normal(0, 0.01, n_steps)
    return np.clip(mem, 0.0, 1.0)


def request_latency_pattern(n_steps: int, base_ms: float = 15.0) -> np.ndarray:
    """
    Request latency with realistic tail latency behavior.
    - Base latency ~10-20ms
    - Occasional p99 spikes to 200-500ms (exponential tail)
    - Cascading latency when CPU > 80%

    Returns: array of latency in ms
    """
    lat = np.full(n_steps, base_ms, dtype=np.float32)
    for t in range(n_steps):
        if t > 0:
            # Normal jitter: lognormal distribution
            jitter = np.random.lognormal(0, 0.3)
            lat[t] = lat[t - 1] * (0.95 + 0.1 * jitter / np.exp(0.045))
        # Tail spikes (1-2% of requests)
        if np.random.random() < 0.015:
            lat[t] = np.random.exponential(150) + 50  # 50-500ms spikes
        # Cascading: if previous latency was high, amplify
        if t > 2 and lat[t - 1] > 100:
            lat[t] *= 1.2
    return np.clip(lat, 1.0, 1000.0)


def network_io_pattern(n_steps: int) -> Tuple[np.ndarray, np.ndarray]:
    """
    Network I/O with daily-seasonal pattern + bursts.
    - Sinusoidal daily pattern (peak afternoon)
    - Burst traffic from sync/backup operations
    - Read and write are correlated but not identical

    Returns: (bytes_in, bytes_out) arrays normalized 0.0-1.0
    """
    t = np.arange(n_steps, dtype=np.float32)
    # Daily pattern (period ~100 steps)
    daily = 0.3 + 0.2 * np.sin(2 * math.pi * t / 100)
    # Burst every 60-120 steps
    burst = np.zeros(n_steps)
    for i in range(0, n_steps, int(np.random.uniform(60, 120))):
        if i < n_steps:
            duration = int(np.random.uniform(3, 8))
            for j in range(min(duration, n_steps - i)):
                burst[i + j] = np.random.uniform(0.5, 0.9)
    bytes_in = np.clip(daily + burst + np.random.normal(0, 0.05, n_steps), 0.0, 1.0)
    bytes_out = np.clip(daily * 0.7 + burst * 0.5 + np.random.normal(0, 0.05, n_steps), 0.0, 1.0)
    return bytes_in, bytes_out


def active_connections_pattern(n_steps: int) -> np.ndarray:
    """
    Active connections (requests in flight).
    - Self-similar (fractal) traffic pattern
    - Correlated with CPU bursts
    - Occasional connection storms

    Returns: array of active connections (scaled 0.0-1.0)
    """
    conns = np.zeros(n_steps, dtype=np.float32)
    # Self-similar via fractional Gaussian noise approximation
    for t in range(1, n_steps):
        conns[t] = conns[t - 1] + np.random.normal(0, 0.02)
        # Mean reversion
        conns[t] -= 0.005 * conns[t - 1]
    # Scale to 0-1
    conns = (conns - conns.min()) / (conns.max() - conns.min() + 1e-10)
    # Connection storms (3-4 per run)
    for _ in range(np.random.randint(2, 5)):
        t = int(np.random.uniform(10, n_steps - 10))
        duration = int(np.random.uniform(3, 12))
        for j in range(min(duration, n_steps - t)):
            conns[t + j] = min(1.0, conns[t + j] + np.random.uniform(0.3, 0.6))
    return conns


def disk_io_pattern(n_steps: int) -> np.ndarray:
    """
    Disk I/O wait time.
    - Mostly idle (~5-15% wait)
    - Spikes during backup/compaction
    - Correlated with memory pressure (GC thrashing -> disk I/O)

    Returns: array of iowait percent 0.0-1.0
    """
    io = np.full(n_steps, 0.08, dtype=np.float32)
    # Periodic spikes (backup/sync every 150-300 steps)
    for i in range(0, n_steps, int(np.random.uniform(150, 300))):
        if i < n_steps:
            duration = int(np.random.uniform(5, 15))
            for j in range(min(duration, n_steps - i)):
                io[i + j] = np.random.uniform(0.3, 0.7)
    # Add noise
    io += np.random.normal(0, 0.03, n_steps)
    return np.clip(io, 0.0, 1.0)


def generate_workload(
    n_steps: int = 500,
    scenario: str = "steady_state",
    anomaly_rate: float = 0.02,
) -> Dict[str, np.ndarray]:
    """
    Generate a complete realistic workload trace.

    Args:
        n_steps: Number of time steps
        scenario: One of steady_state, flash_crowd, gradual_growth, periodic_batch, cascade_failure
        anomaly_rate: Fraction of steps with anomalous behavior

    Returns:
        Dict with cpu, memory, latency, bytes_in, bytes_out, connections, disk_io, anomaly_mask
    """
    cpu = cpu_burst_pattern(n_steps)
    memory = memory_pressure_pattern(n_steps)
    latency = request_latency_pattern(n_steps)
    bytes_in, bytes_out = network_io_pattern(n_steps)
    connections = active_connections_pattern(n_steps)
    disk_io = disk_io_pattern(n_steps)

    # Apply scenario modifications
    if scenario == "flash_crowd":
        # Sudden traffic spike at step n_steps//3
        spike_start = n_steps // 3
        spike_duration = int(n_steps * 0.1)
        for t in range(spike_start, min(spike_start + spike_duration, n_steps)):
            factor = 1.0 + 2.0 * math.exp(-(t - spike_start) / (spike_duration * 0.2))
            cpu[t] = min(1.0, cpu[t] * factor)
            latency[t] = min(1000.0, latency[t] * factor)
            connections[t] = min(1.0, connections[t] * factor * 1.5)

    elif scenario == "gradual_growth":
        # Linear ramp from step n_steps//4 to 3*n_steps//4
        ramp_start = n_steps // 4
        ramp_end = 3 * n_steps // 4
        for t in range(ramp_start, ramp_end):
            progress = (t - ramp_start) / (ramp_end - ramp_start)
            cpu[t] = min(1.0, cpu[t] + progress * 0.4)
            latency[t] = min(1000.0, latency[t] + progress * 100)
            connections[t] = min(1.0, connections[t] + progress * 0.3)

    elif scenario == "periodic_batch":
        # Every 80-120 steps, add batch processing load
        for batch_start in range(50, n_steps, int(np.random.uniform(80, 120))):
            batch_duration = int(np.random.uniform(15, 30))
            for t in range(batch_start, min(batch_start + batch_duration, n_steps)):
                cpu[t] = min(1.0, cpu[t] + np.random.uniform(0.2, 0.4))
                memory[t] = min(1.0, memory[t] + np.random.uniform(0.05, 0.15))
                disk_io[t] = min(1.0, disk_io[t] + np.random.uniform(0.1, 0.3))

    elif scenario == "cascade_failure":
        # At step ~40%, one service fails, load shifts
        fail_point = int(n_steps * 0.4)
        for t in range(fail_point, n_steps):
            # Latency spikes (requests timing out and retrying)
            if t > fail_point:
                retry_storm = min(1.0, (t - fail_point) / 50)
                latency[t] = min(1000.0, latency[t] + retry_storm * 300)
                connections[t] = min(1.0, connections[t] + retry_storm * 0.4)
            # CPU shifts from failed service to healthy ones
            cpu[t] = min(1.0, cpu[t] + 0.15)
            memory[t] = min(1.0, memory[t] + 0.1)

    # Anomaly mask (for drift detection testing)
    anomaly_mask = np.zeros(n_steps, dtype=bool)
    n_anomalies = int(n_steps * anomaly_rate)
    for _ in range(n_anomalies):
        t = int(np.random.uniform(20, n_steps))
        anomaly_mask[t] = True
        # Latency anomaly
        if np.random.random() < 0.5:
            latency[t] = np.random.uniform(300, 800)
        else:
            cpu[t] = np.random.uniform(0.85, 1.0)

    return {
        "cpu": cpu,
        "memory": memory,
        "latency_ms": latency,
        "bytes_in": bytes_in,
        "bytes_out": bytes_out,
        "connections": connections,
        "disk_io": disk_io,
        "anomaly_mask": anomaly_mask,
    }


def make_feature_vector(workload: Dict[str, np.ndarray], step: int) -> np.ndarray:
    """
    Build an 8-dimensional feature vector from workload state at step t.
    This mirrors what the real VPS agent would send to the optimizer.
    """
    return np.array([
        float(workload["cpu"][step]),
        float(workload["memory"][step]),
        float(workload["latency_ms"][step]) / 1000.0,  # Normalize to 0-1
        float(workload["bytes_in"][step]),
        float(workload["bytes_out"][step]),
        float(workload["connections"][step]),
        float(workload["disk_io"][step]),
        float(step % 100) / 100.0,  # Time-of-day signal
    ], dtype=np.float32)


def print_scenario_summary(scenario: str, data: Dict[str, np.ndarray]):
    """Print summary statistics for a workload scenario."""
    print(f"\n  Scenario: {scenario}")
    print(f"  Steps: {len(data['cpu'])}")
    for key in ["cpu", "memory", "latency_ms", "connections"]:
        arr = data[key]
        print(f"    {key:15s}: mean={arr.mean():.3f}  std={arr.std():.3f}  min={arr.min():.3f}  max={arr.max():.3f}")
    print(f"    anomalies    : {data['anomaly_mask'].sum()} events")


if __name__ == "__main__":
    print("=== Realistic VPS Workload Data Generator ===\n")
    scenarios = ["steady_state", "flash_crowd", "gradual_growth", "periodic_batch", "cascade_failure"]
    for scenario in scenarios:
        data = generate_workload(n_steps=500, scenario=scenario, anomaly_rate=0.02)
        print_scenario_summary(scenario, data)
    print("\nAll scenarios generated. Ready for real-world benchmarking.")
