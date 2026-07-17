"""Test all ML Engine endpoints end-to-end."""
import sys, os
sys.path.insert(0, os.path.join(os.path.dirname(__file__), '..', 'serve'))

# Fresh import
for k in list(sys.modules.keys()):
    if 'service' in k or 'bandit' in k:
        del sys.modules[k]

import serve.service as svc
import importlib
importlib.reload(svc)
svc.startup()

from fastapi.testclient import TestClient
client = TestClient(svc.app)

# 1. Health
r = client.get('/health')
assert r.status_code == 200
models = r.json()['models']
for name in ('tft', 'autoencoder', 'waf', 'resource'):
    assert models.get(name) == 'loaded', f'{name} not loaded: {models}'
print('OK /health - all models loaded')

# 2. Traffic prediction
r = client.post('/predict/traffic', json={'lookback': [0.5]*240, 'horizon': 12})
assert r.status_code == 200
data = r.json()
n = len(data['predictions'])
assert n == 12, f'expected 12 predictions, got {n}'
assert len(data['p10']) == 12
assert len(data['p90']) == 12
assert data['model'] == 'tft'
print(f'OK /predict/traffic - {n} predictions')

# 3. Anomaly detection
r = client.post('/predict/anomaly', json={'window': [0.1]*24})
assert r.status_code == 200
data = r.json()
assert isinstance(data['anomaly_score'], float)
assert len(data['reconstruction']) == 24
assert isinstance(data['is_anomaly'], bool)
assert isinstance(data['threshold'], float)
print(f'OK /predict/anomaly - score={data["anomaly_score"]:.4f}, anomaly={data["is_anomaly"]}')

# 4. WAF classification - attack
r = client.post('/predict/waf', json={'request': "SELECT * FROM users WHERE 1=1"})
assert r.status_code == 200
data = r.json()
assert isinstance(data['is_attack'], bool)
assert 0 <= data['probability'] <= 1
assert 0 <= data['confidence'] <= 1
print(f'OK /predict/waf (attack) - is_attack={data["is_attack"]}, prob={data["probability"]:.4f}')

# 5. WAF - benign
r = client.post('/predict/waf', json={'request': "Hello, this is a normal request"})
data = r.json()
print(f'OK /predict/waf (benign) - is_attack={data["is_attack"]}, prob={data["probability"]:.4f}')

# 6. Resource prediction
r = client.post('/predict/resource', json={'features': [0.5]*64})
assert r.status_code == 200
data = r.json()
assert 0 <= data['cpu_predicted'] <= 100
assert 0 <= data['ram_predicted'] <= 100
print(f'OK /predict/resource - cpu={data["cpu_predicted"]:.1f}, ram={data["ram_predicted"]:.1f}')

# 7. Contextual Bandit (predict only)
r = client.post('/predict/bandit', json={'context': [0.5, 0.3, 0.8, 0.2, 0.4]})
assert r.status_code == 200
data = r.json()
assert data['action'] in (0, 1, 2)
assert data['action_name'] in ('round_robin', 'least_connections', 'fastest_response')
print(f'OK /predict/bandit - action={data["action"]} ({data["action_name"]})')

# 8. Contextual Bandit (with reward)
r = client.post('/predict/bandit', json={
    'context': [0.5, 0.3, 0.8, 0.2, 0.4],
    'reward': 0.9,
    'action_taken': 1,
})
assert r.status_code == 200
data = r.json()
assert data['stats']['n_predictions'] >= 1
assert data['stats']['avg_reward'] > 0
print(f'OK /predict/bandit (train) - n={data["stats"]["n_predictions"]}, avg_reward={data["stats"]["avg_reward"]:.4f}')

# 9. Bandit stats
r = client.get('/bandit/stats')
assert r.status_code == 200
data = r.json()
assert data['n_predictions'] >= 1
print(f'OK /bandit/stats - {data["n_predictions"]} preds, {data["n_explored"]} explored')

# 10. Edge case: short lookback -> 400
r = client.post('/predict/traffic', json={'lookback': [0.5]*5, 'horizon': 1})
assert r.status_code == 400, f'expected 400 for short lookback, got {r.status_code}'
print(f'OK /predict/traffic (short) - {r.status_code} (expected)')

# 11. Edge case: bandit wrong context size -> 400
r = client.post('/predict/bandit', json={'context': [0.5, 0.3]})
assert r.status_code == 400
print(f'OK /predict/bandit (wrong ctx) - {r.status_code} (expected)')

print()
print('=' * 40)
print('ALL 11 ENDPOINT TESTS PASS')
print('=' * 40)
