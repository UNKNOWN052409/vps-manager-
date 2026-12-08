"""...bench_ceiling.py (truncated - only editing the stability test section)"""

import gc
import json
import math
import os
import sys
import time
import tracemalloc
from collections import Counter
from typing import Any, Callable, Dict, List, Optional, Tuple

import numpy as np

sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..', 'serve'))

from amaranth import AmaranthEngine, CircuitBreaker, Expert
from metalania import MetalaniaLearner
from neuroplastic import NeuroplasticAllocator
from ceiling_arch import CeilingArchitecture, MODEL_DOMAINS

np.random.seed(42)

PASS = 0
FAIL = 0
WARN = 0
METRICS: Dict[str, Any] = {}
ERRORS: List[str] = []


def check(name: str, condition: bool, target: str, measured: Any, detail: str = ""):
    global PASS, FAIL, WARN, METRICS
    METRICS[name] = {"target": target, "measured": str(measured), "status": "PASS" if condition else "FAIL"}
    if condition:
        print(f"  [PASS] {name}: {measured} (target: {target})")
        PASS += 1
    else:
        print(f"  [FAIL] {name}: {measured} != {target} {detail}")
        FAIL += 1
        ERRORS.append(f"{name}: measured={measured}, target={target}")


def warn(name: str, msg: str, measured: Any):
    global WARN
    WARN += 1
    print(f"  [WARN] {name}: {msg} (measured: {measured})")
    METRICS[name] = {"status": "WARN", "measured": str(measured)}


# ══════════════════════════════════════════════════════════════════════════
# T1: Baseline metrics
# ══════════════════════════════════════════════════════════════════════════

def run_baseline():
    print("\n=== T1: BASELINE METRICS ===")
    
    sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..', 'model'))
    from micro_model import MicroLM, MicroConfig
    config = MicroConfig(dim=64, n_heads=4)
    model = MicroLM(config)
    params = model._count_params()
    check("model_params", params <= 170000 and params >= 92000,
          "92K-170K", params, f"got {params}")
    
    nb = model.neuroplastic
    expert_before = nb.get_active_experts(0.0)
    expert_after = nb.get_active_experts(1.0)
    check("neuroplastic_expert_range", expert_after <= expert_before,
          f"experts({expert_before}) > experts({expert_after})",
          f"{expert_before}->{expert_after}")
    
    ms = model.metalania
    params_before = ms.get_sampling_params(0.0)
    params_after = ms.get_sampling_params(1.0)
    temp_before = params_before["temperature"]
    temp_after = params_after["temperature"]
    check("metalania_temp_range", temp_after <= temp_before,
          f"temp({temp_before:.1f}) > temp({temp_after:.1f})",
          f"{temp_before:.2f}->{temp_after:.2f}")
    
    # Measure the process high-water mark; model-array bytes are not peak RSS.
    try:
        import resource
        peak = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
        peak_mb = peak / (1024 * 1024 if sys.platform == 'darwin' else 1024)
        check("process_peak_rss_mb", math.isfinite(peak_mb) and 0 < peak_mb < 512,
              "0 < process peak RSS < 512MiB", f"{peak_mb:.3f}MiB")
    except (ImportError, AttributeError, OSError):
        warn("process_peak_rss_mb", "peak RSS unavailable on this runtime", "UNKNOWN")
    
    w1_before = model.token_embedding.copy()
    model.save_weights('/tmp/_ceiling_bench_test.npz')
    model.load_weights('/tmp/_ceiling_bench_test.npz')
    max_diff = float(np.max(np.abs(model.token_embedding - w1_before)))
    check("weight_persistence", max_diff == 0.0, "diff=0.0", f"diff={max_diff:.10f}")
    try:
        os.remove('/tmp/_ceiling_bench_test.npz')
    except OSError:
        pass
    
    engine = AmaranthEngine(ensemble_vote_method='weighted', ensemble_top_k=3)
    engine.register_expert('e1', 'test', lambda x: 10.0, weight=1.0)
    engine.register_expert('e2', 'test', lambda x: 20.0, weight=0.5)
    engine.register_expert('e3', 'test', lambda x: 30.0, weight=0.2)
    result = engine.ensemble(input_data=0)
    expected = (10.0*1.0 + 20.0*0.5 + 30.0*0.2) / (1.0+0.5+0.2)
    fused = result['fused_prediction']
    check("ensemble_weighted_avg", abs(fused - expected) < 0.1,
          f"{expected:.2f}", f"{fused:.2f}")

    cb = CircuitBreaker(failure_threshold=3, recovery_timeout=30.0)
    expert_obj = Expert("persist_test", "test", lambda x: x, circuit_breaker=cb)
    for _ in range(3):
        try:
            expert_obj.circuit_breaker.call(lambda: (_ for _ in ()).throw(RuntimeError("x")))
        except RuntimeError:
            pass
    d = expert_obj.to_dict()
    restored = Expert.from_dict(d, lambda x: x)
    check("circuit_breaker_restore", restored.circuit_breaker.state == "open",
          "open after 3 failures", restored.circuit_breaker.state)
    
    print(f"  Baseline: {PASS} pass, {FAIL} fail, {WARN} warn")


