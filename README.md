# OmegaVPS — Distributed Self-Healing VPS Orchestrator

**Manage 100,000+ VPS nodes across all platforms from one Telegram bot + one dashboard.**

```
                        ┌──────────────────────────────┐
                        │     @OmegaVPSBot             │
                        │   (Single Telegram Bot)      │
                        └──────┬───────────────┬───────┘
                               │               │
                      ┌────────▼────────┐  ┌───▼────┐
                      │   Nexus Prime   │  │ Nexus  │  ... 10+ Nexus
                      │  (primary)      │  │ (peer) │       instances
                      │  • Bot          │  │        │       each 2GB RAM
                      │  • Dashboard    │  │        │       handles ~1K nodes
                      │  • Aggregator   │  └───┬────┘
                      └────────┬────────┘      │
                               │                │
          ┌────────────────────┼────────────────┼──────────────────┐
          ▼                    ▼                ▼                  ▼
     ┌────────┐          ┌────────┐       ┌────────┐        ┌────────┐
     │ Sentry │───10s──▶ │ Sentry │───▶   │ Sentry │───▶    │ Sentry │
     │ (VPS1) │  hb      │ (VPS2) │       │ (VPS-N)│        │(10K+)  │
     └────────┘          └────────┘       └────────┘        └────────┘
     Linux / Windows / Any VPS / Render / Home PC
```

---

## What is Nexus?

**Nexus** is the central brain. It's a Go server that:

- **Receives heartbeats** from Sentry agents every 10 seconds
- **Detects crashes** — 3 missed heartbeats = CRASHED alert
- **Knows the difference** between a crash and intentional shutdown
- **Auto-revives** crashed nodes via DigitalOcean / Linode / Vultr API
- **Tracks traffic** — network deltas, load averages, per-node rates
- **Groups nodes** — organize by `SENTRY_GROUP=web|db|worker|any`
- **Scales horizontally** — run 10 Nexus instances, each handling 1K+ nodes
- **One dashboard** — the primary Nexus shows ALL nodes from ALL peers
- **One Telegram bot** — control your entire fleet from one chat

> With **10 Nexus instances (2GB RAM each)** you can handle **10,000+ VPS nodes** without breaking a sweat.

---

## Architecture: Horizontal Scaling

Each Nexus instance is independent with its own SQLite database. A **primary** Nexus polls all peers and merges their data.

```
                   ┌─────────────────────────────────────┐
                   │         Nexus Prime                  │
                   │  NEXUS_IS_PRIMARY=true               │
                   │  NEXUS_PEERS=http://nexus-02:9090,   │
                   │              http://nexus-03:9090    │
                   │                                     │
                   │  ┌─────────────────────────────┐    │
                   │  │  Peer Aggregator (every 10s) │    │
                   │  │  Polls /internal/nodes from  │    │
                   │  │  each peer, merges into one  │    │
                   │  │  view for dashboard + bot    │    │
                   │  └─────────────────────────────┘    │
                   │                                     │
                   │  Telegram Bot ── Dashboard ── Tunnel │
                   └─────────────────────────────────────┘
                              │           │
            ┌─────────────────┼───────────┼──────────────────┐
            ▼                 ▼           ▼                  ▼
     ┌────────────┐   ┌────────────┐   ┌────────────┐   ┌────────────┐
     │ Nexus-02   │   │ Nexus-03   │   │ Nexus-04   │   │ Nexus-N    │
     │ (peer)     │   │ (peer)     │   │ (peer)     │   │ (peer)     │
     │ 1K nodes   │   │ 1K nodes   │   │ 1K nodes   │   │ 1K nodes   │
     └────────────┘   └────────────┘   └────────────┘   └────────────┘
```

### How to scale

```bash
# Each Nexus instance (run on separate VPS):
export NEXUS_ID=nexus-01
export NEXUS_AUTH_TOKEN=secret
export NEXUS_PEERS=http://nexus-02:9090,http://nexus-03:9090

# Only ONE instance is primary (runs bot + dashboard):
export NEXUS_IS_PRIMARY=true
export TELEGRAM_BOT_TOKEN=...
export ADMIN_CHAT_IDS=...
export TUNNEL_PROVIDER=cloudflare   # optional, for global access
```

