#!/usr/bin/env bash
# ══════════════════════════════════════════════════════════════════════
# OmegaVPS CONNECT — Universal VPS Connector
#   One command to connect ANY VPS (Zo Computer, Render, Oracle, Hetzner, Contabo, …)
#   to the OmegaVPS mesh. Works on 0.1 core / 256MB RAM.
#
# Usage (pick one):
#   curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/connect.sh | bash -s <NEXUS> <TOKEN> [NODE_ID] [GROUP]
#   git clone --depth=1 https://github.com/UNKNOWN052409/vps-manager-.git /tmp/ovps && bash /tmp/ovps/connect.sh <NEXUS> <TOKEN> [NODE_ID] [GROUP]
#   bash connect.sh                  # if you already have the file
#
# Examples:
#   bash connect.sh 144.24.44.183:9092 my-token zo-vps-01 web
#   bash connect.sh localhost:9092 test-token my-pc default
#   bash connect.sh my-nexus.com:9092 secret render-node render
# ══════════════════════════════════════════════════════════════════════
set -euo pipefail

# ── Config ──
NEXUS_ADDR="${1:-}"
AUTH_TOKEN="${2:-}"
NODE_ID="${3:-}"
GROUP="${4:-default}"
INSTALL_DIR="${INSTALL_DIR:-/opt/omegavps}"
BIN_DIR="${INSTALL_DIR}/bin"
DATA_DIR="${INSTALL_DIR}/data"

# Colors
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; NC='\033[0m'
info()  { echo -e "${CYAN}[INFO]${NC} $1"; }
ok()    { echo -e "${GREEN}[OK]${NC}   $1"; }
warn()  { echo -e "${YELLOW}[WARN]${NC} $1"; }
err()   { echo -e "${RED}[ERR]${NC}  $1"; }

# ── Help ──
if [ -z "$NEXUS_ADDR" ] || [ -z "$AUTH_TOKEN" ]; then
  echo ""
  echo -e "${YELLOW}OmegaVPS Connect — Universal VPS Connector${NC}"
  echo ""
  echo "Usage:"
  echo "  bash <(curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/connect.sh) \\"
  echo "        <NEXUS_ADDR> <AUTH_TOKEN> [NODE_ID] [GROUP]"
  echo ""
  echo "Examples:"
  echo "  bash connect.sh 144.24.44.183:9092 my-token zo-vps web"
  echo "  bash connect.sh localhost:9092 test-token my-pc default"
  echo "  bash connect.sh my-nexus.com:9092 secret render-node render"
  echo ""
  echo "Share this with friends — they just need curl + bash + git:"
  echo "  curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/connect.sh | bash -s <NEXUS> <TOKEN> <ID> <GROUP>"
  exit 1
fi

# Auto-generate node ID if not provided
if [ -z "$NODE_ID" ]; then
  NODE_ID="$(hostname 2>/dev/null || echo 'vps')-$(date +%s | tail -c 5)"
fi

echo ""
echo -e "${CYAN}  ╔══════════════════════════════════════╗${NC}"
echo -e "${CYAN}  ║    OmegaVPS Connect v2.0             ║${NC}"
echo -e "${CYAN}  ║    0.1 core · 256MB · Any VPS       ║${NC}"
echo -e "${CYAN}  ╚══════════════════════════════════════╝${NC}"
echo -e "  Node:    ${GREEN}${NODE_ID}${NC}"
echo -e "  Group:   ${GREEN}${GROUP}${NC}"
echo -e "  Nexus:   ${GREEN}${NEXUS_ADDR}${NC}"
echo ""

# ── Step 1: Detect OS & Arch ──
OS="linux"; ARCH="amd64"
case "$(uname -s)" in
  Linux*)  OS="linux" ;;
  Darwin*) OS="darwin" ;;
  MINGW*|MSYS*|CYGWIN*) OS="windows" ;;
  *)       err "Unsupported OS: $(uname -s)"; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  armv7l)       ARCH="armv7" ;;
  *)            err "Unsupported arch: $(uname -m)"; exit 1 ;;
esac
info "Detected: $OS/$ARCH"

# ── Step 2: Check deps ──
DEPS="curl"
for cmd in $DEPS; do
  if ! command -v "$cmd" &>/dev/null; then
    err "Missing: $cmd. Install it first."
    exit 1
  fi
done

# ── Step 3: Setup directories ──
mkdir -p "$BIN_DIR" "$DATA_DIR"
REPO_DIR=$(cd "$(dirname "$0")" 2>/dev/null && pwd || echo "")
info "Install dir: $INSTALL_DIR"