# ══════════════════════════════════════════════════════════════════════════
# T4: Memory
# ══════════════════════════════════════════════════════════════════════════

def run_memory_analysis():
    print("\n=== T4: MEMORY FOOTPRINT ===")
    
    gc.collect()
    obj_before = len(gc.get_objects())
    
    arch = CeilingArchitecture()
    arch.register_expert("tft", "traffic", lambda x: 1.0)
    arch.register_expert("waf", "security", lambda x: 0.5)
    
    gc.collect()
    obj_after = len(gc.get_objects())
    obj_delta = obj_after - obj_before
    
    gc.collect()
    objects_before_tick = len(gc.get_objects())
    for _ in range(100):
        arch.tick()
    gc.collect()
    objects_after_tick = len(gc.get_objects())
    tick_obj_delta = objects_after_tick - objects_before_tick
    
    gc.collect()
    objects_before_infer = len(gc.get_objects())
    for _ in range(100):
        arch.infer("traffic", [0.5] * 8)
    gc.collect()
    objects_after_infer = len(gc.get_objects())
    infer_obj_delta = objects_after_infer - objects_before_infer
    
    check("memory_arch_instantiation", obj_delta < 5000,
          "<5000 new objects", f"{obj_delta} new objects")
    check("memory_per_tick", tick_obj_delta < 100,
          "<100 leaked per 100 ticks", f"{tick_obj_delta} leaked after 100 ticks")
    check("memory_per_infer", infer_obj_delta < 100,
          "<100 leaked per 100 infers", f"{infer_obj_delta} leaked after 100 infers")
    
    import logging
    root_logger = logging.getLogger()
    handler_count = len(root_logger.handlers)
    check("logging_handlers", handler_count <= 5, "<=5 handlers",
          f"{handler_count} handlers")


# ══════════════════════════════════════════════════════════════════════════
# T2: Stability (1000 ticks)
# ══════════════════════════════════════════════════════════════════════════

