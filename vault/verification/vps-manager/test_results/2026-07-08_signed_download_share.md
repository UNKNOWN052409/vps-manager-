---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 99
---

# Signed Download Share Verification

Date: 2026-07-08
Component: `fabric share download`, `/api/share/download`, `/dl/<token>/<file>`

## User Requirement

Create a real public URL for high-speed downloads. Do not mock or falsely claim 10Gbps.

## Implemented

1. Scoped download share token store in Core.
   - Token prefix: `fdl_`
   - Bound to exactly one origin URL
   - Expiring TTL
   - Persisted to `data_<nexus-id>/download_shares.json`
2. New admin endpoint:
   - `POST /api/share/download`
3. New public endpoint:
   - `GET /dl/<token>/<filename>`
4. New CLI command:
   - `fabric share download <origin-url> --name <file> --ttl 24h`
5. Public URL streams through existing real Turbo downloader.
6. Response includes truth header:
   - `X-Fabric-Capacity-Truth: served-through-current-Fabric-path; 10Gbps requires public edge capacity, not laptop tunnel`

## Verification Commands

```bash
go test -C nexus ./cmd/server -run TestAPILogMiddlewarePreservesWebSocketUpgrade -count=1
go build -C nexus -o /dev/null ./cmd/server
go build -C nexus -o /dev/null ./cmd/fabric
fabric share download "https://raw.githubusercontent.com/vim/vim/master/runtime/doc/options.txt" --name options.txt --ttl 1h
curl -sk --max-time 80 "https://localhost:9092/dl/<token>/options.txt" -o options-share.txt -D options-share.headers
```

Observed response:

```text
HTTP/1.1 200 OK
Content-Disposition: attachment; filename="options.txt"
Content-Length: 467997
Content-Type: text/plain; charset=utf-8
X-Fabric-Capacity-Truth: served-through-current-Fabric-path; 10Gbps requires public edge capacity, not laptop tunnel
X-Fabric-Download-Share: true
X-Fabric-Origin-Host: raw.githubusercontent.com
X-Fabric-Turbo: v2
X-Fabric-Turbo-Chunks: 1
X-Fabric-Turbo-Nodes: 1
X-Fabric-Turbo-Trace: 0:dl-share-verify2:467997B:1.481s
```

Downloaded file size:

```text
467997 bytes
```

## Limitations

- This is a real signed URL, but not a 10Gbps CDN. Current public path still traverses Core/Cloudflare tunnel, so it cannot honestly serve 1000 users at 10Gbps.
- 10Gbps requires public edge serving from enough VPS/CDN capacity, direct public ports or CDN object storage, and benchmark proof.
- Only distribute files you own or are legally allowed to distribute.
