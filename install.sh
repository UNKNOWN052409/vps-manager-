#!/usr/bin/env bash
# shellcheck disable=SC2034  # ARCH used across functions in download URL
# ═══════════════════════════════════════════════════════════════
# OmegaVPS — One-Line Installer
#   curl -fsSL https://omegavps.dev/install.sh | bash
# ═══════════════════════════════════════════════════════════════
set -e

# ── Color output ──
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; NC='\033[0m'
info()  { echo -e "${CYAN}[INFO]${NC} $1"; }
ok()    { echo -e "${GREEN}[OK]${NC}   $1"; }
warn()  { echo -e "${YELLOW}[WARN]${NC} $1"; }
err()   { echo -e "${RED}[ERR]${NC}  $1"; }

# ── Detect OS ──
OS="linux"
ARCH="amd64"
case "$(uname -s)" in
  Linux*)  OS="linux" ;;
  Darwin*) OS="darwin" ;;
  MINGW*|MSYS*) OS="windows" ;;
esac
case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  armv7l) ARCH="armv7" ;;
esac

# ── Config ──
INSTALL_DIR="${INSTALL_DIR:-/opt/omegavps}"
BIN_DIR="${INSTALL_DIR}/bin"
DATA_DIR="${INSTALL_DIR}/data"

# ── Parse mode ──
MODE="${1:-agent}"  # "nexus" or "agent"

usage() {
  echo "Usage: install.sh [nexus|agent]"
  echo ""
  echo "  nexus  — Install the central Nexus server (hub)"
  echo "  agent  — Install the Sentry agent on a VPS (default)"
  exit 1
}

# ── Phase 1: Dependencies ──
install_deps() {
  info "Checking dependencies..."
  local missing=""
  for cmd in curl tar; do
    if ! command -v $cmd &>/dev/null; then
      missing="$missing $cmd"
    fi
  done
  if [ -n "$missing" ]; then
    warn "Missing:$missing. Installing..."
    if command -v apt-get &>/dev/null; then
      sudo apt-get update && sudo apt-get install -y curl tar
    elif command -v yum &>/dev/null; then
      sudo yum install -y curl tar
    elif command -v apk &>/dev/null; then
      apk add curl tar
    else
      err "Please install:$missing manually"
      exit 1
    fi
  fi
  ok "Dependencies satisfied"
}

# ── Phase 2: Build or Download ──
install_binary() {
  info "Building OmegaVPS $MODE..."

  # Check if Go is available, otherwise try to download
  if command -v go &>/dev/null; then
    # Build from source
    SRC_DIR=$(mktemp -d)
    git clone --depth=1 https://github.com/UNKNOWN052409/vps-manager-.git "$SRC_DIR" 2>/dev/null || {
      warn "Git not available or repo not found. Using local source."
      SRC_DIR="$(dirname "$0")"
    }

    mkdir -p "$BIN_DIR"
    case "$MODE" in
      nexus)
        (cd "$SRC_DIR/nexus" && go build -o "$BIN_DIR/nexus_server" ./cmd/server/)
        ;;
      agent)
        (cd "$SRC_DIR/sentry" && go build -o "$BIN_DIR/sentry_agent" ./cmd/agent/)
        ;;
    esac
    ok "Built $MODE binary at $BIN_DIR"
  else
    err "Go is not installed. Install Go first: https://go.dev/dl/"
    exit 1
  fi
}

