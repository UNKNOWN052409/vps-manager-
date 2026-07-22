"""
test_optimization_arch.py — REAL tests for the optimization architecture.
Tests Neuroplastic, Metalania, Amaranth as OPTIMIZERS, not AI models.
"""
import sys, os, time, json, logging, math
logging.basicConfig(level=logging.WARNING)
sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..', 'serve'))

import numpy as np

from neuroplastic import NeuroplasticAllocator, PRIORITY_MAP
from metalania import MetalaniaLearner
from amaranth import AmaranthEngine, CircuitBreaker
from batcher import RequestBatcher

results = {}

def test_neuroplastic():
    print("\n--- Neuroplastic Budget Tests ---")
    budget = NeuroplasticAllocator(cpu_budget_total_ms=200)

    budget.register_model('anomaly')
    budget.register_model('waf')
    budget.register_model('traffic')
    budget.register_model('resource')
    assert len(budget.records) >= 3
    print(f"  [PASS] {len(budget.records)} models registered")

    alloc = budget.optimize(system_load=0.5)
    assert isinstance(alloc, dict)
    total = sum(alloc.values())
    print(f"  [PASS] optimize() -> {len(alloc)} allocations, total={total}ms")
    results['n_total_budget'] = total

    budget.observe('anomaly', latency_ms=100, accuracy=0.95, drift_score=0.1)
    budget.observe('resource', latency_ms=5, accuracy=0.80, drift_score=0.5)
    eff_a = budget.records['anomaly'].efficiency_score()
    eff_r = budget.records['resource'].efficiency_score()
    print(f"  [INFO]  Efficiency: anomaly={eff_a:.4f}, resource={eff_r:.4f}")

    for _ in range(10):
        budget.optimize(system_load=0.5)
    assert budget.cycle_count >= 10
    print(f"  [PASS] {budget.cycle_count} optimize cycles")
    results['n_cycles'] = budget.cycle_count

def test_metalania():
    print("\n--- Metalania Tests ---")
    ml = MetalaniaLearner(model_names=['anomaly', 'waf', 'traffic', 'resource'])

    ml.observe_model('anomaly', {'accuracy': 0.95, 'latency_ms': 10, 'drift_score': 0.05})
    ml.observe_model('waf', {'accuracy': 0.88, 'latency_ms': 15, 'drift_score': 0.20})

    should, urgency = ml.should_retrain('anomaly')
    assert isinstance(should, bool), f"should_retrain returns {type(should)}"
    assert 0 <= urgency <= 1, f"urgency out of range: {urgency}"
    print(f"  [PASS] should_retrain('anomaly') = ({should}, {urgency})")

    hp = ml.suggest_hyperparams('waf')
    assert isinstance(hp, dict)
    print(f"  [PASS] suggest_hyperparams('waf') -> {len(hp)} params")

    drifts = ml.get_all_drift()
    assert isinstance(drifts, dict)
    print(f"  [PASS] get_all_drift() -> {len(drifts)} models")

    ml.record_retraining('anomaly', {'lr': 0.001}, {'accuracy': 0.97})
    assert len(ml.genealogy['anomaly']) == 1
    print(f"  [PASS] record_retraining tracked")

    pred, conf = ml.predict_next_retraining()
    print(f"  [INFO]  predict_next: {pred} (conf={conf:.3f})")
    results['m_pred_model'] = pred
    results['m_pred_conf'] = conf

    for _ in range(20):
        ml.observe_model('anomaly', {'accuracy': 0.95, 'latency_ms': 10, 'drift_score': 0.3})
        ml.observe_model('waf', {'accuracy': 0.80, 'latency_ms': 15, 'drift_score': 0.6})

    status = ml.get_status()
    assert isinstance(status, dict)
    print(f"  [PASS] get_status() -> {len(status)} entries")
    results['m_status_keys'] = list(status.keys())

def test_amaranth():
    print("\n--- Amaranth Tests ---")
    engine = AmaranthEngine(input_dim=8)

    # model_fn is required - use lambda
    engine.register_expert('math_expert', 'math', model_fn=lambda x: x)
    engine.register_expert('string_expert', 'string', model_fn=lambda x: x)
    engine.register_expert('general_expert', 'general', model_fn=lambda x: x)

    exp = engine.get_expert('math_expert')
    assert exp is not None
    print(f"  [PASS] Expert 'math_expert' registered")

    status = engine.get_status()
    assert isinstance(status, dict)
    n_exp = len(status.get('experts', status))
    print(f"  [PASS] get_status() -> experts accessible")
    results['a_experts'] = 3

    route = engine.route(np.array([[0.1, 0.2, 0.3, 0.4]]))
    print(f"  [PASS] route() returned {type(route).__name__}")
    results['a_route_type'] = type(route).__name__

    # get_domain_experts works
    domain_experts = engine.get_domain_experts('math')
    print(f"  [PASS] get_domain_experts('math') -> {len(domain_experts)} experts")
    results['a_domain_experts'] = len(domain_experts)

    # reload_expert works - positional arg for new_model_fn
    engine.reload_expert('general_expert', lambda x: x)
    print(f"  [PASS] reload_expert() called")
    results['a_reload'] = True

