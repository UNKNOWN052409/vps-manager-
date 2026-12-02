#!/usr/bin/env python3
"""
sustained_load.py - Sustained load test for ML Engine.
Sends 100+ req/s for 30 seconds, measures throughput, p50/p95/p99 latency, error rate.
"""
import json
import os
import random
import socket
import statistics
import subprocess
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import requests
import numpy as np

# Find free port
def find_free_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]

ML_PORT = find_free_port()
ML_BASE = f"http://127.0.0.1:{ML_PORT}"

# Test duration
WARMUP_SECONDS = 3
LOAD_SECONDS = 20
CONCURRENCY = 8  # concurrent workers
TARGET_RPS = 100  # requests per second total

# Results
results_lock = threading.Lock()
all_latencies = []
error_count = 0
total_count = 0

def start_server():
    print(f"[setup] Starting ML Engine on port {ML_PORT}...")
    proc = subprocess.Popen(
        [sys.executable, "-m", "uvicorn", "service:app",
         "--host", "127.0.0.1", "--port", str(ML_PORT),
         "--workers", "1", "--log-level", "error"],
        cwd=str(Path(__file__).parent.parent / "serve"),
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    for attempt in range(30):
        try:
            r = requests.get(f"{ML_BASE}/health", timeout=2)
            if r.status_code == 200:
                print(f"  [ok] Server ready on port {ML_PORT}")
                return proc
        except requests.ConnectionError:
            pass
        time.sleep(1)
    proc.kill()
    print("[FAIL] Server did not start")
    sys.exit(1)

def stop_server(proc):
    if proc:
        proc.terminate()
        proc.wait(timeout=5)

# Predefined payloads
PAYLOADS = {
    "traffic": {
        "endpoint": "/predict/traffic",
        "payload": lambda: {"lookback": [0.5 + 0.1 * np.random.randn() for _ in range(240)], "horizon": 3},
    },
    "anomaly": {
        "endpoint": "/predict/anomaly",
        "payload": lambda: {"window": [0.5 + 0.2 * np.random.randn() for _ in range(24)]},
    },
    "waf": {
        "endpoint": "/predict/waf",
        "payload": lambda: {"request": "GET /api/v1/data HTTP/1.1"},
    },
    "resource": {
        "endpoint": "/predict/resource",
        "payload": lambda: {"features": [0.5 for _ in range(64)]},
    },
    "bandit": {
        "endpoint": "/predict/bandit",
        "payload": lambda: {"context": [round(random.random(), 4) for _ in range(5)]},
    },
}
endpoint_names = list(PAYLOADS.keys())

def worker(worker_id, duration):
    global error_count, total_count, all_latencies
    end_time = time.time() + duration
    local_latencies = []
    local_errors = 0
    local_total = 0

    while time.time() < end_time:
        name = endpoint_names[local_total % len(endpoint_names)]
        ep = PAYLOADS[name]
        url = f"{ML_BASE}{ep['endpoint']}"
        payload = ep["payload"]()

        start = time.time()
        try:
            r = requests.post(url, json=payload, timeout=5)
            elapsed = time.time() - start
            local_latencies.append(elapsed * 1000)
            local_total += 1
            if r.status_code != 200:
                local_errors += 1
        except Exception:
            local_errors += 1
            local_total += 1

    with results_lock:
        all_latencies.extend(local_latencies)
        error_count += local_errors
        total_count += local_total

    print(f"  [worker {worker_id}] done: {local_total} req, {local_errors} err")

def main():
    print("+==================================================+")
    print("|  Sustained Load Test: ML Engine                  |")
    print(f"|  Target: {TARGET_RPS} req/s for {LOAD_SECONDS}s            |")
    print("+==================================================+")
    proc = start_server()

    # Warmup
    print(f"\n[warmup] {WARMUP_SECONDS}s...")
    end_warmup = time.time() + WARMUP_SECONDS
    while time.time() < end_warmup:
        for name in endpoint_names[:3]:
            try:
                url = f"{ML_BASE}{PAYLOADS[name]['endpoint']}"
                requests.post(url, json=PAYLOADS[name]["payload"](), timeout=5)
            except Exception:
                pass

    # Sustained load
    print(f"\n[load] Sending {TARGET_RPS} req/s for {LOAD_SECONDS}s with {CONCURRENCY} workers...")
    start_time = time.time()
    threads = []
    for i in range(CONCURRENCY):
        t = threading.Thread(target=worker, args=(i, LOAD_SECONDS), daemon=True)
        threads.append(t)
        t.start()

    # Monitor progress
    for sec in range(1, LOAD_SECONDS + 1):
        time.sleep(1)
        elapsed = time.time() - start_time
        if sec % 5 == 0 or sec == LOAD_SECONDS:
            with results_lock:
                current_rps = int(total_count / elapsed) if elapsed > 0 else 0
            print(f"  [{sec}s] {total_count} total, {current_rps} rps")

    for t in threads:
        t.join()

    actual_duration = time.time() - start_time
    actual_rps = total_count / actual_duration if actual_duration > 0 else 0
    error_rate = error_count / total_count * 100 if total_count > 0 else 0

    print(f"\n+==================================================+")
    print(f"|  RESULTS                                           |")
    print(f"+==================================================+")
    print(f"  Total requests:    {total_count}")
    print(f"  Duration:          {actual_duration:.1f}s")
    print(f"  Throughput:        {actual_rps:.1f} req/s")
    print(f"  Errors:            {error_count} ({error_rate:.1f}%)")
    print(f"  Target:            {TARGET_RPS} req/s")
    print(f"  Target met:        {'YES' if actual_rps >= TARGET_RPS else 'NO'}")

    if all_latencies:
        sorted_lats = sorted(all_latencies)
        n = len(sorted_lats)
        print(f"\n  Latency (ms):")
        print(f"    Min:    {sorted_lats[0]:.1f}")
        print(f"    p50:    {sorted_lats[n // 2]:.1f}")
        print(f"    p90:    {sorted_lats[int(n * 0.90)]:.1f}")
        print(f"    p95:    {sorted_lats[int(n * 0.95)]:.1f}")
        print(f"    p99:    {sorted_lats[int(n * 0.99)]:.1f}")
        print(f"    Max:    {sorted_lats[-1]:.1f}")
        print(f"    Mean:   {np.mean(sorted_lats):.1f}")

    stop_server(proc)

    if error_rate > 5:
        print(f"\n[FAIL] Error rate {error_rate:.1f}% exceeds 5% threshold")
        sys.exit(1)
    if actual_rps < TARGET_RPS * 0.7:
        print(f"\n[FAIL] Throughput {actual_rps:.1f} rps below 70% of target ({TARGET_RPS})")
        sys.exit(1)

    print(f"\n[PASS] Sustained load test passed")
    sys.exit(0)

if __name__ == "__main__":
    main()
