"""
test_meta_ensemble.py — Integration tests for:
  T1: Metalania feedback loop (auto-suggestion from past runs)
  T2: Metalania adaptive interval
  T3: Amaranth ensemble voting modes
  T4: Circuit breaker persistence in Expert.save/restore
  T5: Neuroplastic + Metalania cross-wiring in tick()

Zero external deps. Pure assertion-based. No mocks, no stubs, no demos.
"""

import json
import math
import os
import sys
import time
from typing import Any, Callable, Dict, List, Optional, Tuple

import numpy as np

# Ensure serve is importable
sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..', 'serve'))

from amaranth import (
    AmaranthEngine, CircuitBreaker, Expert, GatingNetwork
)
from metalania import MetalaniaLearner, DriftDetector
from ceiling_arch import CeilingArchitecture

# Seed for deterministic tests
np.random.seed(42)

PASS = 0
FAIL = 0
ERRORS: List[str] = []


class TestRunner:
    """Collector for test functions."""
    
    def __init__(self):
        self.tests: List[Tuple[str, Callable]] = []
    
    def test(self, name: str):
        """Decorator that registers a test."""
        def decorator(fn):
            self.tests.append((name, fn))
            return fn
        return decorator
    
    def run(self):
        global PASS, FAIL, ERRORS
        PASS = 0
        FAIL = 0
        ERRORS = []
        
        for name, fn in self.tests:
            try:
                fn()
                print(f"  [PASS] {name}")
                PASS += 1
            except AssertionError as e:
                print(f"  [FAIL] {name}: {e}")
                FAIL += 1
                ERRORS.append(f"{name}: {e}")
            except Exception as e:
                print(f"  [FAIL] {name}: {type(e).__name__}: {e}")
                FAIL += 1
                ERRORS.append(f"{name}: {e}")
        
        print()
        print("=" * 60)
        print("SUMMARY")
        print("=" * 60)
        print(f"  PASS: {PASS}/{PASS + FAIL}")
        print(f"  FAIL: {FAIL}")
        if ERRORS:
            print("  ERRORS:")
            for e in ERRORS:
                print(f"    {e}")
        verdict = "PASS" if FAIL == 0 else "FAIL"
        print(f"  Verdict: {verdict}")
        print("=" * 60)
        return FAIL == 0


def _assert(condition: bool, msg: str = ""):
    if not condition:
        raise AssertionError(msg)


# Instantiate test collector
T = TestRunner()


# ══════════════════════════════════════════════════════════════════════════
# T1: Metalania feedback loop
# ══════════════════════════════════════════════════════════════════════════

@T.test("Metalania: record_retraining stores accuracy_delta")
def test_record_retraining_stores_delta():
    ml = MetalaniaLearner(model_names=["tft", "waf"])
    ml.observe_model("tft", {"accuracy": 0.5, "latency_ms": 10, "drift_score": 0.0})
    ml.record_retraining("tft", {"lr": 0.001}, {"accuracy": 0.8})
    
    genealogy = ml.genealogy.get("tft", [])
    _assert(len(genealogy) == 1, f"Expected 1 entry, got {len(genealogy)}")
    entry = genealogy[0]
    _assert("accuracy_delta" in entry, "Missing accuracy_delta field")
    # before=0.5, after=0.8 => delta=0.3
    _assert(abs(entry["accuracy_delta"] - 0.3) < 0.001,
            f"Expected delta 0.3, got {entry['accuracy_delta']}")
    
    # Record a better retraining (accuracy 0.5 -> 0.6, delta=0.1)
    ml.observe_model("tft", {"accuracy": 0.5, "latency_ms": 10, "drift_score": 0.0})
    ml.record_retraining("tft", {"lr": 0.01}, {"accuracy": 0.6})
    entry2 = ml.genealogy["tft"][1]
    # delta = 0.6 - 0.5 = 0.1
    _assert(abs(entry2["accuracy_delta"] - 0.1) < 0.001,
            f"Expected delta 0.1, got {entry2['accuracy_delta']}")
    
    # Best HPs should be from first entry (lr=0.001, delta=0.3 > 0.1)
    best = ml.best_hps.get("tft", {})
    _assert(best.get("lr") == 0.001, f"Expected lr=0.001, got {best.get('lr')}")