def run_stability():
    print("\n=== T2: LONG-RUNNING STABILITY (1000 ticks) ===")
    
    arch = CeilingArchitecture()
    arch.register_expert("tft", "traffic", lambda x: 1.0)
    arch.register_expert("waf", "security", lambda x: 0.5)
    arch.register_expert("autoencoder", "anomaly", lambda x: 0.0)
    arch.register_expert("resource", "resource", lambda x: [0.5, 0.3, 0.7])
    arch.register_expert("bandit", "routing", lambda x: 0.7)
    
    budgets_history: List[float] = []
    completed_ticks = 0
    neuroplastic_ticks = 0
    metalania_ticks = 0
    start = time.time()
    
    for i in range(1000):
        # Force every tick to execute (override real-time interval guards)
        arch.last_neuroplastic_tick = 0
        arch.last_metalania_tick = 0
        
        load = 0.3 + 0.6 * (math.sin(2 * math.pi * i / 200) * 0.5 + 0.5)
        arch.system_load = load
        
        if i % 3 == 0:
            arch.metalania.observe_model("tft", {
                "accuracy": max(0.1, 1.0 - load * 0.5),
                "latency_ms": 10 + load * 20,
                "drift_score": load * 0.3,
                "data_volume": 10,
            })
        
        result = arch.tick()
        completed_ticks += 1
        if result["neuroplastic"]["budget"]:
            neuroplastic_ticks += 1
            total_budget = sum(result["neuroplastic"]["budget"].values())
            budgets_history.append(total_budget)
        if result["metalania"].get("check"):
            metalania_ticks += 1
    
    elapsed = time.time() - start
    
    check("stability_completed_ticks", completed_ticks == 1000 and math.isfinite(elapsed) and elapsed >= 0,
          "1000 completed synthetic ticks", f"{completed_ticks} ticks in {elapsed:.1f}s")
    check("stability_neuroplastic_ticks", neuroplastic_ticks >= 950,
          ">=950 neuroplastic ops (should fire almost every tick with forced timing)",
          f"{neuroplastic_ticks} ops")
    check("stability_metalania_ticks", metalania_ticks >= 950,
          ">=950 metalania checks (should fire almost every tick with forced timing)",
          f"{metalania_ticks} checks")
    check("stability_budgets_positive", all(b > 0 for b in budgets_history),
          "all budgets > 0", f"min={min(budgets_history):.0f}" if budgets_history else "N/A")
    
    if budgets_history:
        mean_b = np.mean(budgets_history)
        std_b = np.std(budgets_history)
        cv = std_b / (mean_b + 1e-10)
        check("stability_budget_convergence", cv < 0.5,
              "CV < 0.5", f"CV={cv:.3f}")
    
    status = arch.get_status()
    ml_status = status.get("metalania", {})
    check("stability_drift_alarms_tracked", "drift_alarms" in ml_status,
          "drift_alarms key exists", "present")
    
    print(f"  1000 ticks in {elapsed:.1f}s ({elapsed/1000*1000:.2f}ms/tick)")


# ══════════════════════════════════════════════════════════════════════════
# T3: Inference throughput
# ══════════════════════════════════════════════════════════════════════════

def run_inference_benchmark():
    print("\n=== T3: INFERENCE THROUGHPUT ===")
    
    arch = CeilingArchitecture()
    
    def tft_model(x):
        if isinstance(x, list):
            x = np.array(x, dtype=np.float32)
        return float(np.mean(x)) if hasattr(x, 'mean') else float(x) * 0.5
    
    def waf_model(x):
        if isinstance(x, list):
            return 0.8 if sum(x) > 0 else 0.2
        return 0.5
    
    def resource_model(x):
        if isinstance(x, list):
            if len(x) >= 3:
                return [x[0] * 1.5, x[1] * 1.2, x[2] * 0.8]
            return [v * 1.5 for v in x]
        return [0.5, 0.3, 0.7]
    
    arch.register_expert("tft", "traffic", tft_model)
    arch.register_expert("waf", "security", waf_model)
    arch.register_expert("resource", "resource", resource_model)
    
    # Warmup
    arch.infer("traffic", [0.5] * 8)
    arch.infer("security", [0.9] * 8)
    arch.infer("resource", [0.3, 0.7, 0.5, 0.2, 0.1, 0.0, 0.0, 0.0])
    
    latencies = []
    start = time.time()
    for i in range(100):
        domain = ["traffic", "security", "resource"][i % 3]
        features = [0.5 + 0.3 * math.sin(i * 0.1)] * 8
        t0 = time.perf_counter()
        result = arch.infer(domain, features)
        t1 = time.perf_counter()
        latencies.append((t1 - t0) * 1000)
    total_real = time.time() - start
    
    mean_lat = float(np.mean(latencies))
    med_lat = float(np.median(latencies))
    p99_lat = float(np.percentile(latencies, 99))
    
    # Scale to 0.01 core: full core speed * 100 (0.01 core = 100x slower)
    _01core_20tok = 20 * mean_lat * 100 / 1000  # in seconds
    
    check("inference_mean_latency", mean_lat < 200,
          "<200ms per inference", f"{mean_lat:.2f}ms")
    check("inference_p99_latency", p99_lat < 1000,
          "<1000ms p99", f"{p99_lat:.2f}ms")
    warn("synthetic_expert_linear_projection",
         "modeled 100x latency scaling for 20 synthetic calls; no CPU quota or token generation measured",
         f"{_01core_20tok:.2f}s")
    check("inference_100_inferences", total_real < 30,
          "<30s for 100 inferences", f"{total_real:.2f}s")
    print(f"  Latency: mean={mean_lat:.1f}ms, median={med_lat:.1f}ms, p99={p99_lat:.1f}ms")
    print(f"  Modeled 20 synthetic calls at 100x measured latency: {_01core_20tok:.2f}s")





