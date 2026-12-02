---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
mode: system-process
date: 2026-07-14
---

# LOOP 5 system process heal

## What was implemented
1. Portable sentry workload dir (SENTRY_WORKLOAD_DIR / Windows temp)
2. Portable custom workload setup/start (no Linux-only /opt + venv requirement)
3. Core POST /api/fleet/crash -> MarkCrashed + lifecycle.Tick
4. MonitorNodes onCrash also calls lifecycle.Tick immediately
5. system-tagged multi-process test: real server + 2 agents + kill cell-a + crash API

## Commands and results
```
cd nexus && go build ./cmd/server
cd sentry && go build ./cmd/agent
cd nexus && go test ./internal/lifecycle -tags=system -run TestRealProcessKillHealsWorkload -count=1 -v -timeout 180s
# PASS ~11s, heal latency ~52ms after crash API
cd nexus && go test ./internal/lifecycle -count=1
# PASS (system test excluded without -tags=system)
cd sentry && go test ./cmd/agent -count=1 -timeout 240s
# PASS
```

## Honest limits
- Crash API forces CRASHED+Tick; pure WS disconnect still goes RECOVERING then hardTimeout before CRASHED.
- Not full AIR/ceiling claim.
- Custom deploy is intentionally minimal for local heal proof.

## Concurrent crash storm (integration)
- TestConcurrentCrashStormHeals PASS: 4/5 cells crashed concurrently + Tick storm
- survivor retained active work; total_active >= 5
- Transient SQLITE_BUSY observed under concurrent migrate; final Tick recovered (WAL busy_timeout present)

