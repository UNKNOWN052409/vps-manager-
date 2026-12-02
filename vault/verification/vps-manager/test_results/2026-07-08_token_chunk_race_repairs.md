---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 98
---

# Test Results — Token Binding, Chunked Staging, Invite Race Repairs

Date: 2026-07-08

## Repairs

1. API bearer session tokens now resolve to the authenticated user label and are written into request context as `auth.ContextKeyUser`.
2. Legacy `NEXUS_AUTH_TOKEN` remains accepted but is explicitly bound to `admin`, not silently reused for all identities.
3. Invite slot redemption now uses a single SQLite connection with `BEGIN IMMEDIATE`, checks quota inside the locked transaction, and updates with a use-count compare guard.
4. Added concurrent invite redemption test to verify one-slot invite cannot be over-redeemed by parallel callers in one Core process.
5. File staging now supports directory trees via Cell `mkdir` commands.
6. File staging now supports large files via chunked `write_file_chunk` commands.
7. Sentry assembles chunks in a temp file, verifies final SHA256, chmods, and atomically renames.
8. Command role policies and per-Cell allowlists now persist in SQLite and reload on Core startup.

## Commands Run

```bash
cd nexus && go test ./internal/auth ./internal/workload ./cmd/server
cd sentry && go test ./cmd/agent
cd nexus && go test ./...
cd nexus && go vet ./...
cd nexus && go build ./cmd/server/ && go build ./cmd/fabric/
cd sentry && go test ./cmd/agent
cd sentry && go vet ./...
cd sentry && go build ./cmd/agent/
cd client && go build ./cmd/omegavps/
```

## Result

All listed commands passed.

## Remaining Non-Ceiling Gaps

- Live Cell E2E still required for staging/run/UCF dispatch.
- Chunked file staging is still command/base64 based, not native binary WebSocket upload.
- Running-Core E2E still needed for non-admin API command policy enforcement.
- Multi-Core invite redemption needs separate cluster-level verification if multiple Core processes write the same DB.
