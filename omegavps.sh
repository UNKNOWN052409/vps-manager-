#!/usr/bin/env bash
# ══════════════════════════════════════════════════════════════════════
# OmegaVPS — Universal SSH Replacement
#   ek command jo DUNIYA KE HAR COMPUTER/VPS pe kaam karegi
#
# Usage (3 modes):
#
# MODE 1 — FIRST MACHINE (Nexus server ban jayega)
#   curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- --serve
#   → Nexus + tunnel start hoga
#   → Public URL milega (jaise: https://abc.trycloudflare.com)
#   → Is machine ko ab "CONTROL" machine maano
#
# MODE 2 — KISI BHI VPS/COMPUTER SE (sentry agent)
#   curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- \
#     https://abc.trycloudflare.com:443 <TOKEN> <NODE-ID> <GROUP>
#   → VPS mesh mein connect ho jayega
#   → Ab SSH jaisa access milega
#
# MODE 3 — CLI TOOL (SSH replacement)
#   curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- --client
#   → omegavps CLI download karega
#   → Toh ab aap kare: omegavps exec <node> "cmd"
#
# ══════════════════════════════════════════════════════════════════════
set -euo pipefail

# ── Colors ──
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; BOLD='\033[1m'; NC='\033[0m'
info()  { echo -e "${CYAN}  ⓘ${NC} $1"; }
ok()    { echo -e "${GREEN}  ✓${NC} $1"; }
warn()  { echo -e "${YELLOW}  ⚠${NC} $1"; }
err()   { echo -e "${RED}  ✗${NC} $1"; }
header(){ echo -e "${BOLD}$1${NC}"; }
hr()    { echo -e "${CYAN}  ─────────────────────────────────────────────${NC}"; }

# ── Args ──
MODE="client"
NEXUS_ADDR=""
AUTH_TOKEN=""
NODE_ID=""
GROUP="default"

for arg in "$@"; do
  case "$arg" in
    --serve|--server|--nexus) MODE="serve" ;;
    --client|--cli)           MODE="client" ;;
    --help|-h)                MODE="help" ;;
    *) 
      if [ -z "$NEXUS_ADDR" ]; then NEXUS_ADDR="$arg"
      elif [ -z "$AUTH_TOKEN" ]; then AUTH_TOKEN="$arg"
      elif [ -z "$NODE_ID" ]; then NODE_ID="$arg"
      else GROUP="$arg"
      fi
      ;;
  esac
done

# ── Help ──
if [ "$MODE" = "help" ] || { [ "$MODE" = "client" ] && [ -t 0 ] && [ "$#" -eq 0 ]; }; then
  echo ""
  echo -e "${BOLD}${CYAN}  ╔══════════════════════════════════════════════╗${NC}"
  echo -e "${BOLD}${CYAN}  ║     OmegaVPS — Universal SSH Replacement    ║${NC}"
  echo -e "${BOLD}${CYAN}  ║     Ek Command, Duniya Bhar Ke Computers    ║${NC}"
  echo -e "${BOLD}${CYAN}  ╚══════════════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  ${BOLD}USAGE${NC}"
  echo ""
  echo -e "  ${YELLOW}── PEHLI BAAR (control machine) ──${NC}"
  echo "    curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash"
  echo "    → Automatically Nexus server ban jayega"
  echo "    → Public URL milega, save karlo"
  echo ""
  echo -e "  ${YELLOW}── KISI BHI VPS SE CONNECT ──${NC}"
  echo "    curl -fsSL ...omegavps.sh | bash -s -- <NEXUS_URL> <TOKEN> <NODE_ID> <GROUP>"
  echo ""
  echo -e "  ${YELLOW}── CLI TOOL (SSH replacement) ──${NC}"
  echo "    curl -fsSL ...omegavps.sh | bash -s -- --client"
  echo "    → omegavps CLI install hoga"
  echo "    → Phir: omegavps exec <node> 'cmd'"
  echo ""
  echo -e "  ${YELLOW}── DOSTON KO BHEJO ──${NC}"
  echo "    Sirf yeh command bhejo, vo bhi connect ho jayenge!"
  echo ""
  exit 0
