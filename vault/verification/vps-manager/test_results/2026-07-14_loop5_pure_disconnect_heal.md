---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: pure-disconnect-heal-system
date: 2026-07-14
label: LOOP 5 pure WS disconnect heal - PASS (in-process + system process)
---

# LOOP 5 residual - pure disconnect heal (no crash API)

## Problem
WS close only set RECOVERING; heal waited hardTimeout unless POST /api/fleet/crash.

## Implementation
1. Node.ConfirmedDisconnectAt set by HandleDisconnect (ws.go close path)
2. Cleared on UpdateHeartbeat reconnect
3. MonitorNodes candidate scan includes confirmed RECOVERING even if LastSeen still fresh
4. Confirmed grace default = heartbeat timeout (min 5s); override FABRIC_CONFIRMED_DISCONNECT_GRACE_SEC
5. Soft-timeout RECOVERING still uses long hardTimeout
6. EscalateConfirmedDisconnects for tests
7. RecordCrash on MonitorNodes CRASHED path

## Tests
- fleet disconnect confirm unit tests
- lifecycle.TestPureDisconnectHealsWorkload (in-process)
- lifecycle.TestRealProcessPureDisconnectHealsWorkload (-tags=system)
  - real server + 2 agents, kill cell-a only, NO crash API
  - PASS latency ~2.5s with FABRIC_CONFIRMED_DISCONNECT_GRACE_SEC=2

## Commands
cd nexus && go test ./internal/fleet/ ./internal/lifecycle/ -count=1
# ok
cd nexus && go test ./internal/lifecycle -tags=system -run TestRealProcessPureDisconnectHealsWorkload -count=1 -v -timeout 300s
# PASS ~2.5s heal latency
cd nexus && go test ./internal/lifecycle -tags=system -count=1 -timeout 300s
cd nexus && go build ./cmd/server

## Honest limits
- Default production grace still ~heartbeat timeout (30s) + up to 5s monitor tick unless env override
- Not AIR complete / ceiling
- UnregisterNode on WS close does not block fleet heal (fleet status remains)
