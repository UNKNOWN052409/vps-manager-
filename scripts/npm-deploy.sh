#!/bin/bash
# ════════════════════════════════════════════════════════════════
#  Fabric NPM-Only Deployment Script (rule.md compliant)
#  ⚡ Zero Go/Git required. Pure npm.
# ════════════════════════════════════════════════════════════════
set -euo pipefail

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; CYAN='\033[0;36m'; NC='\033[0m'
info()  { echo -e "${GREEN}[✓]${NC} $1"; }
warn()  { echo -e "${YELLOW}[!]${NC} $1"; }
err()   { echo -e "${RED}[✗]${NC} $1"; }
step()  { echo -e "\n${CYAN}═══ $1 ═══${NC}"; }

# ════════════════════════════════════════════════════════════════
#  DETECT MODE
# ════════════════════════════════════════════════════════════════
MODE="${1:-help}"
case "$MODE" in
  master|core|server)
    MODE="master"
    ;;
  cell|student|connect)
    MODE="cell"
    ;;
  phone|mobile|internet|consume)
    MODE="phone"
    ;;
  verify|status|health)
    MODE="verify"
    ;;
  help|--help|-h)
    echo ""
    echo "Fabric NPM Deployment — One Line Setup"
    echo ""
    echo "USAGE:"
    echo "  bash npm-deploy.sh master [--port PORT] [--token TOKEN]"
    echo "    → Set up this VPS as the Fabric Core (master)"
    echo ""
    echo "  bash npm-deploy.sh cell <CORE_IP>:<PORT> <TOKEN> [NODE_ID]"
    echo "    → Join an existing Core as a Cell (student)"
    echo ""
    echo "  bash npm-deploy.sh phone <CORE_IP>:<PORT> <SHARE_TOKEN>"
    echo "    → Share bandwidth through Core (mobile/phone mode)"
    echo ""
    echo "  bash npm-deploy.sh verify <CORE_IP>:<PORT> <TOKEN>"
    echo "    → Verify Core is running and Cells are connected"
    echo ""
    echo "EXAMPLES:"
    echo "  # On Zo Computer VPS (as root):"
    echo "    curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/scripts/npm-deploy.sh | bash -s master --port 9090"
    echo ""
    echo "  # On student VPS:"
    echo "    curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/scripts/npm-deploy.sh | bash -s cell 192.168.1.100:9090 mytoken"
    echo ""
    echo "  # On Windows laptop (Git Bash):"
    echo "    curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/scripts/npm-deploy.sh | bash -s cell 192.168.1.100:9090 mytoken win-lap"
    echo ""
    echo "  # On Android (Termux):"
    echo "    apt install curl nodejs"
    echo "    curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/scripts/npm-deploy.sh | bash -s phone 192.168.1.100:9090 myshare"
    echo ""
    exit 0
    ;;
  *)
    err "Unknown mode: $MODE. Use: master | cell | phone | verify"
    exit 1
    ;;
esac

# ════════════════════════════════════════════════════════════════
#  COMMON: Ensure Node.js + npm
# ════════════════════════════════════════════════════════════════
ensure_node() {
  if ! command -v node &>/dev/null; then
    warn "Node.js not found. Installing..."
    if command -v apt-get &>/dev/null; then
      curl -fsSL https://deb.nodesource.com/setup_20.x | bash -
      apt-get install -y nodejs
    elif command -v apk &>/dev/null; then
      apk add nodejs npm
    elif command -v pkg &>/dev/null; then
      # Termux
      pkg install nodejs -y
    else
      err "Please install Node.js manually: https://nodejs.org"
      exit 1
    fi
  fi
  info "Node.js $(node --version), npm $(npm --version)"
}