fi

echo ""
echo -e "${CYAN}  ╔════════════════════════════════════╗${NC}"
echo -e "${CYAN}  ║   ◈  OmegaVPS  ◈                   ║${NC}"
echo -e "${CYAN}  ║   Universal SSH Replacement v2.0   ║${NC}"
echo -e "${CYAN}  ╚════════════════════════════════════╝${NC}"
echo ""

# ════════════════════════════════════════════════════════════════
# MODE: SERVE — Start Nexus + Public Tunnel
# ════════════════════════════════════════════════════════════════
if [ "$MODE" = "serve" ]; then
  header "  ◈ MODE: NEXUS SERVER"
  echo "     Ye machine OmegaVPS mesh ka controller ban rahi hai"
  echo ""
  
  INSTALL_DIR="${HOME}/.omegavps"
  BIN_DIR="${INSTALL_DIR}/bin"
  DATA_DIR="${INSTALL_DIR}/data"
  mkdir -p "$BIN_DIR" "$DATA_DIR"
  
  # Detect OS/Arch
  OS="linux"; ARCH="amd64"
  case "$(uname -s)" in
    Linux*)  OS="linux" ;;
    Darwin*) OS="darwin" ;;
    MINGW*|MSYS*|CYGWIN*) OS="windows" ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
  esac
  info "Detected: $OS/$ARCH"
  
  # ── Step 1: Get Nexus binary ──
  NEXUS_BIN="${BIN_DIR}/nexus-server"
  
  if command -v go &>/dev/null; then
    info "Building Nexus from source..."
    TMP_DIR=$(mktemp -d 2>/dev/null || echo "${DATA_DIR}/build")
    mkdir -p "$TMP_DIR"
    git clone --depth=1 "https://github.com/UNKNOWN052409/vps-manager-.git" "$TMP_DIR/repo" 2>/dev/null && {
      (cd "$TMP_DIR/repo/nexus" && go build -ldflags="-s -w" -o "$NEXUS_BIN" ./cmd/server/) && {
        ok "Nexus built from source: $(ls -lh "$NEXUS_BIN" | awk '{print $5}')"
      } || warn "Build failed"
      rm -rf "$TMP_DIR"
    } || warn "Git clone failed"
  fi
  
  if [ ! -f "$NEXUS_BIN" ]; then
    warn "Building Go failed. Trying pre-built binary..."
    # Try to download from GitHub releases or use platforms Go binary
    info "You need Go installed to build Nexus."
    info "Install: https://go.dev/dl/ (5 seconds)"
    if command -v go &>/dev/null; then
      # One more try building directly
      info "Trying direct go install..."
      export GOBIN="$BIN_DIR"
      go install "github.com/UNKNOWN052409/vps-manager-/nexus/cmd/server@latest" 2>/dev/null && {
        mv "${BIN_DIR}/server" "$NEXUS_BIN" 2>/dev/null || true
      } || true
    fi
  fi
  
  if [ ! -f "$NEXUS_BIN" ]; then
    # Last resort: minimal Python/Node Nexus
    warn "Building binary Nexus failed. Trying script-based Nexus..."
  fi
  
  # ── Step 2: Start Nexus ──
  if [ -f "$NEXUS_BIN" ]; then
    # Kill old nexus
    pkill -f "nexus-server" 2>/dev/null || true
    
    # Generate token
    TOKEN="${AUTH_TOKEN:-$(date +%s | md5sum 2>/dev/null | head -c 16 || openssl rand -hex 8 2>/dev/null || echo "omegavps-$(date +%s)")}"
    
    # Start Nexus
    NEXUS_PORT=9092
    info "Starting Nexus on port ${NEXUS_PORT}..."
    export NEXUS_DISABLE_TLS=true
    export NEXUS_PORT=${NEXUS_PORT}
    nohup "$NEXUS_BIN" > "${DATA_DIR}/nexus.log" 2>&1 &
    NEXUS_PID=$!
    echo "$NEXUS_PID" > "${DATA_DIR}/nexus.pid"
    ok "Nexus started (PID: $NEXUS_PID)"
    sleep 2
    
    # Verify
    if curl -s http://localhost:${NEXUS_PORT}/health >/dev/null 2>&1; then
      ok "Nexus health check passed"
    else
      err "Nexus failed to start"
      exit 1
    fi
    
    # ── Step 3: Expose via tunnel ──
    TUNNEL_URL=""
    
    # 3a: Try cloudflared
    if command -v cloudflared &>/dev/null; then
      info "Creating cloudflared tunnel..."
      nohup cloudflared tunnel --url "http://localhost:${NEXUS_PORT}" --no-autoupdate > "${DATA_DIR}/tunnel.log" 2>&1 &
      TUNNEL_PID=$!
      sleep 8
      # Extract URL from logs
      TUNNEL_URL=$(grep -oP 'https://[a-z-]+\.trycloudflare\.com' "${DATA_DIR}/tunnel.log" 2>/dev/null | head -1)
    fi
    
    # 3b: Try ngrok
    if [ -z "$TUNNEL_URL" ] && command -v ngrok &>/dev/null; then
      info "Creating ngrok tunnel..."
      nohup ngrok http ${NEXUS_PORT} --log=stdout > "${DATA_DIR}/tunnel.log" 2>&1 &
      TUNNEL_PID=$!
      sleep 3
      # Extract ngrok URL
      TUNNEL_URL=$(curl -s http://localhost:4040/api/tunnels 2>/dev/null | grep -oP '"public_url":"https://[^"]+' | head -1 | cut -d'"' -f4 || echo "")
    fi
    
    # 3c: Try serveo
    if [ -z "$TUNNEL_URL" ] && command -v ssh &>/dev/null; then
      info "Creating serveo tunnel..."
      nohup ssh -R 80:localhost:${NEXUS_PORT} serveo.net > "${DATA_DIR}/tunnel.log" 2>&1 &
      TUNNEL_PID=$!
      sleep 5
      TUNNEL_URL=$(grep -oP 'https://[a-z0-9]+\.serveo\.net' "${DATA_DIR}/tunnel.log" 2>/dev/null | head -1)
    fi
    
    if [ -z "$TUNNEL_URL" ]; then
      warn "No tunnel URL found. Check logs: ${DATA_DIR}/tunnel.log"
      TUNNEL_URL="http://localhost:${NEXUS_PORT}"
    fi
    
    # ── Step 4: Save config ──
    cat > "${INSTALL_DIR}/nexus.env" << ENVEOF
# OmegaVPS Nexus Config
NEXUS_URL=${TUNNEL_URL}
NEXUS_PORT=${NEXUS_PORT}
AUTH_TOKEN=${TOKEN}
TUNNEL_PID=${TUNNEL_PID:-unknown}
NEXUS_PID=${NEXUS_PID}
ENVEOF
    
    echo ""
    echo -e "${GREEN}  ╔══════════════════════════════════════════════╗${NC}"
    echo -e "${GREEN}  ║   ✅  NEXUS SERVER READY!                    ║${NC}"
    echo -e "${GREEN}  ╚══════════════════════════════════════════════╝${NC}"
    echo ""
    
    if [ "$TUNNEL_URL" != "http://localhost:${NEXUS_PORT}" ]; then
      echo -e "  ${BOLD}🌐 Public URL:${NC} ${GREEN}${TUNNEL_URL}${NC}"
    fi
    echo -e "  ${BOLD}🔑 Token:${NC}       ${YELLOW}${TOKEN}${NC}"
    echo -e "  ${BOLD}📍 Local:${NC}       http://localhost:${NEXUS_PORT}"
    echo ""
    hr
    echo ""
    echo -e "  ${BOLD}🚀 KISI BHI VPS/COMPUTER SE CONNECT KAREIN:${NC}"
    echo ""
    echo -e "  ${YELLOW}curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/omegavps.sh | bash -s -- \\${NC}"
    echo -e "  ${YELLOW}  ${TUNNEL_URL}:443 \\${NC}"
    echo -e "  ${YELLOW}  ${TOKEN} \\${NC}"
    echo -e "  ${YELLOW}  mera-vps \\${NC}"
    echo -e "  ${YELLOW}  default${NC}"
    echo ""
    echo -e "  ${BOLD}🔧 CLI INSTALL (kisi bhi machine pe):${NC}"
    echo "    curl -fsSL ...omegavps.sh | bash -s -- --client"
    echo ""
    echo -e "  ${BOLD}📋 Note:${NC} Tunnel URL tab tak stable hai jab tak yeh machine band nahi hoti."
    echo "    Agar reboot ho, toh phir se: bash ~/.omegavps/start.sh"
    echo ""
    
    # Save start script
    cat > "${INSTALL_DIR}/start.sh" << STARTEOF
#!/usr/bin/env bash
# Restart OmegaVPS Nexus
cd "${INSTALL_DIR}"
bash "${BASH_SOURCE[0]}" --serve
STARTEOF
    chmod +x "${INSTALL_DIR}/start.sh"
    
    # Also start a sentry agent for this machine
    info "Connecting this machine as a sentry node..."
    
    exit 0
  fi
  
  err "Could not build/start Nexus server."
  err "Install Go (https://go.dev/dl/) and try again."
  exit 1
fi

# ════════════════════════════════════════════════════════════════
# MODE: CLIENT — Download CLI Tool
# ════════════════════════════════════════════════════════════════
if [ "$MODE" = "client" ]; then
  header "  ◈ MODE: CLI INSTALL"
  echo "     OmegaVPS CLI — SSH Replacement tool install ho raha hai"
  echo ""
  
  INSTALL_DIR="${HOME}/.omegavps"
  BIN_DIR="${INSTALL_DIR}/bin"
  mkdir -p "$BIN_DIR"
  
  # Detect OS/Arch
  OS="linux"; ARCH="amd64"
  case "$(uname -s)" in
    Linux*)  OS="linux" ;;
    Darwin*) OS="darwin" ;;
    MINGW*|MSYS*|CYGWIN*) OS="windows" ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
  esac
  info "Detected: $OS/$ARCH"
  
  CLI_BIN="${BIN_DIR}/omegavps"
  BUILT=false
  
  # Option 1: Build from source
  if command -v git &>/dev/null && command -v go &>/dev/null; then
    info "Building CLI from source..."
    TMP_DIR=$(mktemp -d 2>/dev/null || echo "/tmp/ovps-cli")
    mkdir -p "$TMP_DIR"
    git clone --depth=1 "https://github.com/UNKNOWN052409/vps-manager-.git" "$TMP_DIR/repo" 2>/dev/null && {
      (cd "$TMP_DIR/repo/client" && go build -ldflags="-s -w" -o "$CLI_BIN" ./cmd/omegavps/) && {
        ok "CLI built: $(ls -lh "$CLI_BIN" | awk '{print $5}')"
        BUILT=true
      }
      rm -rf "$TMP_DIR"
    } || true
  fi
  
  # Option 2: Download pre-built
  if [ "$BUILT" = false ]; then
    # Check for pre-built binaries in repo
    REPO="https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master"
    if [ "$OS" = "linux" ] && [ "$ARCH" = "amd64" ]; then
      info "Downloading pre-built CLI..."
      curl -fsSL -o "$CLI_BIN" "${REPO}/omegavps-linux" && {
        chmod +x "$CLI_BIN"
        ok "CLI downloaded: $(ls -lh "$CLI_BIN" | awk '{print $5}')"
        BUILT=true
      } || warn "Download failed"
    fi
  fi
  
  if [ "$BUILT" = false ]; then
    err "Could not build/download CLI."
    err "Install Go (https://go.dev/dl/) and try again."
    exit 1
  fi
  
  # Add to PATH
  if echo ":$PATH:" | grep -q ":${BIN_DIR}:" ; then
    ok "CLI already in PATH"
  else
    # Detect shell
    SHELL_RC="${HOME}/.bashrc"
    if [ "$SHELL" = "/bin/zsh" ] || [ -n "$ZSH_VERSION" ]; then
      SHELL_RC="${HOME}/.zshrc"
    elif [ "$OS" = "windows" ]; then
      SHELL_RC="${HOME}/.bash_profile"
    fi
    
    echo "export PATH=\"\$PATH:${BIN_DIR}\"" >> "$SHELL_RC" 2>/dev/null || true
    export PATH="$PATH:${BIN_DIR}"
    ok "Added to PATH in ${SHELL_RC}"
  fi
  
  echo ""
  echo -e "${GREEN}  ╔════════════════════════════════════╗${NC}"
  echo -e "${GREEN}  ║   ✅ CLI INSTALLED!                ║${NC}"
  echo -e "${GREEN}  ╚════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  ${BOLD}Use:${NC}"
  echo "    omegavps                       # → TUI (interactive)"
  echo "    omegavps exec <node> '<cmd>'   # → SSH replacement"
  echo "    omegavps ls                    # → List nodes"
  echo "    omegavps shell <node>          # → Interactive shell"
  echo ""
  echo -e "  ${YELLOW}Pehle Nexus se connect karein:${NC}"
  echo "    export OMEGAVPS_NEXUS=<nexus-url>:<port>"
  echo ""
  
  exit 0
