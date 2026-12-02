---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 99
---

# Bandwidth Share npm Client Verification

Date: 2026-07-08
Component: scoped bandwidth share tokens, `fabric share bandwidth`, `fabric-cell internet`

## Implemented

1. Scoped bandwidth share token store in Core.
   - Token prefix: `fbw_`
   - Scope: `/api/proxy/ws` only
   - Not accepted for admin/API endpoints
   - Persisted to `data_<nexus-id>/bandwidth_shares.json`
2. New Core endpoint:
   - `POST /api/share/bandwidth`
3. New CLI command:
   - `fabric share bandwidth --name <label> --ttl 24h`
4. npm client mode in `packages/fabric-cell/bin/fabric-cell.js`:
   - `fabric-cell internet <core-host:port> <share-token> --phone`
   - starts local HTTP CONNECT proxy
   - starts PAC URL server
   - pure JS client, no admin token required for consumers
5. `/api/proxy/ws` now picks from actual connected WebSocket Cells when no `node_id` is specified, avoiding stale ALIVE records.

## Verification Commands

```bash
node --check packages/fabric-cell/bin/fabric-cell.js
go test -C nexus ./cmd/server -run TestAPILogMiddlewarePreservesWebSocketUpgrade -count=1
go build -C nexus -o /dev/null ./cmd/server
go build -C nexus -o /dev/null ./cmd/fabric
npm pack -q
```

Runtime verification used a real connected Cell and real HTTPS request:

```bash
fabric share bandwidth --name connected-picker --ttl 1h
node packages/fabric-cell/bin/fabric-cell.js internet localhost:9092 <fbw_token> --listen 127.0.0.1:19196 --pac 127.0.0.1:19197
curl -k --max-time 35 -x http://127.0.0.1:19196 https://example.com -I
```

Observed:

```text
[fabric-cell] Internet proxy listening on http://127.0.0.1:19196
[fabric-cell] PAC URL: http://127.0.0.1:19197/proxy.pac
HTTP/1.1 200 Connection Established
HTTP/1.1 200 OK
```

Server evidence:

```text
/api/share/bandwidth status=200
/api/proxy/ws accepted scoped token
stream_data frames delivered through connected Cell
```

## Limitations

- This is HTTPS CONNECT proxy sharing. Plain HTTP requests return a clear 501 from the JS client.
- Whole-phone mobile-data routing requires Android VPN/WireGuard mode. Termux proxy/PAC works for apps and Wi-Fi proxy settings that honor proxy config.
- If the phone has zero network connectivity, no relay can work. The client can survive reconnects only when some network path exists.
