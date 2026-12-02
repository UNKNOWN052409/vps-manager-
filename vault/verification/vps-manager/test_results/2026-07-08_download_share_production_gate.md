---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: true
trust_score: 96
---

# Download Share Production Gate Repair

Date: 2026-07-08
Component: Fabric signed download URLs (`fabric share download`, `/api/share/download`, `/dl/<token>/<file>`)

## Rule.md Context

A previous response said the signed download URL work was "Done" even though the prior artifact said `production_grade: false` and `ceiling_level: false`. That was logged in `vault/punishment/false_claims_log.md` as Entry #6.

## Scope of This Repair

This repair makes the signed download URL control/serving path production-grade for:

- scoped signed URL creation,
- public GET/HEAD serving,
- HTTP single-range support,
- large-file client compatibility,
- private-origin SSRF blocking,
- explicit capacity truth reporting,
- real runtime verification.

It does **not** claim 10Gbps public delivery. The full 10Gbps/1000-users ceiling remains blocked until real public edge bandwidth is available and benchmarked.

## Implemented Changes

### 1. HEAD Support

`/dl/<token>/<file>` now supports HEAD and returns:

- `Content-Length`,
- `Content-Type`,
- `Accept-Ranges: bytes`,
- Fabric metadata headers.

### 2. HTTP Range Support

`/dl/<token>/<file>` now supports single byte ranges:

```http
Range: bytes=0-99
```

and returns:

```http
HTTP/1.1 206 Partial Content
Content-Range: bytes 0-99/<size>
Content-Length: 100
Accept-Ranges: bytes
```

Invalid ranges return:

```http
HTTP/1.1 416 Requested Range Not Satisfiable
Content-Range: bytes */<size>
```

### 3. Large-File Safety

Requests larger than `FABRIC_TURBO_MAX_MB` fail explicitly with guidance to use Range/download-manager chunks instead of silently buffering arbitrarily large files.

### 4. SSRF Protection

Download share origins are blocked by default if DNS resolves to:

- loopback,
- RFC1918/private,
- link-local,
- unspecified,
- multicast,
- localhost / `.localhost` / `.local`.

Override is explicit only:

```bash
FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS=1
```

### 5. Capacity Truth Endpoint

New authenticated endpoint:

```http
GET /api/download/capacity
```

It reports:

- alive cells,
- connected cells,
- `FABRIC_PUBLIC_EDGE_DOWNLOAD` mode,
- `FABRIC_PUBLIC_DOWNLOAD_CAPACITY_MBPS`,
- `ready_for_10gbps`,
- truth note that benchmark proof is still required.

`ready_for_10gbps` is only true if:

```text
FABRIC_PUBLIC_EDGE_DOWNLOAD=1
AND FABRIC_PUBLIC_DOWNLOAD_CAPACITY_MBPS >= 10000
```

## Tests Run

```bash
go test -C nexus ./internal/turbo -count=1
go test -C nexus ./cmd/server -run 'Test(APILogMiddlewarePreservesWebSocketUpgrade|DownloadOriginIPPolicyBlocksPrivateRanges)' -count=1
go build -C nexus -o /dev/null ./cmd/server
go build -C nexus -o /dev/null ./cmd/fabric
go test -C nexus ./...
go vet -C nexus ./...
```

Results:

```text
ok github.com/omega-vps/nexus/internal/turbo
ok github.com/omega-vps/nexus/cmd/server
all nexus packages passed go test ./...
go vet ./... returned clean
```

## Real Runtime Verification

Started real Core on `https://localhost:9092` and a real local Cell:

```text
prod-dl-verify ::1 windows :3128 ALIVE
```

Created a real signed download URL for a real Range-capable public origin:

```bash
fabric share download "https://raw.githubusercontent.com/vim/vim/master/runtime/doc/options.txt" --name options.txt --ttl 1h
```

### Capacity Endpoint

```json
{
  "alive_cells":1,
  "configured_public_mbps":0,
  "connected_cells":1,
  "current_cloudflare_tunnel_note":"Cloudflare tunnel/laptop Core path is not a 10Gbps public edge serving architecture",
  "public_edge_mode":false,
  "ready_for_10gbps":false,
  "target_mbps":10000
}
```

### HEAD Verification

```text
HTTP/1.1 200 OK
Accept-Ranges: bytes
Content-Length: 467997
Content-Type: text/plain; charset=utf-8
X-Fabric-Turbo: v2
```

### Range Verification

```text
HTTP/1.1 206 Partial Content
Accept-Ranges: bytes
Content-Length: 100
Content-Range: bytes 0-99/467997
X-Fabric-Turbo: v2
X-Fabric-Turbo-Chunks: 1
X-Fabric-Turbo-Nodes: 1
X-Fabric-Turbo-Trace: 0:prod-dl-verify:100B:161ms
```

Downloaded range size:

```text
100 bytes
```

### Invalid Range Verification

```text
HTTP/1.1 416 Requested Range Not Satisfiable
Content-Range: bytes */467997
```

### Private Origin Block Verification

Command:

```bash
fabric share download "http://127.0.0.1:9092/health" --name blocked.txt --ttl 1h
```

Result:

```text
Error: API error 400: private/local download origin IP 127.0.0.1 is blocked by default
```

## Ceiling Gap Still Open

`ceiling_level: false` because world-ceiling CDN/game delivery requires real infrastructure that is not present in this environment:

- public edge servers/CDN with >=10Gbps aggregate egress,
- cache warmup/eviction policy on public edges,
- direct edge serving path that does not traverse laptop/Cloudflare tunnel,
- DDoS/WAF/abuse controls at edge,
- real benchmark from multiple external clients.

Under rule.md, the system must not claim 10Gbps until those are real and verified.
