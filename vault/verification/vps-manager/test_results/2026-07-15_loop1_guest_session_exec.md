---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: partial
mode: loop1-guest-session-exec
date: 2026-07-15
label: Guest session bearer + nodes/exec policy deny
---

# Guest session exec path

## Code

- auth.CreateSessionForUser(label, ttl) mints real SQLite session
- POST /api/auth/session admin-only mint (creates perm user if needed)
- authTokens.BindLookup already maps session token -> UserLabel
- /api/nodes/exec resolves role via permMgr.GetUserByLabel -> cmdEnforcer

## Proofs (exit 0)

- TestCreateSessionForUser_ValidateRoundTrip PASS
- TestRealProcess_GuestSessionExecDenied PASS
  - admin mints guest-step01 session
  - guest Bearer POST /api/nodes/exec rm -rf / -> 403 policy denied
  - guest cannot mint sessions -> 403
- Full system suite TestRealProcess_* + TestClientSource PASS

## NOT true

- Guest happy-path exec of allowlisted command on live cell (no agent in this test)
- Full monorepo go test ./...
- LOOP 5
- Ceiling