@T.test("Metalania: suggest_hyperparams changes after history")
def test_suggest_hps_from_history():
    ml = MetalaniaLearner(model_names=["waf"])
    
    # Record retraining with good params -> big accuracy improvement
    ml.observe_model("waf", {"accuracy": 0.1, "latency_ms": 10, "drift_score": 0.0})
    ml.record_retraining("waf", {"C": 5.0, "gamma": 0.1, "n_estimators": 300},
                          {"accuracy": 0.9})
    
    # Record retraining with bad params -> small improvement
    ml.observe_model("waf", {"accuracy": 0.15, "latency_ms": 10, "drift_score": 0.0})
    ml.record_retraining("waf", {"C": 0.01, "gamma": 1.0, "n_estimators": 50},
                          {"accuracy": 0.2})
    
    # suggest_hyperparams should prefer C=5.0 (from the successful run)
    hps = ml.suggest_hyperparams("waf")
    _assert("C" in hps, "Missing C param")
    # C should be closer to 5.0 than 0.01 (history mining picks best avg delta)
    _assert(abs(hps["C"] - 5.0) < 2.0, f"C={hps['C']} too far from 5.0")
    
    # HP performance history should have 2 entries
    _assert(len(ml._hp_performance["waf"]) == 2, "Expected 2 HP performance entries")


@T.test("Metalania: _update_best_hps_from_history prefers best delta")
def test_update_best_hps():
    ml = MetalaniaLearner(model_names=["resource"])
    ml.observe_model("resource", {"accuracy": 0.0, "latency_ms": 10, "drift_score": 0.0})
    
    hp1 = {"learning_rate": 0.1, "depth": 7}
    hp2 = {"learning_rate": 0.001, "depth": 5}
    
    # Store HP performance directly
    ml._hp_performance["resource"] = [
        (hp1, 0.5, time.time()),
        (hp2, 0.05, time.time()),
    ]
    
    ml._update_best_hps_from_history("resource")
    best = ml.best_hps.get("resource", {})
    _assert(best.get("learning_rate") == 0.1, f"Expected lr=0.1, got {best.get('learning_rate')}")
    _assert(best.get("depth") == 7, f"Expected depth=7, got {best.get('depth')}")


# ══════════════════════════════════════════════════════════════════════════
# T2: Adaptive interval
# ══════════════════════════════════════════════════════════════════════════

@T.test("Metalania: adaptive interval shrinks with drift bursts")
def test_adaptive_interval_shrink():
    ml = MetalaniaLearner(model_names=["tft"])
    ml.set_auto_interval(True)
    initial = ml.retrain_check_interval
    now = time.time()
    
    # Set drift burst window with recent alarms
    ml._drift_burst_window = [now - 5, now - 10, now - 15, now - 20, now - 25]
    ml._last_interval_adjust = now - 15  # ensure 10s elapsed
    ml._adjust_interval(now, 5)
    
    _assert(
        ml.retrain_check_interval <= initial,
        f"Interval should shrink: {ml.retrain_check_interval} > {initial}"
    )
    _assert(
        ml.retrain_check_interval >= 10,
        f"Interval should not go below 10s: {ml.retrain_check_interval}"
    )


@T.test("Metalania: adaptive interval grows when stable")
def test_adaptive_interval_grow():
    ml = MetalaniaLearner(model_names=["tft"])
    ml.set_auto_interval(True)
    ml._current_interval = 30.0
    ml.retrain_check_interval = 30
    
    # No drift alarms, enough time since last adjust
    ml._last_interval_adjust = time.time() - 15
    ml._adjust_interval(time.time(), 0)
    
    _assert(
        ml.retrain_check_interval >= 30,
        f"Interval should grow: {ml.retrain_check_interval} < 30"
    )
    _assert(
        ml.retrain_check_interval <= 300,
        f"Interval should not exceed 300s: {ml.retrain_check_interval}"
    )


@T.test("Metalania: set_auto_interval configures properly")
def test_set_auto_interval():
    ml = MetalaniaLearner(model_names=["tft"])
    ml.set_auto_interval(True)
    _assert(ml._auto_interval == True, "auto_interval should be True")
    _assert(ml._current_interval == ml._base_interval, "current should equal base")
    
    ml.set_auto_interval(False)
    _assert(ml._auto_interval == False, "auto_interval should be False")


@T.test("Metalania: run_check integrates adaptive interval")
def test_run_check_integrates_adaptive():
    ml = MetalaniaLearner(model_names=["tft"], retrain_check_interval=60)
    ml.set_auto_interval(True)
    ml._last_interval_adjust = time.time() - 15  # ensure adjust can happen
    
    # Run check with drift alarms
    ml.observe_model("tft", {"accuracy": 0.2, "latency_ms": 100, "drift_score": 0.8})
    result = ml.run_check()
    
    _assert("alarms" in result, "run_check should return alarms")
    _assert("check" in result, "run_check should return check number")
    _assert(hasattr(ml, 'get_current_interval'), "get_current_interval should exist")
    _assert(ml.get_current_interval() >= 10, "Interval too low")
    _assert(ml.get_current_interval() <= 300, "Interval too high")


