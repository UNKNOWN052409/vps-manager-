#!/bin/bash
# Test: Graceful shutdown (SIGTERM) should NOT trigger crash alert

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
export SENTRY_NODE_ID="graceful-test"
./sentry/sentry_agent > sentry/agent.log 2>&1 &
SENTRY_PID=$!
sleep 10

echo "--- Graceful SHUTDOWN (SIGTERM) ---"
kill $SENTRY_PID 2>/dev/null || taskkill /PID $SENTRY_PID 2>/dev/null || true
sleep 38

echo "--- Nexus logs (should show USER_SHUTDOWN, NOT CRASHED) ---"
grep "USER_SHUTDOWN" nexus/server.log && echo "✅ Graceful shutdown detected" || echo "❌ No USER_SHUTDOWN found"
echo ""
echo "--- Checking for false crash alert ---"
if grep "CRASHED" nexus/server.log; then
  echo "❌ FALSE CRASH ALERT DETECTED!"
else
  echo "✅ No false crash alerts"
fi

cleanup
echo "=== Done ==="
