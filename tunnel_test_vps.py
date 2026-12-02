import urllib.request, json, sys

proxy = urllib.request.ProxyHandler({"http": "localhost:8080"})
opener = urllib.request.build_opener(proxy)
urllib.request.install_opener(opener)

# Test 1: reach ML via proxy using 127.0.0.1 (not localhost - forces WS tunnel)
try:
    r = urllib.request.urlopen("http://127.0.0.1:9010/health", timeout=10)
    print("PASS proxy_to_127: " + str(r.status))
except Exception as e:
    print("FAIL proxy_to_127: " + str(e)[:120])

# Test 2: reach ML via proxy using localhost (bypasses tunnel, direct dial)
try:
    r = urllib.request.urlopen("http://localhost:9010/health", timeout=10)
    print("PASS proxy_to_local: " + str(r.status))
except Exception as e:
    print("FAIL proxy_to_local: " + str(e)[:120])

# Test 3: get proxy status
try:
    r = urllib.request.urlopen("http://localhost:9090/", timeout=10)
    print("PASS proxy_status: " + r.read().decode()[:200])
except Exception as e:
    print("FAIL proxy_status: " + str(e)[:120])

sys.stdout.flush()