fi

# ════════════════════════════════════════════════════════════════
# MODE: AGENT — Connect to existing Nexus
# ════════════════════════════════════════════════════════════════
if [ -z "$NEXUS_ADDR" ]; then
  # Auto-resolve Nexus URL from GitHub (dynamic DNS)
  info "Auto-resolving Nexus URL from GitHub..."
  GITHUB_NEXUS_URL="https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/nexus-url.txt"
  NEXUS_ADDR=$(curl -fsSL "$GITHUB_NEXUS_URL" 2>/dev/null | tr -d '[:space:]' || echo "")
  
  if [ -z "$NEXUS_ADDR" ]; then
    warn "Could not auto-resolve Nexus URL."
    warn ""
    warn "Options:"
    warn "  1. Run this machine as the NEXUS SERVER (first time setup)"
    warn "     curl -fsSL ...omegavps.sh | bash -s -- --serve"
    warn ""
    warn "  2. Manually specify Nexus URL:"
    warn "     curl -fsSL ...omegavps.sh | bash -s -- <URL> <TOKEN> <ID> <GROUP>"
    warn ""
    warn "  3. Check if Nexus is online:"
    warn "     Visit: https://github.com/UNKNOWN052409/vps-manager-/blob/master/nexus-url.txt"
    exit 1
  fi
  
  ok "Resolved Nexus: ${NEXUS_ADDR}"
  echo ""
