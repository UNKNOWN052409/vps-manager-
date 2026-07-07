# Fabric connection commands

Replace these variables first:

```bash
CORE_URL="https://r<id>.links.example.com"   # or https://core.example.com
INVITE="ovps1...."                           # printed by `--serve`
```

## 0. Fabric ONE: full compute + bandwidth + exec + keepalive (recommended for trusted VPS)

This is the command you paste when you want the VPS to become part of your laptop's
Fabric compute pool. It starts a full Cell, detaches it, installs transparent
persistence when systemd/cron exists, advertises CPU/RAM/bandwidth, and explicitly
enables remote exec for this trusted Cell.

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh \
  | sh -s -- one "ourproxy.sryze.cc:443" "<core-token>" "cell-$(hostname)-$(date +%s)"
```

After one or more Cells join, run from the laptop:

```bash
export OMEGAVPS_NEXUS="ourproxy.sryze.cc:443"
export OMEGAVPS_TLS=true
export OMEGAVPS_TOKEN="<core-token>"
omegavps ls
omegavps exec <cell-id> "hostname && nproc && free -h"
omegavps cluster-exec "hostname && nproc && uptime"

# Intent runtime: creates an intent, executes it on alive Cells, waits for result
export FABRIC_CORE="ourproxy.sryze.cc:443"
export FABRIC_TLS=true
export FABRIC_TOKEN="<core-token>"

# See every visible feature, blockers, and exact next commands.
fabric status
# aliases: fabric features, fabric doctor

fabric run "hostname && nproc"
```

Short one-time connect code (recommended so the raw token is not pasted into the VPS):

```bash
curl -fsS -X POST "https://ourproxy.sryze.cc/api/connect/code" \
  -H "Authorization: Bearer <core-token>" \
  -H "Content-Type: application/json" \
  -d '{"mode":"one","ttl":"10m"}'
# Paste only the returned command, e.g.:
# curl -fsSL https://ourproxy.sryze.cc/c/ABCD2345 | sh
```

Turbo v2 ranged downloader (multi-Cell, passive scored, retries failed chunks):

```bash
export FABRIC_CORE="ourproxy.sryze.cc:443"
export FABRIC_TLS=true
export FABRIC_TOKEN="<core-token>"
fabric turbo "https://example.com/file.bin" -o file.bin --parallel 4 --retries 2
```

Raw API form:

```bash
curl -L -H "Authorization: Bearer <core-token>" \
  "https://ourproxy.sryze.cc/api/turbo/download?url=https://example.com/file.bin&parallel=4&retries=2" \
  -o file.bin
```

Turbo controls:

- `parallel=N` — concurrent chunks, capped at 16.
- `chunks=N` — explicit range count, capped at 64.
- `retries=N` — retry failed chunks on alternate Cells.
- `max_mb=N` or `FABRIC_TURBO_MAX_MB` — safety cap, default 512MB.
- `chunk_timeout=55s` or `FABRIC_TURBO_CHUNK_TIMEOUT` — capped at 55s because Cell command roundtrip currently times out at 60s.

Response headers include `X-Fabric-Turbo-Trace`, `X-Fabric-Turbo-Chunks`, and
`X-Fabric-Turbo-Nodes`. Passive per-Cell throughput scores update automatically and
are visible at `/api/passive/snapshot`. New Cells use native Go `turbo_fetch` range
fetches; older Cells fall back to shell `curl` during rolling upgrades.

Safe all-in-one connect planner (recommended first):

```bash
# Does NOT change laptop routes/DNS/proxy. Writes apply + rollback files.
fabric connect --mode auto --out fabric-connect-kit

# For Modal/gVisor/notebook Cells: start the local authenticated proxy first.
# This talks to the public Core over WebSocket, then Core rides outbound Cell streams.
fabric proxy --listen 127.0.0.1:1080

# Then use generated proxy files after review.
# Windows apply:
powershell -ExecutionPolicy Bypass -File fabric-connect-kit/enable-proxy.ps1
# Windows rollback:
powershell -ExecutionPolicy Bypass -File fabric-connect-kit/disable-proxy.ps1

# App-only shell proxy on Linux/macOS/WSL:
. fabric-connect-kit/proxy-env.sh
curl https://api.ipify.org
```

Direct VPN/TUN readiness check:

```bash
fabric vpn status
# or raw:
curl -fsS -H "Authorization: Bearer <core-token>" \
  "https://ourproxy.sryze.cc/api/tunnel/direct/status"