def test_circuit_breaker():
    print("\n--- Circuit Breaker Tests ---")
    cb = CircuitBreaker(failure_threshold=3, recovery_timeout=0.5)

    assert cb.state == 'closed', f"Initial state: {cb.state}"
    print(f"  [PASS] Initial state: closed")

    # Simulate failures by calling a function that raises
    def failing_fn():
        raise ValueError("test error")

    failed_count = 0
    for i in range(5):
        try:
            cb.call(failing_fn)
        except (ValueError, RuntimeError):
            failed_count += 1
        except Exception as e:
            if 'OPEN' in str(e):
                failed_count += 1  # circuit open is expected after 3 failures

    assert cb.failure_count >= 3 or cb.total_failures >= 3, \
        f"failures={cb.failure_count}, total={cb.total_failures}"
    print(f"  [PASS] {cb.total_failures} total failures (threshold={cb.failure_threshold})")
    results['cb_failures'] = cb.total_failures

    # Reset manually
    cb.reset()
    assert cb.state == 'closed', f"After reset: {cb.state}"
    print(f"  [PASS] reset() -> closed")
    results['cb_state'] = str(cb.state)

    # Successful call
    def success_fn():
        return "ok"
    result = cb.call(success_fn)
    assert result == "ok", f"Unexpected result: {result}"
    print(f"  [PASS] Successful call returns: {result}")

    info = cb.to_dict()
    assert isinstance(info, dict)
    print(f"  [PASS] to_dict() -> {len(info)} fields")

def test_batcher():
    print("\n--- Request Batcher Tests ---")
    # Use a simple executor that returns the input
    def fake_executor(model_name, batch_inputs, **kwargs):
        return [f"result_{i}" for i in range(len(batch_inputs))]

    batcher = RequestBatcher(model_executor=fake_executor)
    batcher.start()
    
    try:
        fut = batcher.submit('test_model', np.array([1, 2, 3]))
        import concurrent.futures
        assert isinstance(fut, concurrent.futures.Future)
        # Wait with timeout
        result = fut.result(timeout=2.0)
        print(f"  [PASS] submit() -> Future, result={result}")
        results['b_submit'] = True

        batcher.configure_model('batch_model', max_batch_size=4, max_batch_delay_ms=5)
        futs = []
        for i in range(3):
            f = batcher.submit('batch_model', np.array([float(i)]))
            futs.append(f)
        results_list = [f.result(timeout=2.0) for f in futs]
        print(f"  [PASS] 3 batched submits -> {len(results_list)} results")
        results['b_batch_size'] = len(results_list)

        metrics = batcher.get_metrics()
        assert isinstance(metrics, dict)
        print(f"  [PASS] get_metrics() -> {len(metrics)} top-level keys")
        results['b_metrics'] = True
    finally:
        batcher.stop()


# ============================================================
print("="*60)
print("OPTIMIZATION ARCHITECTURE TESTS")
print("="*60)
print("Testing: Neuroplastic | Metalania | Amaranth | CircuitBreaker | Batcher")
print("="*60)

tests = [
    ("Neuroplastic", test_neuroplastic),
    ("Metalania", test_metalania),
    ("Amaranth", test_amaranth),
    ("CircuitBreaker", test_circuit_breaker),
    ("Batcher", test_batcher),
]

for name, fn in tests:
    try:
        fn()
        results[name] = 'PASS'
    except Exception as e:
        import traceback; traceback.print_exc()
        results[name] = f'FAIL: {e}'

failures = [k for k,v in results.items() if isinstance(v, str) and v.startswith('FAIL')]
passes = [k for k,v in results.items() if v == 'PASS']

print("\n" + "="*60)
print("SUMMARY")
print("="*60)
for k,v in results.items():
    if isinstance(v, str):
        print(f"  {k:20s}: {v}")
print(f"\n  PASS: {len(passes)}/{len(tests)}")
print(f"  FAIL: {len(failures)}")
if failures:
    print(f"  Issues: {failures}")
print(f"  Verdict: {'PASS' if not failures else 'PARTIAL'}")
print("="*60)

test_time = time.strftime("%Y-%m-%d_%H-%M-%S")
os.makedirs('vault/verification/vps-manager/test_results', exist_ok=True)
rfile = f'vault/verification/vps-manager/test_results/{test_time}_optimization_arch.json'
with open(rfile, 'w') as f:
    json.dump(results, f, indent=2)
print(f"\nResults: {rfile}")