# ════════════════════════════════════════════════════════════════
#  MODE 1: MASTER (Core Server)
# ════════════════════════════════════════════════════════════════
deploy_master() {
  ensure_node

  # Parse args
  PORT="9090"
  TOKEN=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --port|-p) PORT="$2"; shift 2 ;;
      --token|-t) TOKEN="$2"; shift 2 ;;
      *) shift ;;
    esac
  done

  # Generate token if not provided
  if [[ -z "$TOKEN" ]]; then
    TOKEN=$(node -e "console.log(require('crypto').randomBytes(24).toString('hex'))")
  fi

  echo ""
  echo "═══════════════════════════════════════════════════"
  echo "  🏰 FABRIC MASTER DEPLOY"
  echo "═══════════════════════════════════════════════════"
  echo ""
  echo "  Port:       $PORT"
  echo "  Token:      ${TOKEN:0:16}... (saved to /root/.fabric/token)"
  echo ""

  # Save token
  mkdir -p /root/.fabric
  echo "$TOKEN" > /root/.fabric/token
  chmod 600 /root/.fabric/token

  # Install fabric-cell globally from GitHub or Core CDN
  step "Installing @fancide/fabric-cell via npm..."
  if command -v fabric-cell &>/dev/null; then
    info "fabric-cell already installed: $(which fabric-cell)"
  else
    # Try Core CDN first (faster), fall back to GitHub raw
    echo "  Downloading from Core CDN..."
    npm install -g "https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz" 2>/dev/null || {
      echo "  Falling back to GitHub raw..."
      npm install -g "https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell.tgz" 2>&1
    } || {
      err "npm install failed! Check network."
      exit 1
    }
    info "fabric-cell installed"
  fi

  # Check if already running
  if curl -sf "http://localhost:$PORT/health" &>/dev/null; then
    info "Core already running on port $PORT"
    curl -s "http://localhost:$PORT/health" | head -1
    echo ""
    cat /root/.fabric/token
    return
  fi

  # Start Core via systemd (if available)
  if command -v systemctl &>/dev/null && [[ -d /run/systemd/system ]]; then
    step "Installing systemd service..."
    cat > /etc/systemd/system/fabric-core.service << 'EOF'
[Unit]
Description=Fabric Core Server (Master)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=fabric-cell server --port PORT_PLACEHOLDER
Environment=NEXUS_AUTH_TOKEN=TOKEN_PLACEHOLDER
Restart=always
RestartSec=5
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
EOF
    # Replace placeholders
    sed -i "s/PORT_PLACEHOLDER/$PORT/g" /etc/systemd/system/fabric-core.service
    sed -i "s/TOKEN_PLACEHOLDER/$TOKEN/g" /etc/systemd/system/fabric-core.service

    systemctl daemon-reload
    systemctl enable fabric-core.service
    systemctl start fabric-core.service

    # Wait for it
    for i in $(seq 1 15); do
      if curl -sf "http://localhost:$PORT/health" &>/dev/null; then
        info "Core started and healthy on port $PORT"
        break
      fi
      sleep 1
    done
  else
    # Fallback: foreground process with nohup
    step "No systemd — starting in background..."
    nohup fabric-cell server --port "$PORT" --token "$TOKEN" > /root/.fabric/core.log 2>&1 &
    echo "$!" > /root/.fabric/core.pid
    sleep 3
    if curl -sf "http://localhost:$PORT/health" &>/dev/null; then
      info "Core started in background (PID: $(cat /root/.fabric/core.pid))"
    else
      warn "Core may still be starting. Check: tail /root/.fabric/core.log"
    fi
  fi

  # Final output
  echo ""
  echo "═══════════════════════════════════════════════════"
  echo "  ✅ MASTER READY"
  echo "═══════════════════════════════════════════════════"
  echo ""
  echo "  Core:      http://localhost:$PORT/health"
  echo "  Token:     $TOKEN"
  echo "  Node ID:   $(hostname)-master"
  echo ""

  if command -v systemctl &>/dev/null; then
    echo "  Logs:      journalctl -u fabric-core.service -f"
  else
    echo "  Logs:      tail -f /root/.fabric/core.log"
  fi
  echo ""
  echo "  📱 Student VPS connect:"
  echo "    bash npm-deploy.sh cell $(curl -4 -s ifconfig.me 2>/dev/null || echo '<PUBLIC_IP>'):$PORT $TOKEN"
  echo ""
  echo "  💻 Laptop connect:"
  echo "    bash npm-deploy.sh cell $(curl -4 -s ifconfig.me 2>/dev/null || echo '<PUBLIC_IP>'):$PORT $TOKEN win-lap"
  echo ""
  echo "  📱 Phone (Termux) consume:"
  echo "    bash npm-deploy.sh phone $(curl -4 -s ifconfig.me 2>/dev/null || echo '<PUBLIC_IP>'):$PORT $TOKEN"
  echo ""
}