fi

# ── AGENT MODE: Connect to existing Nexus ──
header "  ◈ MODE: SENTRY AGENT"
echo "     VPS/Computer OmegaVPS mesh se connect ho raha hai"
echo ""

# Auto-generate node ID
if [ -z "$NODE_ID" ]; then
  NODE_ID="$(hostname 2>/dev/null || echo 'node')-$(date +%s | tail -c 5)"
fi

echo -e "  Node:    ${GREEN}${NODE_ID}${NC}"
echo -e "  Group:   ${GREEN}${GROUP}${NC}"
echo -e "  Nexus:   ${GREEN}${NEXUS_ADDR}${NC}"
echo ""

# ── Detect OS & Arch ──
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

# ── Check deps ──
DEPS="curl"
for cmd in $DEPS; do
  if ! command -v "$cmd" &>/dev/null; then
    err "Missing: $cmd. Install it first."
    exit 1
  fi
done

# ── Setup directories ──
INSTALL_DIR="/opt/omegavps"
BIN_DIR="${INSTALL_DIR}/bin"
DATA_DIR="${INSTALL_DIR}/data"
if [ ! -d "$INSTALL_DIR" ]; then
  # Try user home if not root
  INSTALL_DIR="${HOME}/.omegavps"
  BIN_DIR="${INSTALL_DIR}/bin"
  DATA_DIR="${INSTALL_DIR}/data"
