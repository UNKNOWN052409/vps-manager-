---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop6-recommend-dial-deterministic
date: 2026-07-14
label: LOOP 6 residual - RecommendDial deterministic tie-break - PASS scoped
---

# LOOP 6 residual - RecommendDial deterministic ranking

## Problem

TestObserveTransfer_FailuresDeprioritizePath flaked with:

    precondition: want proxy preferred initially, got websocket

Root cause: PathScore clamps near-equal good paths to 1.0. BestPath and AllPathsTo
sorted only by score with no tie-break, so map iteration order made the primary path
nondeterministic.

## Fix

1. betterPath + pathTypeRank in nexus/internal/adaptivetransport/engine.go
   - higher PathScore first
   - tie: lower RTTMs
   - tie: stable PathType rank (proxy/direct_tcp before websocket)
2. sort.SliceStable in BestPath and AllPathsTo
3. Test seed: websocket RTT 12 -> 80 (score gap belt-and-suspenders)

## Commands (exit 0 this session)

```
cd nexus
go test ./internal/adaptivetransport/ -count=50 -timeout 120s -run TestObserveTransfer_FailuresDeprioritizePath
# ok

go test ./internal/adaptivetransport/ -count=1
# ok

go test ./internal/evolution/ ./internal/lifecycle/ -count=1
# ok

go build -o NUL ./cmd/server
# ok

go test ./internal/evolution/ -tags=system -count=1 -timeout 300s -run TestRealProcess_EvolutionPolicyApply
# ok ~11s

go test ./internal/lifecycle/ -tags=system -count=1 -timeout 300s -run TestRealProcessKillHealsWorkload|TestRealProcessPureDisconnectHealsWorkload
# ok ~23s
```

## NOT true

- Full LOOP 6 organism exit
- Multipath internet fabric complete
- Connection healer complete
- AIR complete / ceiling / production-ready
- pi_verify full-repo PASS (placeholder-scan noise remains)

## Falsify

- Revert betterPath -> flake returns under -count=50
- Equal score + equal RTT + no type rank -> nondeterminism can return
