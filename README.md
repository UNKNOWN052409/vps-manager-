# OmegaVPS — Distributed Self-Healing VPS Orchestrator

**Keep your VPS fleet alive, healthy, and manageable from one place.**

```
                        ┌──────────────────┐
    ┌───────────────────│   @OmegaVPSBot   │───────────────────┐
    │                   │   (Telegram Bot)  │                   │
    │                   └────────┬─────────┘                   │
    │                            │                             │
    ▼                            ▼                             ▼
┌────────┐                ┌────────────┐                 ┌────────┐
│ Sentry │──heartbeat──▶  │   Nexus    │◀──command──────│ Sentry │
│ (VPS1) │                │ (Central)  │                │ (VPS2) │
└────────┘                │            │                └────────┘
                          │  • SQLite  │
┌────────┐                │  • Groups  │                 ┌────────┐
│ Sentry │──shutdown──▶   │  • Traffic │◀──heartbeat─────│ Sentry │
│ (VPS3) │                │  • Alerts  │                │ (VPSN) │
└────────┘                └────────────┘                 └────────┘
                               │
                   ┌───────────┴───────────┐
                   ▼                       ▼
           ┌──────────────┐       ┌────────────────┐
           │   Dashboard   │       │  Provider API  │
           │ :9090/        │       │  (DO/Linode/   │
           └──────────────┘       │   Vultr)       │
                                  └────────────────┘
```

---

## What is Nexus?

**Nexus** is the central brain of OmegaVPS. It's a Go server that:

- **Receives heartbeats** from every Sentry agent every 10 seconds
- **Detects crashes** when 3 heartbeats are missed (30s timeout)
- **Distinguishes intentional shutdowns** from crashes (Sentry sends a shutdown packet)
- **Auto-revives** crashed nodes via provider APIs (DigitalOcean, Linode, Vultr)
- **Tracks traffic** — network deltas, load averages, per-node rates
- **Detects overload** — CPU > 80% + high RAM or traffic → marks OVERLOADED
- **Groups nodes** — organize by `SENTRY_GROUP=web|db|worker`
- **Exposes a dashboard** at `http://nexus:9090/`
- **Runs a Telegram bot** for command-and-control
- **Optionally tunnels** via Cloudflare Tunnel or ngrok for global access

Think of Nexus as a **flight controller for your VPS fleet** — it knows the state of every node, alerts you when something breaks, and can fix it automatically.

---

## Quick Start

### 1. Get a Telegram Bot Token (from @BotFather)

1. Open Telegram and search for **@BotFather**
2. Send `/newbot`
3. Choose a name (e.g. `My VPS Manager`)
4. Choose a username (e.g. `my_vps_manager_bot`)
5. BotFather replies with a token like:
   ```
   1234567890:ABCdefGHIjklmNOPqrstUVwxyz-1234567
   ```
6. Save this token — it's your `TELEGRAM_BOT_TOKEN`

> 💡 You also need your **chat ID** (where alerts are sent). Message your bot once, then visit:
> `https://api.telegram.org/bot<TELEGRAM_BOT_TOKEN>/getUpdates`
> Your chat ID is in the response. This is your `ADMIN_CHAT_IDS`.

### 2. Deploy the Nexus

#### Option A: One-liner install (Linux VPS)
```bash
curl -fsSL https://raw.githubusercontent.com/omega-vps/omegavps/main/install.sh | bash -s nexus
```