```

Real laptop-wide WireGuard gateway mode for capable Linux VPS Cells:

```bash
# Safe unified version: writes kit + WireGuard config; does not activate laptop routes.
fabric connect \
  --mode wireguard \
  --cell <linux-vps-cell-id> \
  --endpoint <public-vps-ip-or-dns> \
  --start \
  --out fabric-connect-kit

# Requirements on the Cell: Linux, root, public UDP endpoint, wireguard-tools/wg,
# iproute2, iptables, and trusted exec mode (`FABRIC_TRUSTED_EXEC=1` or
# `SENTRY_EXEC_WHITELIST=*` when launching the Cell).

# First run preflight. It mutates nothing.
fabric vpn wireguard --preflight --cell <linux-vps-cell-id> --endpoint <public-vps-ip-or-dns>

fabric vpn wireguard \
  --cell <linux-vps-cell-id> \
  --endpoint <public-vps-ip-or-dns> \
  --port 51820 \
  --start \
  -o fabric-wg.conf

# Then activate on the laptop with the WireGuard app, or on Linux/macOS:
sudo wg-quick up ./fabric-wg.conf
```

Remove from the Cell:

```bash
wg-quick down wg-fabric0 || true
rm -f /etc/wireguard/wg-fabric0.conf /etc/wireguard/wg-fabric0.key
```

This is real OS-level VPN when the Cell has public UDP. Modal/gVisor/notebook
hosts usually cannot do this because they lack root/kernel WireGuard/public UDP;
use Turbo v2 or the reverse HTTP/CONNECT proxy there.

Use `connect` instead of `one` when the machine is not trusted and should keep the
strict command allowlist.

## 0.1 Universal auto connector

Use this for Zo, normal VPSs, containers, and low-resource machines. It auto-detects
RAM/disk/CPU and chooses:

- `full` Cell when the box can run it
- `micro` Cell for tiny/free/reset-prone environments

It also installs transparent boot persistence via systemd or cron when available, so
normal disconnects/reboots do not require pasting the command again. In tiny containers
with no systemd/cron, it stays in the foreground by default so the provider keeps the
Cell alive; use `FABRIC_DETACH=1` only when you explicitly want a background process.

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh \
  | sh -s -- connect "core.example.com:443" "<core-token>" "cell-$(hostname)-$(date +%s)"
```

Force a mode only when needed:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh \
  | FABRIC_MODE=micro sh -s -- connect "core.example.com:443" "<core-token>"

curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh \
  | FABRIC_MODE=full sh -s -- connect "core.example.com:443" "<core-token>"
```

Render/free-tier reset-safe startup command:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh \
  | sh -s -- render "core.example.com:443" "<core-token>" "render-$(hostname)"
```

Dashboard/CLI guidance endpoint:

```bash
curl -ksS -H "Authorization: Bearer <core-token>" https://core.example.com/api/connect/recommend
```

Rotate exposed Core token:

```bash
curl -fsS -X POST "https://ourproxy.sryze.cc/api/security/token/rotate" \
  -H "Authorization: Bearer <old-core-token>" \
  -H "Content-Type: application/json" \
  -d '{"persist":true}'
```

The response returns the new token once. Existing Cells must reconnect using the new
token or a new short connect code. The old token stops authorizing new API requests
and new Cell WebSocket connections immediately.

## 0.2 Import Hermes/OpenClaw/OpenHuman/project repo

This imports an existing agent/project repo into Fabric with a `.fabric/import.json`
manifest and stack detection.

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh \
  | sh -s -- import "https://github.com/someone/hermes.git" "hermes"
```

Supported source style: any user-owned Git repo URL. The import is transparent and
reversible; Fabric does not silently take over another agent.

## 0.3 Ultra-light Micro Cell (Render/free/tiny/no systemd)

This does not build Go and does not need persistent disk. It uses HTTP polling and
a strict command allowlist. Put the same command in Render Start Command; if storage
is wiped, it recreates itself and reconnects.

```bash
FABRIC_CORE="core.example.com:443" FABRIC_TOKEN="<core-token>" \
  sh -c "$(curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/micro-cell.sh)"
```

Optional env:

```text
FABRIC_NODE_ID=render-cell
FABRIC_INTERVAL=3
FABRIC_ALLOWLIST=uptime,hostname,uname -a,id,pwd,date,df -h,free -m,whoami,true
```

## 1. Start Core with 9router-style stable link

Requires a deployed Fabric Link Worker at `https://links.example.com`.

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh \
  | bash -s -- --serve --quick-tunnel \
      --relay-url https://links.example.com \
      --relay-secret "$RELAY_REGISTER_TOKEN"
```

Public URL stays stable as `https://r<shortId>.links.example.com`. The backend
trycloudflare URL can rotate; Fabric re-registers it on restart.