# ── Step 4: Get the sentry-agent binary ──
SENTRY_BIN="${BIN_DIR}/sentry-agent"
BUILT=false

# 4a: Check if binary already exists
if [ -f "$SENTRY_BIN" ] && [ -x "$SENTRY_BIN" ]; then
  info "Using existing binary: $SENTRY_BIN"
  BUILT=true
fi

# 4b: Check if running from repo (binary nearby)
if [ "$BUILT" = false ] && [ -n "$REPO_DIR" ]; then
  if [ -f "$REPO_DIR/sentry-agent-linux" ]; then
    cp "$REPO_DIR/sentry-agent-linux" "$SENTRY_BIN"
    chmod +x "$SENTRY_BIN"
    ok "Copied binary from repo"
    BUILT=true
  elif [ -f "$REPO_DIR/sentry/sentry-agent" ]; then
    cp "$REPO_DIR/sentry/sentry-agent" "$SENTRY_BIN"
    chmod +x "$SENTRY_BIN"
    ok "Copied binary from repo (sentry/)"
    BUILT=true
  fi
fi

# 4c: Git clone repo + build from source
if [ "$BUILT" = false ]; then
  if command -v git &>/dev/null && command -v go &>/dev/null; then
    info "Building from source (git + go)..."
    TMP_DIR=$(mktemp -d)
    git clone --depth=1 "https://github.com/UNKNOWN052409/vps-manager-.git" "$TMP_DIR/ovps" 2>/dev/null || {
      warn "Git clone failed — trying download instead"
      rm -rf "$TMP_DIR"
    }
    if [ -d "$TMP_DIR/ovps" ]; then
      (cd "$TMP_DIR/ovps/sentry" && go build -ldflags="-s -w" -o "$SENTRY_BIN" ./cmd/agent/) && {
        ok "Built from source: $(ls -lh "$SENTRY_BIN" | awk '{print $5}')"
        BUILT=true
      }
      rm -rf "$TMP_DIR"
      command -v strip &>/dev/null && strip "$SENTRY_BIN" 2>/dev/null || true
    fi
  fi
fi

# 4d: Download pre-built release
RELEASE_URL="https://github.com/UNKNOWN052409/vps-manager-/releases/latest/download/sentry-agent-${OS}-${ARCH}"
if [ "$BUILT" = false ]; then
  info "Downloading pre-built binary..."
  curl -fsSL -o "$SENTRY_BIN" "$RELEASE_URL" && {
    chmod +x "$SENTRY_BIN"
    command -v strip &>/dev/null && strip "$SENTRY_BIN" 2>/dev/null || true
    ok "Downloaded: $(ls -lh "$SENTRY_BIN" | awk '{print $5}')"
    BUILT=true
  } || warn "Download failed — trying GitHub release API"
fi

# 4e: Fallback — download from latest GitHub release via API
if [ "$BUILT" = false ]; then
  info "Trying GitHub release API..."
  API_URL=$(curl -sL https://api.github.com/repos/UNKNOWN052409/vps-manager-/releases/latest 2>/dev/null \
    | grep "browser_download_url.*sentry-agent-${OS}-${ARCH}" | head -1 | cut -d'"' -f4)
  if [ -n "$API_URL" ]; then
    curl -fsSL -o "$SENTRY_BIN" "$API_URL" && {
      chmod +x "$SENTRY_BIN"
      ok "Downloaded from GitHub releases: $(ls -lh "$SENTRY_BIN" | awk '{print $5}')"
      BUILT=true
    }
  fi
fi

# 4f: Last resort — minimal bash sentry (no binary needed)
if [ "$BUILT" = false ]; then
  warn "Cannot get sentry-agent binary!"
  warn "Install Go + git, or download the binary manually to: $SENTRY_BIN"
  warn ""
  warn "Installing minimal bash-based connection (limited)..."
  # Create a minimal bash sentry that connects via WebSocket using curl
  install_minimal_sentry
  exit 0
fi

# ── Step 5: Write config ──
cat > "${INSTALL_DIR}/sentry.env" << ENVEOF
# OmegaVPS Sentry Config — Auto-generated
SENTRY_NODE_ID=${NODE_ID}
SENTRY_GROUP=${GROUP}
NEXUS_ADDR=${NEXUS_ADDR}
NEXUS_AUTH_TOKEN=${AUTH_TOKEN}
SENTRY_EXEC_WHITELIST=*
SENTRY_OFFERING=type=full

# Auto-detect WebSocket scheme (wss for HTTPS tunnels, ws otherwise)
if echo "${NEXUS_ADDR}" | grep -qiE "(trycloudflare|localhost|127.0.0.1)" 2>/dev/null; then
  if echo "${NEXUS_ADDR}" | grep -qi "trycloudflare"; then
    echo "SENTRY_WS_SCHEME=wss" >> "${INSTALL_DIR}/sentry.env"
  fi
