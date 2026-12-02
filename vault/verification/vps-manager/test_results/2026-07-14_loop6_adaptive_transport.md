---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop6-turbo-stage-reverse-observe
date: 2026-07-14
label: LOOP 6 shared ObserveTransfer across turbo+stage+reverse — PASS (partial organism)
---

# LOOP 6 — Adaptive Transport shared brain

## Implemented (cumulative this session)

### Turbo hot-path
- `/dl/` + `/api/turbo/download` inject `Transport` + `CoreID`
- `/api/transport/best-path` cold → RecommendDial
- `GET /api/transport/dial`
- `TestFetchRange_FallsBackWhenProxyFails`

### Shared ObserveTransfer
- `adaptivetransport.Engine.ObserveTransfer`
- turbo `observeDial` delegates to it
- FileStager `SetTransport` + stage command outcomes
- reverse.Hub `SetTransport` + Dial open + Proxy byte observe
- main wires: `fileStager.SetTransport` + `reverseHub.SetTransport`

### Tests
- adaptivetransport/observe_test.go
- turbo/dial_fallback_test.go
- workload TestFileStager_ObservesTransportOnStage
- reverse/transport_observe_test.go

## Commands (latest)
```
go test ./internal/reverse/ ./internal/adaptivetransport/ ./internal/turbo/ ./internal/workload/ -count=1
# all ok
go build ./cmd/server  # exit 0
go vet reverse adaptivetransport  # exit 0
go test ./internal/lifecycle -count=1
```

## Honest non-claims
- reverse does not multi-path try proxy then WS (reverse IS the WS stream path)
- no tunnel/WG/relay dials
- not full multipath internet fabric / AIR complete
- RecommendDial still only returns proxy+ws for turbo download backends