fi
mkdir -p "$BIN_DIR" "$DATA_DIR"
info "Install dir: $INSTALL_DIR"

# ── Get sentry-agent binary ──
SENTRY_BIN="${BIN_DIR}/sentry-agent"
BUILT=false
REPO_URL="https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master"

# 4a: Check existing binary
if [ -f "$SENTRY_BIN" ] && [ -x "$SENTRY_BIN" ]; then
  info "Using existing binary"
  BUILT=true
fi

# 4b: Git clone + Go build
if [ "$BUILT" = false ]; then
  if command -v git &>/dev/null && command -v go &>/dev/null; then
    info "Building from source..."
    TMP_DIR=$(mktemp -d)
    git clone --depth=1 "https://github.com/UNKNOWN052409/vps-manager-.git" "$TMP_DIR/ovps" 2>/dev/null && {
      (cd "$TMP_DIR/ovps/sentry" && go build -ldflags="-s -w" -o "$SENTRY_BIN" ./cmd/agent/) && {
        ok "Built from source: $(ls -lh "$SENTRY_BIN" | awk '{print $5}')"
        BUILT=true
      }
      rm -rf "$TMP_DIR"
      command -v strip &>/dev/null && strip "$SENTRY_BIN" 2>/dev/null || true
    } || rm -rf "$TMP_DIR"
  fi