#### Option B: Deploy on Render (free tier)
1. Fork this repo on GitHub
2. Go to [render.com](https://render.com) → New Web Service
3. Connect your fork
4. Render auto-detects `render.yaml` — or use:
   - Build Command: `cd nexus && go build -o nexus_server ./cmd/server/`
   - Start Command: `./nexus/nexus_server`
5. Set environment variables (see below)

#### Option C: Build from source
```bash
git clone https://github.com/omega-vps/omegavps.git
cd omegavps/nexus
go build -o nexus_server ./cmd/server/
./nexus_server
```

### 3. Install the Sentry on Each VPS

```bash
# One-liner on each VPS:
curl -fsSL https://raw.githubusercontent.com/omega-vps/omegavps/main/install.sh | bash

# Or if you want it as a systemd service:
# (set env vars first)
export SENTRY_NODE_ID="vps-nyc-01"
export NEXUS_ADDR="your-nexus:9090"
export NEXUS_AUTH_TOKEN="your-token"
export SENTRY_GROUP="web"

# Run:
./sentry/sentry_agent

# Install as service:
./sentry/sentry_agent install
```

### 4. Configure Environment

**Nexus environment:**
```bash
# Required
NEXUS_AUTH_TOKEN=your-strong-random-secret

# Telegram (required for alerts)
TELEGRAM_BOT_TOKEN=1234567890:ABCdefGHIjklmNOPqrstUVwxyz-1234567
ADMIN_CHAT_IDS=123456789,-987654321    # comma-separated

# Provider API keys (optional, for auto-revival)
DIGITALOCEAN_TOKEN=...
LINODE_TOKEN=...
VULTR_API_KEY=...

# Tunnel (optional, for global access)
TUNNEL_PROVIDER=cloudflare   # or "ngrok"
TUNNEL_DOMAIN=nexus.example.com
TUNNEL_TOKEN=...

# TLS (optional)
TLS_CERT_PATH=/path/to/cert.pem
TLS_KEY_PATH=/path/to/key.pem

# Port (optional, default 9090 — auto-fallback if busy)
NEXUS_PORT=9090
```

**Sentry environment:**
```bash
SENTRY_NODE_ID=vps-nyc-01       # unique name
NEXUS_ADDR=nexus.example.com:9090
NEXUS_AUTH_TOKEN=your-strong-random-secret
SENTRY_GROUP=web                # for multi-VPS grouping
```

---

## Global Access via Tunnels

OmegaVPS supports **permanent public URLs** via Cloudflare Tunnel or ngrok.

### Cloudflare Tunnel (recommended)

```bash
# 1. Install cloudflared
# https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/

# 2. Authenticate
cloudflared tunnel login

# 3. Create a named tunnel (one-time)
cloudflared tunnel create omegavps

# 4. Route DNS to your domain
cloudflared tunnel route dns omegavps nexus.yourdomain.com

# 5. Set env vars
TUNNEL_PROVIDER=cloudflare
TUNNEL_DOMAIN=nexus.yourdomain.com   # ← permanent, never changes
```

### ngrok

```bash
# 1. Install ngrok
# https://ngrok.com/download

# 2. Authenticate
ngrok config add-authtoken YOUR_TOKEN

# 3. Set env vars
TUNNEL_PROVIDER=ngrok
# For a permanent URL (paid plan):
TUNNEL_DOMAIN=your-subdomain.ngrok.io
```

> 🔒 **The tunnel URL is permanent** — it won't change between restarts as long as you use a reserved domain (CF DNS record or ngrok reserved domain).

---

## Telegram Commands

Talk to your bot on Telegram:

| Command | Description |
|---|---|
| `/status` | Fleet summary (alive, crashed, overloaded counts) |
| `/nodes` | Detailed list of all nodes with metrics |
| `/nodes web` | Nodes in the "web" group only |
| `/groups` | Show groups with member lists |
| `/optimize` | Auto-compact every connected node |
| `/optimize web` | Auto-compact only nodes in "web" group |
| `/revive vps-01` | Reboot node via provider API (DO/Linode/Vultr) |
| `/revive group:web` | Reboot entire group |
| `/shutdown vps-01` | Graceful remote shutdown |
| `/shutdown group:db` | Shutdown entire database group |
| `/exec vps-01 'uptime'` | Run command on a node |
| `/traffic` | Traffic rates per node |
| `/help` | This message |

---

## Dashboard

Open `http://nexus:9090/` in your browser:

- Fleet summary cards (total, alive, crashed, overloaded, avg CPU, traffic)
- Group filter buttons
- Full node table with CPU/RAM/Disk progress bars
- Traffic per node
- Auto-refreshes every 5 seconds

---

## Architecture

### Sentry (Agent)
- **~8MB binary**, runs on any Linux distro (Ubuntu, Debian, CentOS, Fedora, Arch, Alpine) and Windows
- **10-second heartbeat** with CPU, RAM, disk, network delta, load, uptime, platform info
- **Graceful shutdown** — sends shutdown packet → Nexus marks `USER_SHUTDOWN` (no false crash)
- **Exponential backoff reconnection** — auto-reconnects after Nexus restart
- **Executor** — receives commands from Nexus (optimize, restart_service, shutdown, exec)
- **Auto-compact** — local cron for cache flush + log rotation every 1h

### Nexus (Server)
- **~17MB binary** with embedded SQLite (pure Go, zero CGO)
- **WebSocket server** on configurable port (auto-fallback if busy)
- **Two-phase crash detection** — re-verifies under write lock, zero false positives
- **Connection registry** — tracks all active WS connections for command dispatch
- **Rate limiter** — per-IP token bucket, HTTP 429 on abuse
- **Node registry** — all state persisted in SQLite
- **Provider API** — DigitalOcean, Linode, Vultr auto-revival
- **Web dashboard** — real-time fleet monitoring
- **Telegram bot** — full command-and-control
- **Tunnel support** — Cloudflare Tunnel or ngrok for global access

### Protocol
- Lightweight JSON envelopes over WebSocket
- `heartbeat` — Sentry → Nexus (metrics + platform + group)
- `shutdown` — Sentry → Nexus (graceful exit)
- `command` — Nexus → Sentry (optimize, restart, exec, etc.)
- `cmd_result` — Sentry → Nexus (command output)

### Data Flow
```
Sentry                    Nexus                       Telegram / Dashboard
──────                    ─────                       ───────────────────
   │                        │                              │
   │── heartbeat ──────────▶│                              │
   │  (CPU,RAM,Disk,        │── detect crash ────────────▶│ alert
   │   Traffic,Load,        │── detect overload ─────────▶│ alert
   │   Platform,Group)      │── track traffic ───────────▶│ /traffic
   │                        │                              │
   │◀── command ────────────│                              │
   │  (optimize|restart     │◀── /optimize ────────────────│ from you
   │   |shutdown|exec)      │◀── /shutdown ───────────────│ from you
   │                        │◀── /revive ─────────────────│ from you
   │── cmd_result ─────────▶│                              │
```

---

## Scale Test

Simulate 1,000 nodes:

```bash
# Start Nexus first, then:
cd scale_test
go run main.go
```

Output:
```
=== Mega-Scale Test: 1,000 Agents ===
=== Results ===
  Connected:  1000
  Failed:     0
  Total time: 1m2s
  STATUS: ✅ All agents connected and sent heartbeats
```

---

## Troubleshooting

**"address already in use"** — The Nexus auto-scans for a free port, so this shouldn't happen. Set `NEXUS_PORT` to pick a specific port.

**Nodes show CRASHED but they're alive** — This shouldn't happen with the two-phase reaper. If it does, check network latency between Sentry and Nexus. The heartbeat timeout is 30s.

**Telegram bot not responding** — Make sure `TELEGRAM_BOT_TOKEN` and `ADMIN_CHAT_IDS` are set correctly. Message your bot first to initialize the chat.

**Tunnel not working** — Ensure `cloudflared` or `ngrok` is installed and in your PATH. Check the binary exists with `which cloudflared`.

---

## License

MIT — go heal your VPS fleet.
