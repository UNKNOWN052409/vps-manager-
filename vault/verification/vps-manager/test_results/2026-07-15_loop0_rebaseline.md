---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
mode: loop0-rebaseline-step01
date: 2026-07-15
label: LOOP 0 rebaseline after dual-serveWS / findPort / turbo breakage
---

# LOOP 0 - Rebaseline (FABRIC-STEP-0-1 T0)

## What was broken at start (source-proven)

1. Dual serveWS in nexus/cmd/server/ws.go and trailing dead copy in main.go (plus duplicate helpers/pollPeers/turboDownload/findPort).
2. findPort 2-arg call sites vs 3-arg findport.go implementation.
3. turbo.Downloader missing Transport/CoreID used by tests + probe wrapper.
4. adaptivetransport RecommendDial / ObserveTransfer referenced by tests but missing from engine.
5. Sentry agent failed to build (missing quic-go dep + protocol.UnmarshalEnv).

## Commands run

- go build ./cmd/server/  -> OK after cleanup
- go build sentry ./cmd/agent/ -> OK after quic-go + UnmarshalEnv
- go test -tags=system -count=1 -timeout 15m ./cmd/server/ -run TestRealProcess_|TestClientSource -> PASS 4 tests ~38s
- go test -count=1 ./cmd/server/ -> PASS
- go test -count=1 ./internal/turbo/ ./internal/adaptivetransport/ -> PASS after helper fixes

## NOT true

- Full go test across all nexus packages not completed this session
- Multi-host chaos / LOOP 5 exit not re-run
- Guest role matrix beyond no-bearer 401 not proven
- Ceiling / production-ready claims

## Falsify

- Restore trailing serveWS in main.go -> build fails redeclared
- Remove NEXUS_DATA_DIR routing for invites -> system datadir test fails when Dir != data