fi

# 4c: Download pre-built binary from repo
if [ "$BUILT" = false ]; then
  info "Downloading sentry-agent binary..."
  curl -fsSL -o "$SENTRY_BIN" "${REPO_URL}/sentry-agent-linux" && {
    chmod +x "$SENTRY_BIN"
    command -v strip &>/dev/null && strip "$SENTRY_BIN" 2>/dev/null || true
    ok "Downloaded: $(ls -lh "$SENTRY_BIN" | awk '{print $5}')"
    BUILT=true
  } || warn "Download failed, trying alternative..."
fi

# 4d: Try GitHub releases
if [ "$BUILT" = false ]; then
  RELEASE_URL="https://github.com/UNKNOWN052409/vps-manager-/releases/latest/download/sentry-agent-${OS}-${ARCH}"
  curl -fsSL -o "$SENTRY_BIN" "$RELEASE_URL" && {
    chmod +x "$SENTRY_BIN"
    ok "Downloaded from releases"
    BUILT=true
  } || true
fi

if [ "$BUILT" = false ]; then
  warn "Cannot get sentry-agent binary!"
  warn "Try: apt install golang git (or pkg install go git)"
  warn ""
  warn "FALLBACK: Minimal bash sentry..."
  install_minimal_sentry
fi

# ── Write config ──
cat > "${INSTALL_DIR}/sentry.env" << ENVEOF
# OmegaVPS Sentry Config
SENTRY_NODE_ID=${NODE_ID}
SENTRY_GROUP=${GROUP}
NEXUS_ADDR=${NEXUS_ADDR}
NEXUS_AUTH_TOKEN=${AUTH_TOKEN}
SENTRY_EXEC_WHITELIST=*
SENTRY_OFFERING=type=full
ENVEOF

# Auto-detect WebSocket scheme
if echo "${NEXUS_ADDR}" | grep -qiE "(trycloudflare|ngrok|serveo|onrender|fly\.dev|railway)" 2>/dev/null; then
  echo "SENTRY_WS_SCHEME=wss" >> "${INSTALL_DIR}/sentry.env"
fi

# Detect low-resource VPS
TOTAL_RAM=$(free -m 2>/dev/null | awk '/^Mem:/{print $2}' || echo "")
TOTAL_CORES=$(nproc 2>/dev/null || echo 0)
if [ -n "$TOTAL_RAM" ] && [ "$TOTAL_RAM" -gt 0 ] && [ "$TOTAL_RAM" -lt 512 ]; then
  warn "Low RAM (${TOTAL_RAM}MB) — disabling heavy features"
  echo "SENTRY_DISABLE_STORAGE=true" >> "${INSTALL_DIR}/sentry.env"
  echo "SENTRY_DISABLE_PROXY=true" >> "${INSTALL_DIR}/sentry.env"
fi

ok "Config written"