fi
ENVEOF

# Disable heavy features on low-resource VPS
TOTAL_RAM=$(free -m 2>/dev/null | awk '/^Mem:/{print $2}')
TOTAL_CORES=$(nproc 2>/dev/null || echo 0)
if [ -n "$TOTAL_RAM" ] && [ "$TOTAL_RAM" -lt 512 ]; then
  warn "Low RAM (${TOTAL_RAM}MB) — disabling storage server + proxy"
  echo "SENTRY_DISABLE_STORAGE=true" >> "${INSTALL_DIR}/sentry.env"
  echo "SENTRY_DISABLE_PROXY=true" >> "${INSTALL_DIR}/sentry.env"
fi
if [ "$TOTAL_CORES" -le 1 ]; then
  warn "Single core — reducing heartbeat interval"
  echo "SENTRY_HEARTBEAT_INTERVAL=5" >> "${INSTALL_DIR}/sentry.env"
fi

ok "Config written to ${INSTALL_DIR}/sentry.env"

# ── Step 6: Install systemd service ──
info "Installing service..."
cat > "/tmp/omegavps-sentry.service" << SERVICEOF
[Unit]
Description=OmegaVPS Sentry Agent
After=network.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=${SENTRY_BIN}
EnvironmentFile=${INSTALL_DIR}/sentry.env
Restart=always
RestartSec=5
StartLimitInterval=0
LimitNOFILE=65536
OOMScoreAdjust=-500

[Install]
WantedBy=multi-user.target
SERVICEOF

if cp "/tmp/omegavps-sentry.service" /etc/systemd/system/omegavps-sentry.service 2>/dev/null; then
  systemctl daemon-reload 2>/dev/null
  systemctl enable omegavps-sentry 2>/dev/null
  systemctl restart omegavps-sentry 2>/dev/null
  ok "Sentry service installed + started"
else
  warn "Not root? Starting in background..."
  nohup "$SENTRY_BIN" > "${DATA_DIR}/sentry.log" 2>&1 &
  echo "$!" > "${DATA_DIR}/sentry.pid"
  ok "Sentry running in background (PID: $(cat ${DATA_DIR}/sentry.pid))"
  echo "  To stop: kill \$(cat ${DATA_DIR}/sentry.pid)"
fi

# ── Step 7: Install recovery watchdog ──
info "Installing recovery watchdog..."
WATCHDOG_URL="https://github.com/UNKNOWN052409/vps-manager-/releases/latest/download/watchdog-${OS}-${ARCH}"
WATCHDOG_BIN="${BIN_DIR}/watchdog"

# Try to download watchdog binary
if command -v curl &>/dev/null; then
  curl -fsSL -o "$WATCHDOG_BIN" "$WATCHDOG_URL" 2>/dev/null && chmod +x "$WATCHDOG_BIN" && \
    ok "Watchdog binary downloaded: $(ls -lh "$WATCHDOG_BIN" | awk '{print $5}')" || \
    rm -f "$WATCHDOG_BIN"
fi

# Shell-based watchdog fallback (always installed)
cat > "${BIN_DIR}/recover.sh" << 'RECOVER'
#!/usr/bin/env bash
# OmegaVPS Recovery Watchdog (shell fallback)
SERVICES="cloudflared omegavps-sentry frpc"
LOG="/var/log/omegavps-recover.log"
log() { echo "[$(date '+%Y-%m-%d %H:%M:%S')] $1" >> "$LOG"; }
for svc in $SERVICES; do
  if systemctl is-active --quiet "$svc" 2>/dev/null; then continue; fi
  if systemctl list-units --full -all 2>/dev/null | grep -q "$svc"; then
    log "⚠️ $svc DOWN — restarting..."
    systemctl restart "$svc" 2>/dev/null && log "✅ $svc restarted" || log "❌ $svc restart failed"
  fi
done
for proc in cloudflared frpc; do
  if command -v "$proc" &>/dev/null && ! pgrep -x "$proc" &>/dev/null; then
    log "⚠️ $proc missing — restarting..."
    command -v "$proc" &>/dev/null && "$proc" &>/dev/null &
  fi
done
RECOVER
chmod +x "${BIN_DIR}/recover.sh"

# Install cron or systemd timer
if command -v crontab &>/dev/null && crontab -l &>/dev/null 2>&1; then
  (crontab -l 2>/dev/null | grep -v 'omegavps-recover'; echo "*/2 * * * * ${BIN_DIR}/recover.sh") | crontab - 2>/dev/null
  ok "Cron watchdog installed (every 2 min)"