# ════════════════════════════════════════════════════════════════
#  MODE 2: CELL (Student VPS / Laptop)
# ════════════════════════════════════════════════════════════════
deploy_cell() {
  ensure_node

  CORE_ADDR="${1:-}"
  TOKEN="${2:-}"
  NODE_ID="${3:-cell-$(hostname 2>/dev/null || echo node)-$(date +%s)}"

  if [[ -z "$CORE_ADDR" || -z "$TOKEN" ]]; then
    err "Usage: bash npm-deploy.sh cell <CORE_IP>:<PORT> <TOKEN> [NODE_ID]"
    exit 1
  fi

  echo ""
  echo "═══════════════════════════════════════════════════"
  echo "  📡 FABRIC CELL DEPLOY"
  echo "═══════════════════════════════════════════════════"
  echo ""
  echo "  Core:      $CORE_ADDR"
  echo "  Node ID:   $NODE_ID"
  echo ""

  # Install fabric-cell
  if ! command -v fabric-cell &>/dev/null; then
    step "Installing @fancide/fabric-cell..."
    npm install -g "https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell.tgz" 2>&1 || {
      err "npm install failed!"
      exit 1
    }
  else
    info "fabric-cell already installed"
  fi

  # Check Core reachability
  PROTO="http"
  if echo "$CORE_ADDR" | grep -q ":443$"; then
    PROTO="https"
  fi

  if ! curl -sf --max-time 5 "$PROTO://$CORE_ADDR/health" &>/dev/null; then
    warn "Core at $CORE_ADDR not reachable yet. Will keep retrying in background."
    warn "Check: curl $PROTO://$CORE_ADDR/health"
  else
    info "Core reachable: $PROTO://$CORE_ADDR/health"
  fi

  # Start as cell via systemd
  if command -v systemctl &>/dev/null && [[ -d /run/systemd/system ]]; then
    step "Installing systemd service..."
    cat > /etc/systemd/system/fabric-cell.service << 'EOF'
[Unit]
Description=Fabric Cell (Compute + Bandwidth)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=fabric-cell connect CORE_PLACEHOLDER TOKEN_PLACEHOLDER NODE_PLACEHOLDER
Restart=always
RestartSec=10
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
EOF
    sed -i "s|CORE_PLACEHOLDER|$CORE_ADDR|g" /etc/systemd/system/fabric-cell.service
    sed -i "s|TOKEN_PLACEHOLDER|$TOKEN|g" /etc/systemd/system/fabric-cell.service
    sed -i "s|NODE_PLACEHOLDER|$NODE_ID|g" /etc/systemd/system/fabric-cell.service

    systemctl daemon-reload
    systemctl enable fabric-cell.service
    systemctl start fabric-cell.service
    info "Cell service started"
  else
    step "Starting cell in foreground (Ctrl+C to stop)..."
    info "Run in background: nohup fabric-cell connect $CORE_ADDR $TOKEN $NODE_ID &"
    exec fabric-cell connect "$CORE_ADDR" "$TOKEN" "$NODE_ID"
  fi

  echo ""
  echo "═══════════════════════════════════════════════════"
  echo "  ✅ CELL READY — $NODE_ID connected to $CORE_ADDR"
  echo "═══════════════════════════════════════════════════"
}

