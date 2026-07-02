#!/bin/bash
# Rapid integration test: start, heartbeat, crash detect, stop

set -e

cleanup() {
  taskkill /F /IM nexus_server.exe /T 2>/dev/null || true
  taskkill /F /IM sentry_agent.exe /T 2>/dev/null || true
  rm -f fleet_state.json fleet_state.json.tmp
}

cleanup

echo "=== Starting Nexus ==="
./nexus/nexus_server > nexus/server.log 2>&1 &
NEXUS_PID=$!
sleep 3

echo "=== Starting Sentry ==="
export SENTRY_NODE_ID="test-node-loop"
./sentry/sentry_agent > sentry/agent.log 2>&1 &
SENTRY_PID=$!
sleep 15

echo "--- Heartbeat check ---"
grep -i "joined\|heartbeat\|ALIVE" nexus/server.log || echo "(no heartbeat entries found)"

echo "--- Simulating CRASH (SIGKILL) ---"
taskkill /F /PID $SENTRY_PID 2>/dev/null || kill -9 $SENTRY_PID 2>/dev/null || true
sleep 35

echo "--- Crash detection check (expect CRASHED) ---"
grep "CRASHED" nexus/server.log || echo "❌ No crash detected!"

echo "--- State file ---"
ls -la fleet_state.json 2>/dev/null && head -5 fleet_state.json || echo "(no state file)"

cleanup
echo "=== Done ==="