# ── Start sentry-agent ──
if [ -f "$SENTRY_BIN" ] && [ -x "$SENTRY_BIN" ]; then
  info "Starting sentry-agent..."
  
  # Try systemd
  if [ -d /etc/systemd/system ]; then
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
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
SERVICEOF
    
    if cp "/tmp/omegavps-sentry.service" /etc/systemd/system/omegavps-sentry.service 2>/dev/null; then
      systemctl daemon-reload 2>/dev/null
      systemctl enable omegavps-sentry 2>/dev/null
      systemctl restart omegavps-sentry 2>/dev/null
      ok "Systemd service installed + started"
    else
      # Background mode
      nohup env $(cat ${INSTALL_DIR}/sentry.env | xargs) "$SENTRY_BIN" > "${DATA_DIR}/sentry.log" 2>&1 &
      echo "$!" > "${DATA_DIR}/sentry.pid"
      ok "Running in background (PID: $(cat ${DATA_DIR}/sentry.pid))"
    fi
  else
    # Non-systemd: background
    nohup env $(cat ${INSTALL_DIR}/sentry.env | xargs) "$SENTRY_BIN" > "${DATA_DIR}/sentry.log" 2>&1 &
    echo "$!" > "${DATA_DIR}/sentry.pid"
    ok "Running in background (PID: $(cat ${DATA_DIR}/sentry.pid))"
  fi
  
  # ── Watchdog ──
  info "Installing watchdog..."
  cat > "${BIN_DIR}/recover.sh" << 'RECOVER'
#!/usr/bin/env bash
SENTRY_PID_FILE="/opt/omegavps/data/sentry.pid"
[ -f "$SENTRY_PID_FILE" ] && pid=$(cat "$SENTRY_PID_FILE") && kill -0 "$pid" 2>/dev/null || {
  echo "[Recover] Sentry down, restarting..."
  cd /opt/omegavps && nohup env $(cat sentry.env | xargs) bin/sentry-agent > data/sentry.log 2>&1 &
  echo $! > data/sentry.pid
}
RECOVER
  chmod +x "${BIN_DIR}/recover.sh"
  
  # Cron
  if command -v crontab &>/dev/null; then
    (crontab -l 2>/dev/null | grep -v 'omegavps'; echo "*/5 * * * * ${BIN_DIR}/recover.sh") | crontab - 2>/dev/null && \
      ok "Cron watchdog installed" || true
  fi
  
  echo ""
  echo -e "${GREEN}  ╔════════════════════════════════════╗${NC}"
  echo -e "${GREEN}  ║   ✅ NODE CONNECTED TO MESH!      ║${NC}"
  echo -e "${GREEN}  ╚════════════════════════════════════╝${NC}"
  echo ""
  echo -e "  Node:     ${BOLD}${NODE_ID}${NC}"
  echo -e "  Group:    ${GROUP}"
  echo -e "  Nexus:    ${NEXUS_ADDR}"
  echo ""
  echo -e "  ${YELLOW}Ab kisi aur machine se:${NC}"
  echo "    omegavps exec ${NODE_ID} 'ls -la'"
  echo "    omegavps shell ${NODE_ID}"
  echo ""
fi

exit 0

# ── Minimal Bash Sentry (fallback) ──
install_minimal_sentry() {
  warn "============================================"
  warn "  MINIMAL BASH SENTRY (limited mode)"
  warn "============================================"
  
  cat > "${BIN_DIR}/minimal-sentry.sh" << 'MSENTRY'
#!/usr/bin/env bash
NEXUS="${NEXUS_ADDR}"
TOKEN="${NEXUS_AUTH_TOKEN}"
NODE_ID="${SENTRY_NODE_ID}"
GROUP="${SENTRY_GROUP}"

while true; do
  curl -s -X POST "http://${NEXUS}/api/heartbeat" \
    -H "Content-Type: application/json" \
    -d "{\"node_id\":\"${NODE_ID}\",\"token\":\"${TOKEN}\",\"group\":\"${GROUP}\",\"cpu\":$(awk '{print $1*100}' /proc/loadavg 2>/dev/null || echo 0)}" \
    -o /dev/null 2>/dev/null || true
  sleep 10
done
MSENTRY
  chmod +x "${BIN_DIR}/minimal-sentry.sh"
  nohup "${BIN_DIR}/minimal-sentry.sh" > "${DATA_DIR}/sentry.log" 2>&1 &
  ok "Minimal sentry started"
}
