---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: partial
mode: loop1-security-data-dir-step01
date: 2026-07-15
label: FABRIC-STEP-0-1 T1a/T1b/T1c real-process proofs
---

# LOOP 1 - Data dir + WS/client auth + API bearer (real processes)

## Code changes

- main.go: truncated dead trailing duplicates; dataDir = dataRoot; findPort with BIND_HOST
- ws.go: single serveWS; Authorization bearer preferred; query token ignored; client session requires bearer when auth on; heartbeat accepts header or matching token
- sentry/cmd/client/main.go: removed query token; Dial with Authorization header
- sentry/cmd/agent/main.go: Dial with Authorization header
- turbo/downloader.go: Transport/CoreID + dialPathOrder/observeDial + ordered fetch
- adaptivetransport/recommend.go: RecommendDial + ObserveTransfer + helpers
- protocol/message.go: UnmarshalEnv
- system_step01_test.go: real process proofs

## Real-process results (exit 0)

- TestRealProcess_DataDirUsesNEXUS_DATA_DIR PASS 8.61s
- TestRealProcess_WSAuthRejectsBadToken PASS 17.15s
- TestRealProcess_APIAuthzBearerRequired PASS 8.79s
- TestClientSource_NoAuthTokenInQuery PASS 0.00s
- package ok github.com/omega-vps/nexus/cmd/server 37.887s

## Acceptance map

- M1 one serveWS: PASS (ws.go only)
- M2 Dir != NEXUS_DATA_DIR: PASS (sqlite under data root; no CWD data_*)
- M3 no client query token: PASS
- M4 wrong agent token / good token: PASS
- M5 unauth /api/stats -> 401: PASS
- M6 vault: this file

## NOT true

- Guest/member session mint + full role matrix
- passiveStatePath/kernelStateDir still use FABRIC_STATE_DIR / home, not NEXUS_DATA_DIR
- Legacy CWD data_nexus-* auto-migration/delete
- Full-repo go test ./...
- LOOP 5 multi-cell kill/migrate re-verified this session

## Falsify

1. Change dataDir back to CWD data_NEXUSID -> DataDir system test fails
2. Restore client query token Set -> TestClientSource fails
3. Accept any heartbeat token -> WSAuth test fails (bad agent joins)