# ── Phase 3: Config ──
setup_config() {
  mkdir -p "$DATA_DIR"

  if [ "$MODE" = "nexus" ]; then
    # Generate config for Nexus
    if [ ! -f "$INSTALL_DIR/nexus.env" ]; then
      _nexus_token="$(openssl rand -hex 32 2>/dev/null || echo 'REPLACE_ME_NOW')"
      cat > "$INSTALL_DIR/nexus.env" << NEXUSEOF
# OmegaVPS Nexus Configuration
# ── Required ──
NEXUS_AUTH_TOKEN=${_nexus_token}

# ── Telegram (optional) ──
# Get token from @BotFather on Telegram
# TELEGRAM_BOT_TOKEN=
# ADMIN_CHAT_IDS=

# ── Provider API Keys (optional, for auto-revival) ──
# DIGITALOCEAN_TOKEN=
# LINODE_TOKEN=
# VULTR_API_KEY=

# ── Tunnel (optional, for global access) ──
# TUNNEL_PROVIDER=cloudflare   # or "ngrok"
# TUNNEL_DOMAIN=nexus.example.com
# TUNNEL_TOKEN=

# ── TLS (optional) ──
# TLS_CERT_PATH=
# TLS_KEY_PATH=

# ── Port (optional, default 9090) ──
# NEXUS_PORT=9090
NEXUSEOF
      ok "Nexus config created with random token"
    fi
  else
    # Generate config for Sentry agent
    if [ ! -f "$INSTALL_DIR/sentry.env" ]; then
      _sentry_token="$(openssl rand -hex 32 2>/dev/null || echo 'REPLACE_ME_NOW')"
      cat > "$INSTALL_DIR/sentry.env" << SENTRYEOF
# OmegaVPS Sentry Agent Configuration
# ── Required ──
SENTRY_NODE_ID=                          # Unique name for this VPS
NEXUS_ADDR=localhost:9090                # Nexus server address
NEXUS_AUTH_TOKEN=${_sentry_token}                # Must match Nexus token

# ── Group (optional, for multi-VPS management) ──
# SENTRY_GROUP=default
SENTRYEOF
      ok "Sentry config created with random token"
    fi
  fi

  ok "Config files created in $INSTALL_DIR"
}

# ── Phase 4: Service ──
install_service() {
  if [ "$OS" != "linux" ]; then
    warn "Auto-service install only on Linux. Run manually:"
    echo "  $BIN_DIR/${MODE}_server --config $INSTALL_DIR/${MODE}.env"
    return
  fi

  # Install binary as systemd service
  local svc_name="omegavps-$MODE"
  local env_file="$INSTALL_DIR/$MODE.env"

  cat > "/tmp/$svc_name.service" << SERVICEOF
[Unit]
Description=OmegaVPS $MODE
After=network.target

[Service]
Type=simple
ExecStart=$BIN_DIR/${MODE}_server
EnvironmentFile=$env_file
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
SERVICEOF

  sudo mv "/tmp/$svc_name.service" "/etc/systemd/system/$svc_name.service"
  sudo systemctl daemon-reload
  sudo systemctl enable "$svc_name"
  sudo systemctl start "$svc_name"

  ok "Service $svc_name installed and started"
  info "Status: sudo systemctl status $svc_name"
  info "Logs:   sudo journalctl -u $svc_name -f"
}

# ═══════════════ Main ═══════════════

echo ""
echo -e "${CYAN}  ╔══════════════════════════════╗${NC}"
echo -e "${CYAN}  ║    OmegaVPS Installer v1.0   ║${NC}"
echo -e "${CYAN}  ╚══════════════════════════════╝${NC}"
echo ""

install_deps
install_binary
setup_config
install_service

echo ""
echo -e "${GREEN}  ✅ OmegaVPS $MODE installed successfully!${NC}"
echo ""
echo "  Next steps:"
if [ "$MODE" = "nexus" ]; then
  echo "  1. Edit $INSTALL_DIR/nexus.env"
  echo "  2. Set NEXUS_AUTH_TOKEN to a strong random value"
  echo "  3. Create Telegram bot at @BotFather and get token"
  echo "  4. Add TELEGRAM_BOT_TOKEN and ADMIN_CHAT_IDS to nexus.env"
  echo "  5. Restart: sudo systemctl restart omegavps-nexus"
else
  echo "  1. Edit $INSTALL_DIR/sentry.env"
  echo "  2. Set SENTRY_NODE_ID and NEXUS_ADDR and NEXUS_AUTH_TOKEN"
  echo "  3. Restart: sudo systemctl restart omegavps-agent"
fi
echo ""
