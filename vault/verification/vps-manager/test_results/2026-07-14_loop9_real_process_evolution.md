---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop9-real-process-evolution-v1
date: 2026-07-14
label: LOOP 9 real - Core+2 sentry evolution policy apply - PASS partial
---

# LOOP 9 real - Core + 2 sentry evolution apply

## Proven exit 0



## Real path

1. Build real fabric-server + sentry-agent
2. Start Core with auth token; connect cell-a + cell-b
3. GET /api/evolution/status -> policy_applier=true, weight=0.25
4. POST /api/evolution/observe latency_ms x25
5. POST /api/evolution/tick -> TickPolicies apply reliability_weight
6. weight becomes 0.295; applied_runtime>=1; 2 nodes still live

## Files

- nexus/cmd/server/main.go (/api/evolution/status|observe|tick)
- nexus/internal/evolution/policy_runtime.go (TickPolicies)
- nexus/internal/evolution/system_evolution_test.go (//go:build system)
- nexus/internal/digitaltwin/twin.go (empty twin neutral policy feasibility)
- this vault note

## NOT true

- Multi-host chaos / kill-cell heal via evolution
- Architecture self-rewrite
- AIR complete / ceiling / production-ready
- Twin fully synced from fleet on every path
- Full-repo mock_free absolute

## Falsify

- Revert empty-twin policy feasibility without SyncFromReal -> skipped_twin, weight stuck
- Remove SetPolicyApplier in main -> policy_applier false / no weight change