# ══════════════════════════════════════════════════════════════════════════
# T6: Verdict
# ══════════════════════════════════════════════════════════════════════════

def generate_verdict():
    print("\n=== T6: CEILING-LEVEL VERDICT ===")
    print()
    
    overall_pass = 0
    overall_fail = 0
    overall_warn = 0
    
    verdict_rows = []
    for name, m in sorted(METRICS.items()):
        if m["status"] == "PASS":
            overall_pass += 1
        elif m["status"] == "FAIL":
            overall_fail += 1
        elif m["status"] == "WARN":
            overall_warn += 1
        verdict_rows.append((name, m["status"], m["measured"], m.get("target", "")))
    
    header = f"{'Dimension':45s} {'Verdict':8s} {'Measured':30s} {'Target':30s}"
    print(header)
    print("-" * 115)
    for name, status, measured, target in verdict_rows:
        print(f"{name:45s} {status:8s} {str(measured):30s} {str(target):30s}")
    
    total = overall_pass + overall_fail + overall_warn
    if total == 0:
        score = 0
    else:
        score = int(overall_pass / total * 100)
    
    print()
    print(f"  Overall score: {score}/100")
    print(f"  PASS: {overall_pass}  FAIL: {overall_fail}  WARN: {overall_warn}  Total: {total}")
    
    if ERRORS:
        print()
        print("  FAILURES:")
        for e in ERRORS:
            print(f"    {e}")
    
    print()
    if overall_fail == 0 and overall_warn == 0:
        print('  +------------------------------------------+')
        print('  |  CEILING-LEVEL: ARCHITECTURE            |')
        print('  |  APPROACHING CEILING (score >= 80)      |')
        print('  +------------------------------------------+')
        print()
        print('  The checks in this run passed; this is not a production or constrained-CPU certification.')
    else:
        print("  CEILING NOT REACHED - failing dimensions need closure.")
    
    return {
        "scope": "Synthetic expert microbenchmarks; projections are warnings, not measured CPU-constrained token generation.",
        "score": score,
        "pass": overall_pass,
        "fail": overall_fail,
        "warn": overall_warn,
        "total": total,
        "metrics": METRICS,
        "errors": ERRORS,
    }


if __name__ == "__main__":
    print("=" * 80)
    print("CEILING-LEVEL VERIFICATION HARNESS")
    print("=" * 80)
    
    run_baseline()
    run_memory_analysis()
    run_stability()
    run_inference_benchmark()
    verdict = generate_verdict()
    
    out_path = os.path.join(
        os.path.dirname(__file__), '..', 'vault', 'verification', 'vps-manager', 'test_results',
        time.strftime('%Y-%m-%dT%H%M%SZ_ceiling_verdict.json', time.gmtime())
    )
    os.makedirs(os.path.dirname(out_path), exist_ok=True)
    with open(out_path, 'w') as f:
        json.dump(verdict, f, indent=2, default=str)
    print(f"\nResults saved: {out_path}")
    
    sys.exit(0 if verdict["total"] > 0 and verdict["fail"] == 0 and verdict["warn"] == 0 else 1)
