#!/usr/bin/env python3
"""Auto-start services when Lightning AI Studio boots.
Called by .lightning_studio/on_start.sh
Resilient: runs even if some steps fail."""
import subprocess, os, sys, time, datetime

logfile = os.path.expanduser("~/.lightning_studio/logs/startup_services.log")
def utcnow():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()
os.makedirs(os.path.dirname(logfile), exist_ok=True)

def log(msg):
    line = f"[{utcnow()}] {msg}"
    print(line)
    with open(logfile, "a") as f:
        f.write(line + "\n")

def run(cmd, timeout=30):
    try:
        r = subprocess.run(cmd, shell=True, capture_output=True, text=True, timeout=timeout)
        out = (r.stdout or "").strip()
        err = (r.stderr or "").strip()
        if err:
            log(f"  stderr: {err[:200]}")
        return out[:500] if out else "ok"
    except subprocess.TimeoutExpired:
        return "timeout"
    except Exception as e:
        return f"error: {e}"

log("=== STARTUP ===")

# 1. Build tunnel-server from persistent Go source
BIN = "/tmp/tunnel-server/ts2"
SRC_DIR = "/teamspace/studios/this_studio/go/tunnel-server"
BIN_DIR = "/tmp/tunnel-server"

if not os.path.exists(BIN):
    log("Building tunnel-server...")
    os.makedirs(BIN_DIR, exist_ok=True)
    run(f"cd {BIN_DIR} && rm -f go.mod go.sum && go mod init ts && cp {SRC_DIR}/main.go . && CGO_ENABLED=0 go build -ldflags='-s -w' -o ts2 . 2>&1")
    r = run(f"ls -la {BIN}")
    log(f"Build result: {r}")
else:
    log(f"Tunnel-server binary exists at {BIN}")

# 2. Start ML engine
h = run("curl -s --max-time 3 http://localhost:9010/health")
if '"status":"ok"' in h or '"models"' in h:
    log("ML engine already running")
else:
    log("Starting ML engine on :9010...")
    run("cd /teamspace/studios/this_studio/serve && screen -dmS ml python3 service.py")
    time.sleep(6)
    h2 = run("curl -s --max-time 3 http://localhost:9010/health")
    log(f"ML engine: {h2[:100]}")

# 3. Start tunnel-server
h = run("curl -sk --max-time 3 https://localhost:9443/health")
if '"status":"ok"' in h:
    log("Tunnel-server already running")
else:
    log("Starting tunnel-server on :9443...")
    run("screen -dmS ts /tmp/tunnel-server/ts2")
    time.sleep(5)
    h2 = run("curl -sk --max-time 3 https://localhost:9443/health")
    log(f"Tunnel-server: {h2[:100]}")

# 4. Start soak test (checks every 60s)
h = run("ps aux | grep soak_test.py | grep -v grep")
if "soak_test" in h:
    log("Soak test already running")
else:
    log("Starting soak test...")
    run("screen -dmS soak python3 /teamspace/studios/this_studio/soak_test.py")
    time.sleep(3)
    h2 = run("ps aux | grep soak_test.py | grep -v grep")
    log(f"Soak test: {'running' if 'soak_test' in h2 else 'FAILED'}")

log("=== STARTUP COMPLETE ===")

if __name__ == '__main__':
