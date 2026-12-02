---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: partial
mode: loop1-state-guest-residual
date: 2026-07-15
label: STEP-0-1 residual - state under NEXUS_DATA_DIR + guest policy check
---

# Residual STEP-0-1 implementation

## Code

- fabricStateBase() prefers FABRIC_STATE_DIR, then NEXUS_DATA_DIR, then home
- passiveStatePath / kernelStateDir / optimizerStateDir use fabricStateBase
- Unit: TestFabricStateBasePrefersNexusDataDir, ExplicitOverride, MemoryOnlyEmpty
- System: TestRealProcess_StatePathsUnderDataDir, TestRealProcess_GuestCommandPolicyCheck

## Results

- go build ./cmd/server/ exit 0
- go test ./cmd/server/ -run TestFabricStateBase exit 0
- go test -tags=system ./cmd/server/ -run TestRealProcess_|TestClientSource exit 0

## System tests (all PASS)

- TestRealProcess_DataDirUsesNEXUS_DATA_DIR
- TestRealProcess_WSAuthRejectsBadToken
- TestRealProcess_APIAuthzBearerRequired
- TestClientSource_NoAuthTokenInQuery
- TestRealProcess_StatePathsUnderDataDir
- TestRealProcess_GuestCommandPolicyCheck
- package ok ~49s

## Proven

- State helpers resolve under NEXUS_DATA_DIR when set
- Guest whoami allowed via /api/policies/commands/check
- Guest rm -rf / denied
- Unauth policy check returns 401

## NOT true

- Full guest session JWT mint + /api/nodes/exec E2E as guest bearer (TOTP login still admin-oriented)
- Full monorepo go test ./...
- LOOP 5 chaos
- Ceiling / production-ready