elif [ -d /etc/systemd/system ]; then
  cat > "/etc/systemd/system/omegavps-recover.service" << 'TIMER'
[Unit]
Description=OmegaVPS Recovery Check
[Service]
Type=oneshot
ExecStart=/opt/omegavps/bin/recover.sh
TIMER
  cat > "/etc/systemd/system/omegavps-recover.timer" << 'TIMERUNIT'
[Unit]
Description=OmegaVPS Recovery Timer
[Timer]
OnBootSec=30
OnUnitActiveSec=120
RandomizedDelaySec=10
[Install]
WantedBy=multi-user.target
TIMERUNIT
  systemctl daemon-reload 2>/dev/null
  systemctl enable omegavps-recover.timer 2>/dev/null
  systemctl start omegavps-recover.timer 2>/dev/null
  ok "Systemd timer watchdog installed"
fi

# Start watchdog binary if available
if [ -f "$WATCHDOG_BIN" ]; then
  nohup "$WATCHDOG_BIN" > "${DATA_DIR}/watchdog.log" 2>&1 &
  ok "Watchdog binary started (PID: $!)"
fi

echo ""
echo -e "${GREEN}  ╔══════════════════════════════════╗${NC}"
echo -e "${GREEN}  ║   ✅ VPS CONNECTED TO MESH!     ║${NC}"
echo -e "${GREEN}  ╚══════════════════════════════════╝${NC}"
echo ""
echo "  Node:     ${NODE_ID}"
echo "  Group:    ${GROUP}"
echo "  Nexus:    ${NEXUS_ADDR}"
echo "  PID:      $(cat ${DATA_DIR}/sentry.pid 2>/dev/null || echo 'systemd')"
echo ""
echo "  To check: systemctl status omegavps-sentry"
echo "  To exec:  curl -X POST http://${NEXUS_ADDR}/api/nodes/exec \\"
echo "              -H 'Content-Type: application/json' \\"
echo "              -d '{\"node_id\":\"${NODE_ID}\",\"command\":\"ls -la\",\"timeout\":\"10s\"}'"
echo ""

# ── Minimal Sentry (fallback when no binary available) ──
install_minimal_sentry() {
  warn "========================================"
  warn "  MINIMAL BASH SENTRY (limited mode)"
  warn "========================================"

  # Create a simple bash loop that sends heartbeats via HTTP polling
  cat > "${BIN_DIR}/minimal-sentry.sh" << 'MSENTRY'
#!/usr/bin/env bash
# Minimal bash-based sentry agent (fallback when no Go binary available)
# Sends heartbeats to Nexus via HTTP, checks for commands via polling.
NEXUS="${NEXUS_ADDR:-localhost:9090}"
TOKEN="${NEXUS_AUTH_TOKEN:-}"
NODE_ID="${SENTRY_NODE_ID:-unknown}"
GROUP="${SENTRY_GROUP:-default}"

while true; do
  # Send heartbeat
  curl -s -X POST "http://${NEXUS}/api/heartbeat" \
    -H "Content-Type: application/json" \
    -d "{\"node_id\":\"${NODE_ID}\",\"token\":\"${TOKEN}\",\"group\":\"${GROUP}\",\"cpu\":$(awk '{print $1*100}' /proc/loadavg 2>/dev/null || echo 0)}" \
    -o /dev/null 2>/dev/null || true

  # Check for pending commands
  CMD=$(curl -s "http://${NEXUS}/api/commands/${NODE_ID}" 2>/dev/null || echo "")
  if [ -n "$CMD" ] && [ "$CMD" != "null" ]; then
    eval "$CMD" 2>&1 | curl -s -X POST "http://${NEXUS}/api/commands/${NODE_ID}/result" --data-binary @- -o /dev/null 2>/dev/null || true
  fi

  sleep 5
done
MSENTRY
  chmod +x "${BIN_DIR}/minimal-sentry.sh"

  # Start it
  nohup "${BIN_DIR}/minimal-sentry.sh" > "${DATA_DIR}/sentry.log" 2>&1 &
  echo "$!" > "${DATA_DIR}/sentry.pid"

  ok "Minimal sentry started (PID: $(cat ${DATA_DIR}/sentry.pid))"
  ok "Install Go + git for full sentry: apt install golang git"
}

# ── Cleanup old sentry agents ──
OLD_PIDS=$(pgrep -f "sentry-agent.exe" 2>/dev/null || true)
if [ -n "$OLD_PIDS" ]; then
  kill $OLD_PIDS 2>/dev/null || true
fi
