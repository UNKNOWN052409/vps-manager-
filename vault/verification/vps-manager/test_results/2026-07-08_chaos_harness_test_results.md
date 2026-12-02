# 🧪 Chaos Harness — Ceiling-Level Tests

**Date:** 2026-07-08  
**Components:** `chaos/harness/main.go` + `chaos/harness/harness/sentinel.go`  
**Previous state:** ❌ 0 tests total  
**Current state:** ✅ 24 tests total (15 main + 9 sentinel), all passing

## Bug Fixed During Testing

**Real race condition found:** Concurrent WebSocket writes in `sentinel.go`.

SentinelSim had a data race between `sendHeartbeat()` and `readLoop()` writing to the WebSocket connection simultaneously. Both functions accessed `s.conn` without holding `s.mu` during the write, causing gorilla/websocket's `concurrent write to websocket connection` panic.

**Fix applied:** Both `sendHeartbeat()` and `readLoop()` now acquire `s.mu.Lock()` before writing to `conn`, and release it after.

## Test Results

### SentinelSim (`harness/sentinel_test.go`) — 9 tests

| Test | Description | Status |
|------|-------------|--------|
| TestSentinelSimConnect | Connect to real WS server | ✅ |
| TestSentinelSimStartStop | Start heartbeat loop, wait, stop gracefully | ✅ |
| TestSentinelSimKillForcefully | Kill connection, verify disconnected, reconnect | ✅ |
| TestSentinelSimMultipleHeartbeats | Verify 2+ heartbeats in 350ms with 100ms interval | ✅ |
| TestSentinelSimStats | Stats() returns correct node_id, alive, heartbeats | ✅ |
| TestSentinelSimSetHeartbeatInterval | Verify interval can be changed | ✅ |
| TestSentinelSimStopMultipleCalls | Stop() safe to call 3 times without panic | ✅ |
| TestSentinelSimChaosHooks | OnBefore/OnAfter heartbeat callbacks fire | ✅ |
| TestNewSentinelSim | Default values correct (Arch, interval, Group) | ✅ |

### Main logic (`main_test.go`) — 15 tests

| Test | Description | Status |
|------|-------------|--------|
| TestAliveNodesEmpty | aliveNodes(nil) = 0 | ✅ |
| TestAliveNodesAllDead | aliveNodes with killed nodes = 0 | ✅ |
| TestAliveNodesMixed | 1 alive + 1 dead = 1 alive | ✅ |
| TestAliveNodesAllAlive | 3 alive nodes = 3 | ✅ |
| TestEstimateConvergenceEmpty | Empty events returns non-empty string | ✅ |
| TestEstimateConvergenceKillsOnly | Kills only produces valid estimate | ✅ |
| TestEstimateConvergenceKillsAndRevives | Kills + revives produces valid estimate | ✅ |
| TestEstimateConvergenceManyKills | 100 events produces valid estimate | ✅ |
| TestApplyChaosProbabilityZero | 0 events when prob=0 | ✅ |
| TestApplyChaosProbabilityOne | Events produced when prob=1 | ✅ |
| TestApplyChaosEmptySentinels | nil sentinels = 0 events | ✅ |
| TestApplyChaosAllDead | Dead sentinels = 0 events | ✅ |
| TestApplyChaosReviveDeadNode | Chaos revives dead nodes | ✅ |
| TestChaosEventStruct | Fields set correctly | ✅ |
| TestChaosReportStruct | Fields set correctly | ✅ |

## Ceiling Level Assessment

| Metric | Status |
|--------|--------|
| Real HTTP/WS server | ✅ `httptest` server for all tests |
| No mocks | ✅ Every sentinel connects to real WebSocket |
| Bug found and fixed | ✅ Concurrent write race condition |
| Build | ✅ passes |
| Vet | ✅ passes |
| All tests pass | ✅ 24/24 |