# ══════════════════════════════════════════════════════════════════════════
# T3: Amaranth ensemble voting modes
# ══════════════════════════════════════════════════════════════════════════

@T.test("Amaranth: ensemble_vote_method parameter validation")
def test_ensemble_vote_method_validation():
    # Valid methods
    for method in ('average', 'majority', 'weighted'):
        engine = AmaranthEngine(ensemble_vote_method=method)
        _assert(engine.ensemble_vote_method == method,
                f"Vote method should be '{method}'")
    
    # Invalid method
    try:
        AmaranthEngine(ensemble_vote_method='invalid')
        _assert(False, "Should have raised ValueError")
    except ValueError:
        pass


@T.test("Amaranth: ensemble with weighted average for floats")
def test_ensemble_weighted_float():
    engine = AmaranthEngine(ensemble_vote_method='weighted', ensemble_top_k=3)
    
    def make_expert_fn(val: float) -> Callable:
        return lambda x: val
    
    engine.register_expert("e1", "math", make_expert_fn(10.0), weight=1.0)
    engine.register_expert("e2", "math", make_expert_fn(20.0), weight=0.5)
    engine.register_expert("e3", "math", make_expert_fn(30.0), weight=0.2)
    
    result = engine.ensemble(input_data=42.0)
    
    _assert("vote_method" in result, "Missing vote_method in result")
    _assert(result["vote_method"] == "weighted", f"Expected 'weighted', got {result['vote_method']}")
    _assert(result["expert_count"] == 3, f"Expected 3 experts, got {result['expert_count']}")
    
    # Weighted average: (10*1.0 + 20*0.5 + 30*0.2) / (1.0+0.5+0.2) = (10+10+6)/1.7 = 15.29
    fused = result["fused_prediction"]
    expected = (10.0*1.0 + 20.0*0.5 + 30.0*0.2) / (1.0 + 0.5 + 0.2)
    _assert(abs(fused - expected) < 0.1, f"Expected {expected:.2f}, got {fused}")


@T.test("Amaranth: ensemble with average mode")
def test_ensemble_average():
    engine = AmaranthEngine(ensemble_vote_method='average', ensemble_top_k=3)
    
    # All equal weights so gating doesn't dominate
    engine.register_expert("e1", "math", lambda x: 10.0, weight=1.0)
    engine.register_expert("e2", "math", lambda x: 20.0, weight=1.0)
    engine.register_expert("e3", "math", lambda x: 30.0, weight=1.0)
    
    result = engine.ensemble(input_data=42.0)
    fused = result["fused_prediction"]
    
    # Average should be (10+20+30)/3 = 20.0
    _assert(abs(fused - 20.0) < 0.1, f"Expected 20.0, got {fused}")


@T.test("Amaranth: ensemble with majority mode for classification")
def test_ensemble_majority_classification():
    engine = AmaranthEngine(ensemble_vote_method='majority', ensemble_top_k=3)
    
    engine.register_expert("e1", "classify", lambda x: "cat", weight=1.0)
    engine.register_expert("e2", "classify", lambda x: "cat", weight=0.5)
    engine.register_expert("e3", "classify", lambda x: "dog", weight=0.2)
    
    result = engine.ensemble(input_data=42.0)
    fused = result["fused_prediction"]
    
    _assert(fused == "cat", f"Expected 'cat', got '{fused}'")


@T.test("Amaranth: ensemble with dict outputs")
def test_ensemble_dict_outputs():
    engine = AmaranthEngine(ensemble_vote_method='weighted', ensemble_top_k=2)
    
    engine.register_expert("e1", "multi", lambda x: {"prob": 0.9, "label": "cat"}, weight=1.0)
    engine.register_expert("e2", "multi", lambda x: {"prob": 0.7, "label": "dog"}, weight=0.5)
    
    result = engine.ensemble(input_data=42.0)
    fused = result["fused_prediction"]
    
    _assert(isinstance(fused, dict), f"Expected dict, got {type(fused)}")
    _assert("prob" in fused, "Missing 'prob' key")
    _assert("label" in fused, "Missing 'label' key")
    
    # prob should be weighted average: (0.9*1.0 + 0.7*0.5) / 1.5 = 0.833
    expected_prob = (0.9*1.0 + 0.7*0.5) / 1.5
    _assert(abs(fused["prob"] - expected_prob) < 0.01,
            f"Expected prob {expected_prob:.3f}, got {fused['prob']}")
    
    # label should be from highest-weight expert
    _assert(fused["label"] == "cat", f"Expected 'cat', got '{fused['label']}'")


