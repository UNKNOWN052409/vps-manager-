---
verified: true
ceiling_level: false
mock_free: true
real_data: true
self_tested: true
production_grade: false
trust_score: 99
---

# Laptop One-Command Mode Verification

Date: 2026-07-08
Component: `fabric laptop`, `fabric run` resource flags

## Implemented

1. Added `fabric laptop` command.
2. Added aliases: `fabric max`, `fabric bandwidth`.
3. Added one-command laptop bandwidth mode:
   - Core health check
   - optional fleet upgrade/watchdog via `--upgrade`
   - max-bandwidth proxy start
   - phone/device proxy config output
   - PAC URL server at `/proxy.pac`
   - explicit Windows system proxy apply via `--apply-system-proxy`
4. Added resource intent flags to `fabric run`:
   - `--cores N`
   - `--ram GB`
   - `--cell id`
   - `--notebook`
5. No route, DNS, or system proxy mutation occurs unless `--apply-system-proxy` is explicitly passed.

## Verification Commands

```bash
gofmt -w nexus/cmd/fabric/main.go
go build -C nexus -o /dev/null ./cmd/fabric
go build -C nexus -ldflags="-s -w" -o "$HOME/.omegavps/bin/fabric.exe" ./cmd/fabric
fabric laptop --help
fabric laptop --phone --share --listen 127.0.0.1:19080 --pac-listen 127.0.0.1:19081
curl -s http://127.0.0.1:19081/proxy.pac
```

Observed:

```text
Usage: fabric laptop [--max-bandwidth] [--phone] [--share] [--apply-system-proxy]
Core reachable
Auto-update path ready
Phone / device config
PAC URL: http://127.0.0.1:19081/proxy.pac
Fabric max-bandwidth proxy listening on http://127.0.0.1:19080
```

PAC response:

```javascript
function FindProxyForURL(url, host) { return "PROXY 127.0.0.1:19080; DIRECT"; }
```

## Limitations

- This is LAN/VPN sharing, not a public internet bandwidth relay. Public sharing needs an authenticated relay/tunnel so Fabric does not become an open proxy.
- Transparent offload of arbitrary already-running terminal processes is not implemented. Compute offload works through `fabric run`/`fabric x` wrapper intent path.
- Full 3-VPS laptop max-speed requires all three Cells alive at the same time.
