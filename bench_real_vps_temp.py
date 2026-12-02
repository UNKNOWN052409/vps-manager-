import json, urllib.request as u, time

def c(p, d=None):
    r = u.Request('http://localhost:9010' + p)
    if d:
        r.data = json.dumps(d).encode()
        r.add_header('Content-Type', 'application/json')
    return json.loads(u.urlopen(r, timeout=10).read())

def t(name, fn):
    t0 = time.time()
    try:
        fn()
        ok = True
    except Exception as e:
        ok = False
    lat = round((time.time()-t0)*1000, 1)
    print('%s: %s %.1fms' % (name, 'PASS' if ok else 'FAIL', lat))
    return {'test': name, 'passed': ok, 'latency_ms': lat, 'error': str(e) if not ok else ''}

out = []
out.append(t('health', lambda: c('/health')))
out.append(t('ceiling', lambda: c('/predict/ceiling', {'request_type':'predict','features':[0.5,0.141,150,0.3,0.2,50,0.1,0.16]})))
out.append(t('bandit', lambda: c('/predict/bandit', {'features':[0.5,0.141,150,0.16,50]})))
out.append(t('status', lambda: c('/predict/ceiling/status')))
out.append(t('anomaly', lambda: c('/predict/anomaly', {'features':[0.5,0.141,150,0.3,0.2,50,0.1,0.16]})))

lats = []
for i in range(10):
    t0 = time.time()
    c('/predict/ceiling', {'request_type':'predict','features':[0.5+i*0.01,0.141,150,0.3,0.2,50,0.1,0.16]})
    lats.append((time.time()-t0)*1000)
avg = sum(lats)/len(lats)
p99 = sorted(lats)[int(len(lats)*0.99)]
print('soak_10: avg=%.1fms p99=%.1fms' % (avg, p99))
out.append({'test':'soak_10','passed':all(l<5000 for l in lats),'avg_ms':round(avg,1),'p99_ms':round(p99,1)})

p = sum(1 for r in out if r.get('passed'))
t = len(out)
print('Score: %d/%d = %.0f/100' % (p, t, p/t*100))
open('/teamspace/studios/this_studio/rvps.json','w').write(json.dumps({'pass':p,'total':t,'score':round(p/t*100),'tests':out}))
print('Done')