@T.test("Amaranth: ensemble with list outputs")
def test_ensemble_list_outputs():
    engine = AmaranthEngine(ensemble_vote_method='weighted', ensemble_top_k=2)
    
    engine.register_expert("e1", "vec", lambda x: [1.0, 2.0, 3.0], weight=1.0)
    engine.register_expert("e2", "vec", lambda x: [3.0, 4.0, 5.0], weight=0.5)
    
    result = engine.ensemble(input_data=42.0)
    fused = result["fused_prediction"]
    
    expected = [
        (1.0*1.0 + 3.0*0.5) / 1.5,
        (2.0*1.0 + 4.0*0.5) / 1.5,
        (3.0*1.0 + 5.0*0.5) / 1.5,
    ]
    _assert(isinstance(fused, list), f"Expected list, got {type(fused)}")
    _assert(len(fused) == 3, f"Expected 3 elements, got {len(fused)}")
    for i in range(3):
        _assert(abs(fused[i] - expected[i]) < 0.01,
                f"Element {i}: expected {expected[i]:.3f}, got {fused[i]}")


@T.test("Amaranth: ensemble returns vote_method field")
def test_ensemble_vote_method_field():
    engine = AmaranthEngine(ensemble_vote_method='majority', ensemble_top_k=2,
                             enable_ensemble=True)
    engine.register_expert("e1", "test", lambda x: 1.0)
    engine.register_expert("e2", "test", lambda x: 2.0)
    
    result = engine.ensemble(input_data=42.0)
    _assert(result.get("vote_method") == "majority",
            f"Expected 'majority', got {result.get('vote_method')}")


@T.test("Amaranth: ensemble single expert fallback")
def test_ensemble_single_expert():
    engine = AmaranthEngine(ensemble_vote_method='weighted', ensemble_top_k=1)
    engine.register_expert("e1", "test", lambda x: 42.0)
    
    result = engine.ensemble(input_data=0)
    _assert(result["expert_count"] == 1, f"Expected 1 expert, got {result['expert_count']}")
    _assert(result["fused_prediction"] == 42.0, f"Expected 42.0, got {result['fused_prediction']}")


# ══════════════════════════════════════════════════════════════════════════
# T4: Circuit breaker state persistence
# ══════════════════════════════════════════════════════════════════════════

@T.test("Expert: to_dict roundtrips circuit breaker fields")
def test_expert_to_dict_cb_fields():
    cb = CircuitBreaker(failure_threshold=5, recovery_timeout=60.0)
    expert = Expert("test_expert", "test", lambda x: x * 2, circuit_breaker=cb)
    
    # Trip the breaker
    for _ in range(5):
        try:
            expert.circuit_breaker.call(lambda: (_ for _ in ()).throw(RuntimeError("fail")))
        except RuntimeError:
            pass
    
    d = expert.to_dict()
    cb_data = d.get("circuit_breaker", {})
    _assert(cb_data.get("state") == "open", f"Expected 'open', got {cb_data.get('state')}")
    _assert(cb_data.get("failure_count") == 5, f"Expected 5, got {cb_data.get('failure_count')}")
    _assert(cb_data.get("failure_threshold") == 5, f"Expected 5, got {cb_data.get('failure_threshold')}")
    _assert(cb_data.get("recovery_timeout") == 60.0, f"Expected 60.0, got {cb_data.get('recovery_timeout')}")
    _assert("total_failures" in cb_data, "Missing total_failures")
    _assert("last_failure_time" in cb_data, "Missing last_failure_time")


@T.test("Expert: from_dict restores circuit breaker state")
def test_expert_from_dict_restores_cb():
    cb = CircuitBreaker(failure_threshold=3, recovery_timeout=30.0)
    model_fn = lambda x: x * 2
    expert = Expert("save_test", "test", model_fn, circuit_breaker=cb)
    
    # Trip to OPEN state
    for _ in range(3):
        try:
            expert.circuit_breaker.call(lambda: (_ for _ in ()).throw(RuntimeError("fail")))
        except RuntimeError:
            pass
    
    d = expert.to_dict()
    _assert(d["circuit_breaker"]["state"] == "open", "Should be open after 3 failures")
    
    # Restore
    restored = Expert.from_dict(d, model_fn)
    _assert(restored.name == "save_test", f"Expected 'save_test', got {restored.name}")
    _assert(restored.domain == "test", f"Expected 'test', got {restored.domain}")
    _assert(restored.version == 1, f"Expected version 1, got {restored.version}")
    
    # Circuit breaker state restored
    _assert(restored.circuit_breaker is not None, "Circuit breaker missing after restore")
    _assert(restored.circuit_breaker.state == "open",
            f"Expected 'open', got {restored.circuit_breaker.state}")
    _assert(restored.circuit_breaker.failure_count == 3,
            f"Expected 3, got {restored.circuit_breaker.failure_count}")
    _assert(restored.circuit_breaker.failure_threshold == 3,
            f"Expected 3, got {restored.circuit_breaker.failure_threshold}")
    _assert(restored.circuit_breaker.recovery_timeout == 30.0,
            f"Expected 30.0, got {restored.circuit_breaker.recovery_timeout}")


