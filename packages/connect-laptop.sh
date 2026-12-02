#!/bin/bash
set -euo pipefail
# ──────────────────────────────────────────────────────────────
#  💻 Connect Laptop as Fabric Cell to VPS Primary
#  Yeh script laptop ko VPS ke secondary cell me badalti hai.
#  Jab VPS deploy ho chuka ho, laptop pe yeh command chalao:
#
#    bash connect-laptop.sh --nexus ourproxy.sryze.cc:9090 --token <AUTH_TOKEN>
#
#  Ya sirf:
#    bash connect-laptop.sh
#  (NEXUS_ADDR aur NEXUS_AUTH_TOKEN env vars se)
# ──────────────────────────────────────────────────────────────
set -euo pipefail

NEXUS_ADDR="${1:-${NEXUS_ADDR:-ourproxy.sryze.cc:9090}}"
AUTH_TOKEN="${2:-${NEXUS_AUTH_TOKEN:-test-tok}}"
NODE_ID="laptop-$(hostname 2>/dev/null || echo 'unknown')"

echo "═══════════════════════════════════════════════════"
echo "  💻 Laptop → Fabric Cell (VPS as Primary)"
echo "═══════════════════════════════════════════════════"
echo ""
echo "  Nexus:      $NEXUS_ADDR"
echo "  Node ID:    $NODE_ID"
echo "  Auth Token: ${AUTH_TOKEN:0:16}..."
echo ""

# Detect OS
OS="linux"
case "$(uname -s)" in
    Darwin) OS="darwin" ;;
    MINGW*|MSYS*) OS="windows" ;;
esac

ARCH="amd64"
case "$(uname -m)" in
    arm64|aarch64) ARCH="arm64" ;;
esac

SENTRY_BIN="sentry-agent-${OS}-${ARCH}"
SENTRY_PATH="./bin/$SENTRY_BIN"

# Check if npm package installed
if command -v fabric-cell &>/dev/null; then
    echo "  Using npm package: $(which fabric-cell)"
    echo ""
    echo "  Connect command:"
    echo "    export NEXUS_ADDR=$NEXUS_ADDR"
    echo "    export NEXUS_AUTH_TOKEN=$AUTH_TOKEN"
    echo "    export SENTRY_NODE_ID=$NODE_ID"
    echo "    fabric-cell"
    echo ""
    exit 0
fi

# Check if local sentry binary exists
if [[ -f "$SENTRY_PATH" ]]; then
    echo "  Using local binary at $SENTRY_PATH"
else
    echo "  Downloading sentry from CDN..."
    mkdir -p bin
    curl -sfL "https://ourproxy.sryze.cc/install/sentry-bin/$SENTRY_BIN" \
        -o "$SENTRY_PATH" --progress-bar
    chmod +x "$SENTRY_PATH"
    echo "  Downloaded: $(stat -f%z "$SENTRY_PATH" 2>/dev/null || stat -c%s "$SENTRY_PATH" 2>/dev/null) bytes"
fi

echo ""
echo "  Starting sentry agent..."
echo "  (WebSocket connection to $NEXUS_ADDR)"
echo ""

export NEXUS_ADDR="$NEXUS_ADDR"
export NEXUS_AUTH_TOKEN="$AUTH_TOKEN"
export SENTRY_NODE_ID="$NODE_ID"
export SENTRY_GROUP="laptop"
export SENTRY_DISABLE_STORAGE=true
export SENTRY_DISABLE_PROXY=true

exec "$SENTRY_PATH"
