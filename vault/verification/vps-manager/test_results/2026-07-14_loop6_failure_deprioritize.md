---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop6-failure-deprioritize-recommenddial
date: 2026-07-14
label: LOOP 6 residual - ObserveTransfer failures flip RecommendDial - PASS (partial)
---

# LOOP 6 residual — failure deprioritization

## What was proven
Repeated `ObserveTransfer(..., ok=false)` on PathProxy degrades reliability/loss
so `RecommendDial` primary becomes PathWebSocket when both backends are measured.

## What was fixed (honesty P0)
- `main.go` Adaptive Transport feature string: no longer claims multipath fabric + connection healing complete
- Kernel health state string: honest partial wording
- Vault frontmatter on loop5/loop6 notes: `mock_free: scoped_only_not_full_repo`

## What was NOT done
- Healer production wire (would double-count RecordFailure if naively added)
- tunnel/WG/relay dials
- Full LOOP 6 organism exit / AIR / ceiling

## Test
`TestObserveTransfer_FailuresDeprioritizePath` in adaptivetransport/observe_test.go

## Commands
```
cd nexus
go test ./internal/adaptivetransport/ -count=1 -v -run TestObserveTransfer_FailuresDeprioritizePath
# PASS
go test ./internal/adaptivetransport/ ./internal/turbo/ ./internal/workload/ ./internal/reverse/ -count=1
go build ./cmd/server
```

## Brutal honesty
Verified: score path reacts to real failure observations for proxy vs websocket ranking.
Not true: multipath internet fabric, connection healer live, AIR complete.
Falsify: test fails if PathScore/AllPathsTo stop preferring healthy websocket after proxy failures.