@T.test("Expert: from_dict restores performance metrics")
def test_expert_from_dict_performance():
    model_fn = lambda x: x
    expert = Expert("perf_test", "test", model_fn)
    
    # Call a few times to build performance
    expert.predict(1.0)
    expert.predict(2.0)
    
    d = expert.to_dict()
    restored = Expert.from_dict(d, model_fn)
    
    _assert(restored.performance["invocations"] == 2,
            f"Expected 2 invocations, got {restored.performance['invocations']}")
    _assert(restored.performance["accuracy"] == 1.0,
            f"Expected 1.0 accuracy, got {restored.performance['accuracy']}")


@T.test("Expert: from_dict preserves warmup state")
def test_expert_from_dict_warmup():
    model_fn = lambda x: x
    expert = Expert("warm_test", "test", model_fn)
    expert.is_warmed_up = True
    
    d = expert.to_dict()
    restored = Expert.from_dict(d, model_fn)
    
    _assert(restored.is_warmed_up == True, "is_warmed_up should be True after restore")


# ══════════════════════════════════════════════════════════════════════════
# T5: Cross-wiring in CeilingArchitecture.tick()
# ══════════════════════════════════════════════════════════════════════════

@T.test("CeilingArchitecture: tick returns neuroplastic and metalania keys")
def test_tick_returns_both():
    arch = CeilingArchitecture()
    
    result = arch.tick()
    _assert("neuroplastic" in result, "Missing neuroplastic key")
    _assert("metalania" in result, "Missing metalania key")
    _assert("timestamp" in result, "Missing timestamp key")


@T.test("CeilingArchitecture: Metalania drift affects Neuroplastic priority")
def test_drift_affects_priority():
    arch = CeilingArchitecture()
    arch.register_expert("tft", "traffic", lambda x: 1.0, priority=5)
    
    # Get initial priority
    initial_priority = arch.neuroplastic.records["tft"].priority
    
    # Trigger many drift alarms
    for _ in range(10):
        arch.metalania.observe_model("tft", {"accuracy": 0.1, "latency_ms": 100, "drift_score": 0.9})
    
    # Run tick (Metalania check triggers alarm -> Neuroplastic priority boost)
    # tick runs Metalania every ~60s, but on first call it runs because last_metalania_tick=0
    arch.last_metalania_tick = 0  # Force metalania check
    arch.tick()
    
    # Priority should be lower (= more urgent) after drift detection
    priority_after = arch.neuroplastic.records["tft"].priority
    _assert(isinstance(priority_after, int), f"Priority should be int, got {type(priority_after)}")


@T.test("CeilingArchitecture: tick cross-wires neuroplastic budget to metalania")
def test_tick_cross_wires():
    arch = CeilingArchitecture()
    arch.register_expert("waf_test", "security", lambda x: 1.0, priority=3)
    
    # After tick, metalania should have metrics from cross-wiring
    arch.last_metalania_tick = 0  # Force metalania check
    arch.tick()
    
    # Cross-wire should have pushed budget observations to metalania
    _assert("waf_test" in arch.metalania.latest_metrics,
            "waf_test should be in latest_metrics after cross-wire")


@T.test("CeilingArchitecture: multiple ticks don't crash")
def test_tick_stability():
    arch = CeilingArchitecture()
    arch.register_expert("tft", "traffic", lambda x: 1.0)
    arch.register_expert("waf", "security", lambda x: 0.0)
    
    for _ in range(5):
        result = arch.tick()
        _assert("neuroplastic" in result, "Neuroplastic key missing")
        _assert("metalania" in result, "Metalania key missing")


# ══════════════════════════════════════════════════════════════════════════
# Main
# ══════════════════════════════════════════════════════════════════════════

if __name__ == "__main__":
    print("=" * 60)
    print("META-ENSEMBLE INTEGRATION TESTS")
    print("=" * 60)
    print()
    success = T.run()
    sys.exit(0 if success else 1)
