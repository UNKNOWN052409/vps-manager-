---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 98
---

# Test Results — Remaining Repair Batch

Date: 2026-07-08

## Repairs

1. Backup CLI now parses and requires a real target; `cmd/fabric` has tests.
2. Invite slots now persist per-invite limits in `invite_slot_limits` and enforce usage per invite.
3. Same-company slot limit is scoped per invite.
4. Run-style intent compile no longer emits fake provision/deploy/monitor/cleanup steps.
5. Server lifecycle handlers for unsupported actions fail loudly instead of returning `ok`.
6. VPS hypervisor no longer returns fake running/metrics without `VPS_SSH_HOST`.
7. Cloud API connector no longer falls back to local shell execution.
8. Universal Compute Fabric execute endpoint can optionally dispatch a provided command via distributed executor after placement.
9. Broken executor concurrency test fixed.

## Commands Run

```bash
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

## Follow-up Repair Batch

Additional repairs completed after this file was first written:

1. Session bearer tokens now bind API request context to the actual user label/role; legacy `NEXUS_AUTH_TOKEN` remains an explicit admin token.
2. Invite slot redemption now uses `BEGIN IMMEDIATE` on a single DB connection and has a concurrent redemption test.
3. File staging now supports directories and chunked large-file transfer through `mkdir` and `write_file_chunk` Cell commands.
4. Sentry verifies assembled chunk SHA256 before atomic rename.

## Remaining Non-Ceiling Gaps

- No live Cell E2E suite for `fabric stage`, `fabric run`, and UCF dispatch.
- File staging still needs a native binary WebSocket upload path; chunked transfer currently uses base64 command payloads.
- Running-Core E2E still needed for non-admin API command policy enforcement.
- Overlay networking is still not a full packet network.
- Line coverage is not measured and not 100%.