## 2. Start Core with real permanent named tunnel

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh \
  | bash -s -- --serve --domain core.example.com --link main
```

## 3. Join any Linux VPS / Zo Computer / Vast / Lambda / RunPod shell

Use this when you can paste a startup command or open the provider terminal:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh \
  | bash -s -- join "$INVITE"
```

Repo-less join through your Core:

```bash
curl -fsSL "$CORE_URL/i/$INVITE" | bash
```

## 4. Zo Computer startup command

Paste this in Zo Computer's startup/boot command field:

```bash
bash -lc 'curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join "ovps1.REPLACE_ME"'
```

If Zo resets the disk, use a persistent boot command plus a new invite, or keep the
Fabric install directory on provider-persistent storage when available.

## 5. Render Background Worker

Render should run as a Background Worker, not a normal request/response web app.
Set Start Command:

```bash
bash -lc 'curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join "$FABRIC_INVITE" && tail -f ~/.omegavps/data/sentry.log'
```

Render environment variables:

```text
FABRIC_INVITE=ovps1.REPLACE_ME
```

For redeploys, attach a persistent disk for `~/.omegavps` or provide a fresh invite,
because Fabric join invites are intentionally one-time credentials.

## 6. Generic Docker container

```bash
docker run -d --name fabric-cell ubuntu:24.04 bash -lc \
  'apt-get update && apt-get install -y curl ca-certificates && \
   curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join "ovps1.REPLACE_ME" && \
   tail -f ~/.omegavps/data/sentry.log'
```

## 7. Windows Cell

Use Git Bash / WSL / PowerShell with bash available:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- join "$INVITE"
```

## 8. Bandwidth + VNC universal path

Fabric bandwidth and VNC use the same outbound-only reverse stream:

```text
browser/app → Core → existing Cell WebSocket → Cell local TCP → internet/VNC
```

No inbound `3128`, no inbound `5900`, no SSH, and no public VPS IP is required.
This is the path that works across Zo, Cloudflare tunnels, gVisor, Render-style
containers, NAT, and normal VPSs.

Bandwidth HTTP/CONNECT proxy on the Core:

```bash
# If Core is local, this can hit Core :1080 directly.
# If Core is public/behind Cloudflare, run `fabric proxy --listen 127.0.0.1:1080` first.
curl -x http://127.0.0.1:1080 https://api.ipify.org
```

Windows laptop-wide proxy with safe Core bypasses:

```powershell
powershell -ExecutionPolicy Bypass -File scripts/windows/fabric-proxy.ps1 -Enable -CoreHost ourproxy.sryze.cc
```

Watchdog mode keeps the proxy enabled while Fabric is healthy and disables it if the
Cell/Core path dies, so the laptop does not get stuck without web access:

```powershell
powershell -ExecutionPolicy Bypass -File scripts/windows/fabric-proxy.ps1 -Watchdog -CoreHost ourproxy.sryze.cc
```

Important: Core/tunnel domains are bypassed to prevent proxy recursion. Fabric can
use VPS bandwidth for laptop traffic after bootstrap, but it still needs some local
network path to reach the Core/tunnel; no software proxy can provide internet when
all local radios/links are physically offline.

Notebook bandwidth donor mode for Colab/Kaggle/Jupyter:

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/fabric.sh | sh -s -- notebook "ourproxy.sryze.cc:443" "$FABRIC_TOKEN" "nb-$(hostname)-$(date +%s)"
```

Notebook mode runs foreground, avoids systemd/cron assumptions, disables storage by
default, declares a bandwidth offering, and uses the same outbound-only WebSocket
path as normal VPS Cells.

VNC UI:

```text
https://core.example.com/vnc?node=<cell-id>
```

The Cell still needs a local VNC server/display running on `127.0.0.1:5900` for
remote desktop. The VNC port does not need to be exposed publicly.

## 9. Use CLI after Cells join

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- --client

OMEGAVPS_NEXUS="r<id>.links.example.com:443" \
OMEGAVPS_TLS=true \
OMEGAVPS_TOKEN="<core-token>" \
omegavps ls

OMEGAVPS_NEXUS="r<id>.links.example.com:443" \
OMEGAVPS_TLS=true \
OMEGAVPS_TOKEN="<core-token>" \
omegavps exec <cell-id> "uptime"
omegavps cluster-exec "hostname && nproc && uptime"
```

Note: arbitrary shell commands are blocked unless the Cell explicitly allows them with
`SENTRY_EXEC_WHITELIST` or the Cell was started with `fabric.sh one`. This is
intentional production safety.