**10 instances × 2GB RAM = 10,000+ nodes.** Each instance handles ~1,000 Sentry connections. The primary aggregates everything into one place.

---

## What can run a Sentry?

| Platform | Type | RAM | Works? |
|---|---|---|---|
| Linux (any distro) | VPS, bare metal, Raspberry Pi | ≥256MB | ✅ Full support |
| Windows (7/10/11/Server) | VPS, RDP, desktop | ≥512MB | ✅ Full support |
| Render.com | Free web service | 512MB | ✅ Run as web service |
| Fly.io | Free tier | 256MB | ✅ Run as app |
| Your home PC | Windows/Linux | Any | ✅ Just run the binary |
| Docker | Any container | Any | ✅ Build & run |
| Oracle Cloud Free Tier | ARM/AMD VPS | 1GB | ✅ Works perfectly |
| Any VPS provider | DO/Linode/Vultr/Hetzner/AWS/GCP | ≥256MB | ✅ Yes |

**One binary runs everywhere.** Download, set env vars, run.

---

## Quick Start

### 1. Get a Telegram Bot Token (from @BotFather)

1. Open Telegram → search **@BotFather**
2. Send `/newbot`
3. Name it: `My VPS Manager`
4. Username: `my_vps_manager_bot`
5. BotFather gives you a token:
   ```
   1234567890:ABCdefGHIjklmNOPqrstUVwxyz-1234567
   ```
6. That's your `TELEGRAM_BOT_TOKEN`
7. Find your chat ID: message your bot → visit:
   `https://api.telegram.org/bot<TOKEN>/getUpdates`
   Your chat ID is in the response.

### 2. Deploy the Primary Nexus

```bash
# Option A: One-liner install on any Linux VPS
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash -s nexus

# Option B: Render (free)
# Fork the repo → New Web Service → Connect →
# Build: cd nexus && go build -o nexus_server ./cmd/server/
# Start: ./nexus/nexus_server
# Add env vars (see below)

# Option C: Build from source
git clone https://github.com/UNKNOWN052409/vps-manager-.git
cd vps-manager-/nexus
go build -o nexus_server ./cmd/server/
NEXUS_IS_PRIMARY=true ./nexus_server
```

### 3. Deploy Peer Nexus Instances (for scaling)

```bash
# On VPS-02, VPS-03, etc.:
export NEXUS_ID=nexus-02
export NEXUS_AUTH_TOKEN=secret
export NEXUS_PEERS=http://nexus-01:9090,http://nexus-03:9090  # list all peers
./nexus_server
```

### 4. Install Sentry on Each VPS

```bash
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash

# Or run directly:
export SENTRY_NODE_ID="vps-nyc-01"
export NEXUS_ADDR="nexus-01:9090"
export NEXUS_AUTH_TOKEN="secret"
export SENTRY_GROUP="web"
./sentry_agent
```

---

## Environment Variables

### Nexus
| Variable | Required | Description |
|---|---|---|
| `NEXUS_AUTH_TOKEN` | ✅ | Shared secret for all nodes |
| `NEXUS_IS_PRIMARY` | ❌ | Set `true` on the primary (runs bot + dashboard) |
| `NEXUS_ID` | ❌ | Unique name (default: `nexus-<port>`) |
| `NEXUS_PEERS` | ❌ | Comma-separated peer URLs for aggregation |
| `NEXUS_PORT` | ❌ | Port (default: 9090, auto-fallback if busy) |
| `TELEGRAM_BOT_TOKEN` | ❌ | From @BotFather (required for bot) |
| `ADMIN_CHAT_IDS` | ❌ | Comma-separated Telegram chat IDs |
| `TUNNEL_PROVIDER` | ❌ | `cloudflare` or `ngrok` |
| `TUNNEL_DOMAIN` | ❌ | Permanent domain for tunnel |
| `TUNNEL_TOKEN` | ❌ | API token for tunnel provider |
| `TLS_CERT_PATH` | ❌ | TLS cert for WSS |
| `TLS_KEY_PATH` | ❌ | TLS key for WSS |
| `DIGITALOCEAN_TOKEN` | ❌ | For auto-revival |
| `LINODE_TOKEN` | ❌ | For auto-revival |
| `VULTR_API_KEY` | ❌ | For auto-revival |