# ════════════════════════════════════════════════════════════════
#  MODE 3: PHONE (Bandwidth Consumer)
# ════════════════════════════════════════════════════════════════
deploy_phone() {
  ensure_node

  CORE_ADDR="${1:-}"
  TOKEN="${2:-}"

  if [[ -z "$CORE_ADDR" || -z "$TOKEN" ]]; then
    err "Usage: bash npm-deploy.sh phone <CORE_IP>:<PORT> <SHARE_TOKEN>"
    echo ""
    echo "  The share token is the same as the auth token on the master."
    echo "  Run this on your phone in Termux."
    exit 1
  fi

  echo ""
  echo "═══════════════════════════════════════════════════"
  echo "  📱 FABRIC PHONE CONSUMER"
  echo "═══════════════════════════════════════════════════"
  echo ""
  echo "  Core:      $CORE_ADDR"
  echo "  Mode:      Bandwidth consumer (--phone)"
  echo ""

  # Install fabric-cell
  if ! command -v fabric-cell &>/dev/null; then
    step "Installing @fancide/fabric-cell on phone..."
    npm install -g "https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell.tgz" 2>&1 || {
      err "npm install failed!"
      exit 1
    }
  else
    info "fabric-cell installed"
  fi

  # Test reachability
  PROTO="http"
  if echo "$CORE_ADDR" | grep -q ":443$"; then
    PROTO="https"
  fi

  if ! curl -sf --max-time 5 "$PROTO://$CORE_ADDR/health" &>/dev/null; then
    warn "Core at $CORE_ADDR not reachable directly."
    warn "Phone needs WiFi/data to reach Core. If no coverage, connect to WiFi first."
    warn "Once connected, traffic routes through Core → VPS bandwidth."
  else
    info "Core reachable at $CORE_ADDR"
  fi

  echo ""
  echo "Starting internet proxy on 0.0.0.0:1080"
  echo "All phone traffic routes through Core → VPS bandwidth pool"
  echo ""
  echo "📱 On phone:"
  echo "   Set WiFi proxy to $(curl -4 -s ifconfig.me 2>/dev/null || echo '<THIS_PHONE_IP>'):1080"
  echo ""
  echo "💻 On laptop (same WiFi):"
  echo "   Set proxy to $(hostname -I 2>/dev/null | awk '{print $1}' || echo '<PHONE_IP>'):1080"
  echo ""
  echo "Even if mobile data has no coverage, WiFi + this proxy still works."
  echo ""
  echo "Press Ctrl+C to stop."
  echo ""

  exec fabric-cell internet "$CORE_ADDR" "$TOKEN" --phone
}

# ════════════════════════════════════════════════════════════════
#  MODE 4: VERIFY
# ════════════════════════════════════════════════════════════════
verify() {
  CORE_ADDR="${1:-localhost:9090}"
  TOKEN="${2:-}"

  PROTO="http"
  if echo "$CORE_ADDR" | grep -q ":443$"; then
    PROTO="https"
  fi

  echo "═══════════════════════════════════════════════════"
  echo "  🩺 FABRIC HEALTH CHECK"
  echo "═══════════════════════════════════════════════════"
  echo ""

  # Core health
  echo -n "Core at $CORE_ADDR ... "
  HEALTH=$(curl -sf --max-time 5 "$PROTO://$CORE_ADDR/health" 2>/dev/null) && {
    echo "✅"
    echo "$HEALTH" | python3 -m json.tool 2>/dev/null || echo "$HEALTH"
  } || {
    echo "❌ Not reachable"
  }

  # Stats with auth
  if [[ -n "$TOKEN" ]]; then
    echo ""
    echo -n "Stats ... "
    STATS=$(curl -sf --max-time 5 -H "Authorization: Bearer $TOKEN" "$PROTO://$CORE_ADDR/api/stats" 2>/dev/null) && {
      echo "✅"
      echo "$STATS" | python3 -m json.tool 2>/dev/null || echo "$STATS"
    } || {
      echo "❌"
    }
  fi

  echo ""
  echo "To check connected nodes:"
  echo "  curl -sk -H 'Authorization: Bearer $TOKEN' $PROTO://$CORE_ADDR/api/stats"
  echo ""
}

# ════════════════════════════════════════════════════════════════
#  DISPATCH
# ════════════════════════════════════════════════════════════════
case "$MODE" in
  master) deploy_master "$@" ;;
  cell) deploy_cell "$@" ;;
  phone) deploy_phone "$@" ;;
  verify) verify "$@" ;;
esac
