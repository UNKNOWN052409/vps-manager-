#!/usr/bin/env python3
import os, json, time, datetime, sys, traceback
from pathlib import Path

try:
    import urllib3
    urllib3.disable_warnings()
except Exception:
    pass

RESULTS_DIR = Path("/tmp/soak_results")
RESULTS_DIR.mkdir(parents=True, exist_ok=True)
LOG_FILE = RESULTS_DIR / "soak_log.jsonl"
SUMMARY_FILE = RESULTS_DIR / "summary.json"

def collect_metrics():
    try:
        import psutil as p
        return {
            "cpu_percent": p.cpu_percent(interval=1),
            "memory_percent": p.virtual_memory().percent,
            "memory_used_gb": round(p.virtual_memory().used / 1073741824, 2),
            "disk_percent": p.disk_usage('/').percent,
        }
    except Exception:
        return {"error": "no psutil"}

def hit_endpoint(url, timeout=5):
    try:
        import requests
        t0 = time.time()
        r = requests.get(url, timeout=timeout, verify=False)
        lat = (time.time() - t0) * 1000
        return {"ok": r.status_code == 200, "code": r.status_code, "latency_ms": round(lat, 1), "error": None}
    except Exception as e:
        return {"ok": False, "code": None, "latency_ms": None, "error": str(e)[:100]}

print("Soak test starting: " + str(datetime.datetime.utcnow()))
print("Logging to: " + str(LOG_FILE))

count = 0
errors = 0
lat_ml = []
lat_ts = []
start_time = time.time()

while True:
    try:
        row = {
            "ts": str(datetime.datetime.utcnow()),
            "uptime_secs": int(time.time() - start_time)
        }

        r1 = hit_endpoint("http://localhost:9010/health")
        row["ml"] = r1
        if r1.get("latency_ms"):
            lat_ml.append(r1["latency_ms"])
        if not r1.get("ok", True):
            errors += 1

        r2 = hit_endpoint("https://localhost:9443/health")
        row["ts_health"] = r2
        if r2.get("latency_ms"):
            lat_ts.append(r2["latency_ms"])
        if not r2.get("ok", True):
            errors += 1

        row["metrics"] = collect_metrics()
        count += 1

        with open(LOG_FILE, "a") as f:
            f.write(json.dumps(row) + "\n")

        if count % 10 == 0:
            uptime = str(datetime.timedelta(seconds=int(time.time() - start_time)))
            last100_ml = lat_ml[-100:]
            last100_ts = lat_ts[-100:]
            avg_ml = round(sum(last100_ml) / max(len(last100_ml), 1), 1)
            avg_ts = round(sum(last100_ts) / max(len(last100_ts), 1), 1)
            summary = {
                "total_checks": count,
                "errors": errors,
                "uptime": uptime,
                "ml_avg_latency_ms": avg_ml,
                "ts_avg_latency_ms": avg_ts,
                "last_metrics": row.get("metrics", {}),
            }
            with open(SUMMARY_FILE, "w") as f:
                json.dump(summary, f)
            mem = row.get("metrics", {}).get("memory_percent", "?")
            print(str(count) + " uptime=" + uptime + " errors=" + str(errors) + " ml=" + str(avg_ml) + "ms mem=" + str(mem) + "%")

        time.sleep(60)
    except KeyboardInterrupt:
        print("Stopped")
        break
    except Exception as e:
        print("Error: " + str(e))
        traceback.print_exc()
        time.sleep(5)

elapsed = time.time() - start_time
print("=== SOAK COMPLETE ===")