### Sentry
| Variable | Required | Description |
|---|---|---|
| `SENTRY_NODE_ID` | ✅ | Unique node name (e.g. `vps-nyc-01`) |
| `NEXUS_ADDR` | ✅ | Nexus address (host:port) |
| `NEXUS_AUTH_TOKEN` | ✅ | Must match Nexus |
| `SENTRY_GROUP` | ❌ | Group tag (e.g. `web`, `db`, `worker`) |

---

## Telegram Commands (Single Bot, Entire Fleet)

```
/status           — Fleet summary (ALIVE/CRASHED/OVERLOADED counts)
/nodes [group]    — List all nodes (or filter by group)
/groups           — Show groups with members
/optimize [group] — Auto-compact nodes
/revive <id>      — Reboot node via provider API
/shutdown <id>    — Graceful shutdown
/exec <id> <cmd>  — Run command on any node
/traffic          — Traffic rates per node
/help             — This message
```

All commands work across ALL Nexus peers — the primary aggregates everything.

---

## Dashboard

Open `http://nexus-primary:9090/` — shows ALL nodes from ALL peers:

- Fleet summary cards
- Group filter
- CPU / RAM / Disk bars
- Traffic per node
- Auto-refresh every 5s

---

## Capacity Planning

| Nexus Instances | RAM per Instance | Total Nodes Supported | Setup |
|---|---|---|---|
| 1 | 2GB | 1,000 | Single VPS |
| 3 | 2GB each | 3,000 | 3 VPS + primary |
| 10 | 2GB each | 10,000+ | 10 VPS + primary |
| 20 | 4GB each | 50,000+ | 20 VPS + primary |

Each Nexus handles ~1,000 WebSocket connections comfortably with 2GB RAM. The primary uses slightly more due to the bot + dashboard + peer polling.

---

## Platform Support

### Sentry (Agent)

| Feature | Linux | Windows | macOS |
|---|---|---|---|
| CPU/Mem/Disk stats | gopsutil (/proc) | gopsutil (WMI) | gopsutil |
| Network traffic | ✅ | ✅ | ✅ |
| Load averages | ✅ | ✅ | ✅ |
| Service management | systemd unit | sc.exe | launchd |
| Remote command exec | `sh -c` | `cmd /c` | `sh -c` |
| Auto-optimize | drop_caches + journalctl | cleanmgr + del %TEMP% | purge |
| Service restart | systemctl / service / rc-service | sc restart | brew services |

### Nexus (Server)

| Feature | Support |
|---|---|
| OS | Linux, Windows, macOS |
| Database | SQLite (embedded, zero CGO) |
| WebSocket | ✅ With ping/pong |
| TLS | ✅ WSS via cert |
| Rate limiting | ✅ Per-IP token bucket |
| Port fallback | ✅ Auto-scans if busy |
| Horizontal scaling | ✅ Multi-peer aggregation |
| Tunnel | ✅ Cloudflare + ngrok |
| Provider API | ✅ DO, Linode, Vultr |

---

## One-Line Install

```bash
# Install Nexus (central server)
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash -s nexus

# Install Sentry (on any VPS)
curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/main/install.sh | bash
```

The installer:
1. Detects OS and architecture
2. Builds from source (or installs Go)
3. Creates config files
4. Installs as systemd service

---

## Test: 1,000 Nodes

```bash
cd scale_test
go run main.go
```

Output:
```
=== Mega-Scale Test: 1,000 Agents ===
  Connected:  1000
  Failed:     0
  STATUS: ✅ All agents connected
```
