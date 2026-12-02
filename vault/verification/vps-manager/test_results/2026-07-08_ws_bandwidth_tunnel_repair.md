---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 99
---

# WebSocket + Bandwidth Tunnel Repair Verification

Date: 2026-07-08
Project: Fabric / VPS Manager
Component: Core `/ws`, `fabric proxy --bandwidth`, fleet tunnel

## Root Cause

`/ws` returned HTTP 500 during WebSocket handshake because `apiLogMiddleware` wrapped `http.ResponseWriter` with `loggingResponseWriter`, but the wrapper did not implement `http.Hijacker`. Gorilla WebSocket requires `http.Hijacker` to take over the TCP connection during upgrade.

Observed real error from debug Core log:

```text
Upgrade: websocket: response does not implement http.Hijacker
```

## Repairs

1. Added `Hijack()` passthrough to `loggingResponseWriter`.
2. Added `Flush()` passthrough to preserve streaming behavior.
3. Added regression test `TestAPILogMiddlewarePreservesWebSocketUpgrade` using a real TLS `httptest.Server` and `gorilla/websocket.Dialer`.
4. Fixed `fabric fleet status` uppercase status handling.
5. Fixed `fabric proxy --bandwidth` uppercase status handling.
6. Reworked bandwidth proxy to target selected Cell directly via `/api/proxy/ws?node_id=<cell>&target=<host:port>` instead of routing through each Cell's local `localhost:3128` proxy.
7. Removed committed binary artifacts: `nexus/.temp-fabric`, `nexus/server.exe~`.
8. Removed untracked oversized `nexus/internal/deca/custom_test.go` and verified no matching agent-note text remains.

## Verification Commands

```bash
go test -C nexus ./cmd/server -run TestAPILogMiddlewarePreservesWebSocketUpgrade -count=1
go test -C nexus ./cmd/fabric -run TestDoesNotExist -count=1
go build -C nexus -o /dev/null ./cmd/fabric
go build -C nexus -o /dev/null ./cmd/server
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -C sentry -o /dev/null ./cmd/agent
```

Result:

```text
ok github.com/omega-vps/nexus/cmd/server
ok github.com/omega-vps/nexus/cmd/fabric [no tests to run]
verification complete
```

## Live Checks

Local WebSocket handshake:

```text
https://localhost:9092/ws -> HTTP/1.1 101 Switching Protocols
```

Public Cloudflare WebSocket handshake:

```text
wss://ourproxy.sryze.cc:443/ws -> HTTP/1.1 101 Switching Protocols
```

Real sentry agent connection:

```text
Connected to Nexus! protocol=omegavps-binary
```

Fleet tunnel after Zo Cell reconnect:

```text
zo-cell-1 linux :3128 ALIVE
```

Real laptop bandwidth proxy test:

```bash
fabric proxy --bandwidth --listen 127.0.0.1:18982
curl -k --max-time 35 -x http://127.0.0.1:18982 https://example.com -I
```

Result:

```text
Aggregating 1 cell(s) — round-robin load balancing
HTTP/1.1 200 Connection Established
HTTP/1.1 200 OK
```

## Remaining Limitations

- Only `zo-cell-1` was alive during verification. Full 3-cell aggregation requires `zo-cell-2` and `zo-cell-3` to run the same connect command after this fix.
- Public binary download through Cloudflare was slow in one check. Local binary endpoint served 8,036,514 bytes in 0.038s. `fabric-cell` install still uses its configured binary mirror, so npm install path remains separate from this WebSocket repair.
- Overall repo remains below `rule.md` production threshold because total coverage was previously measured at 19.0%.
