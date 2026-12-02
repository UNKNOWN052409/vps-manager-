#!/usr/bin/env sh
set -e
# Fabric Cell — single-file binary installer.
# Downloads just the sentry agent binary (no source code) and connects to Core.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/install-fabric-cell.sh | sh -s connect <core-host:443> <token> [node-id]
#
# Or to install only (no connect):
#   curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/install-fabric-cell.sh | sh -s install

set -u

REPO="UNKNOWN052409/vps-manager-"
BRANCH="${FABRIC_BRANCH:-master}"
INSTALL_DIR="${FABRIC_INSTALL_DIR:-/usr/local/bin}"

# Map platform to binary name
detect_binary() {
  OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
  ARCH="$(uname -m)"
  
  case "$OS" in
    linux)   BIN_OS="linux" ;;
    darwin)  BIN_OS="darwin" ;;
    mingw*|msys*|cygwin*) BIN_OS="windows"; EXT=".exe" ;;
    *)       echo "Unsupported OS: $OS"; exit 1 ;;
  esac
  
  case "$ARCH" in
    x86_64|amd64) BIN_ARCH="amd64" ;;
    aarch64|arm64) BIN_ARCH="arm64" ;;
    *)            echo "Unsupported arch: $ARCH"; exit 1 ;;
  esac
  
  echo "sentry-agent-${BIN_OS}-${BIN_ARCH}${EXT:-}"
}

BINARY="$(detect_binary)"
URL="https://raw.githubusercontent.com/${REPO}/${BRANCH}/packages/fabric-cell/bin/${BINARY}"

install_binary() {
  if [ -f "${INSTALL_DIR}/fabric-cell" ] && [ "${FABRIC_FORCE_INSTALL:-0}" != "1" ]; then
    echo "fabric-cell already installed at ${INSTALL_DIR}/fabric-cell"
    echo "Set FABRIC_FORCE_INSTALL=1 to reinstall"
    return 0
  fi
  
  echo "Downloading Fabric Cell sentry agent..."
  mkdir -p "$INSTALL_DIR" 2>/dev/null || true
  
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$URL" -o "${INSTALL_DIR}/fabric-cell" || {
      echo "Download failed. Trying GitHub release fallback..."
      curl -fsSL "https://github.com/${REPO}/releases/download/v3.0.0/${BINARY}" -o "${INSTALL_DIR}/fabric-cell"
    }
  elif command -v wget >/dev/null 2>&1; then
    wget -q "$URL" -O "${INSTALL_DIR}/fabric-cell" || {
      echo "Download failed. Trying GitHub release fallback..."
      wget -q "https://github.com/${REPO}/releases/download/v3.0.0/${BINARY}" -O "${INSTALL_DIR}/fabric-cell"
    }
  else
    echo "Need curl or wget"
    exit 1
  fi
  
  chmod +x "${INSTALL_DIR}/fabric-cell"
  echo "Installed to ${INSTALL_DIR}/fabric-cell ($(ls -lh "${INSTALL_DIR}/fabric-cell" | awk '{print $5}'))"
}

CMD="${1:-help}"
case "$CMD" in
  install)
    install_binary
    ;;
  connect)
    install_binary
    CORE="${2:-${FABRIC_CORE:-}}"
    TOKEN="${3:-${FABRIC_TOKEN:-}}"
    NODE="${4:-${FABRIC_NODE_ID:-cell-$(hostname 2>/dev/null || echo node)-$(date +%s)}}"
    [ -n "$CORE" ] || { echo "Usage: install-fabric-cell.sh connect <core-host:443> <token> [node-id]"; exit 1; }
    [ -n "$TOKEN" ] || { echo "Token required"; exit 1; }
    echo "Connecting as $NODE → $CORE ..."
    export NEXUS_AUTH_TOKEN="$TOKEN"
    export FABRIC_NODE_ID="$NODE"
    exec "${INSTALL_DIR}/fabric-cell" "$CORE" "$TOKEN" "$NODE"
    ;;
  *)
    echo "Fabric Cell — single binary, no source code"
    echo ""
    echo "Usage:"
    echo "  Install + Connect:"
    echo "    curl -fsSL https://raw.githubusercontent.com/${REPO}/${BRANCH}/install-fabric-cell.sh | sh -s connect <core:443> <token> [node-id]"
    echo ""
    echo "  Install only:"
    echo "    curl -fsSL https://raw.githubusercontent.com/${REPO}/${BRANCH}/install-fabric-cell.sh | sh -s install"
    echo ""
    echo "  After install, run:"
    echo "    fabric-cell connect <core:443> <token> [node-id]"
    echo ""
    echo "Env:"
    echo "  FABRIC_INSTALL_DIR=/usr/local/bin    Install location"
    echo "  FABRIC_FORCE_INSTALL=1               Force reinstall"
    echo "  FABRIC_NODE_ID=my-cell               Node identifier"
    ;;
esac
