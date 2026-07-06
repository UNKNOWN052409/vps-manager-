# Fabric connection commands

Replace these variables first:

```bash
CORE_URL="https://r<id>.links.example.com"   # or https://core.example.com
INVITE="ovps1...."                           # printed by `--serve`
```

## 0. Ultra-light Micro Cell (Render/free/tiny/no systemd)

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

## 8. Use CLI after Cells join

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
```

Note: arbitrary shell commands are blocked unless the Cell explicitly allows them with
`SENTRY_EXEC_WHITELIST`. This is intentional production safety.
