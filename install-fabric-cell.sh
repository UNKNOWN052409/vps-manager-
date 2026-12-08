#!/usr/bin/env sh
set -e
# Fabric Cell — single-file binary installer.
# Downloads a checksum-pinned sentry agent binary and connects to Core.
# Set FABRIC_SHA256 to the trusted SHA-256 for this platform's binary.
#
# Usage:
#   FABRIC_SHA256=<trusted-sha256> sh install-fabric-cell.sh connect <core-host:443> <token> [node-id]
#
# Or to install only (no connect):
#   FABRIC_SHA256=<trusted-sha256> sh install-fabric-cell.sh install

set -u

REPO="UNKNOWN052409/vps-manager-"
BRANCH="${FABRIC_BRANCH:-master}"
INSTALL_DIR="${FABRIC_INSTALL_DIR:-/usr/local/bin}"
DOWNLOAD_FILE=""

fail() {
  printf '%s\n' "$1" >&2
  exit 1
}

cleanup() {
  if [ -n "$DOWNLOAD_FILE" ]; then
    rm -f "$DOWNLOAD_FILE" || :
  fi
}

prepare_checksum() {
  EXPECTED_SHA256="${FABRIC_SHA256:-}"
  case "$EXPECTED_SHA256" in
    ''|*[!0-9a-fA-F]*) fail "FABRIC_SHA256 must be a trusted 64-character SHA-256 for this platform's binary" ;;
  esac
  [ "${#EXPECTED_SHA256}" -eq 64 ] || fail "FABRIC_SHA256 must contain exactly 64 hexadecimal characters"
  EXPECTED_SHA256="$(printf '%s' "$EXPECTED_SHA256" | tr '[:upper:]' '[:lower:]')"

  if command -v sha256sum >/dev/null 2>&1; then
    HASH_TOOL="sha256sum"
  elif command -v shasum >/dev/null 2>&1; then
    HASH_TOOL="shasum"
  elif command -v openssl >/dev/null 2>&1; then
    HASH_TOOL="openssl"
  else
    fail "Need sha256sum, shasum or openssl to verify Fabric Cell"
  fi
}

verify_binary() {
  [ -f "$1" ] && [ -s "$1" ] || return 1
  case "$HASH_TOOL" in
    sha256sum)
      ACTUAL_SHA256="$(sha256sum "$1")" || return 1
      ACTUAL_SHA256="${ACTUAL_SHA256%% *}"
      ;;
    shasum)
      ACTUAL_SHA256="$(shasum -a 256 "$1")" || return 1
      ACTUAL_SHA256="${ACTUAL_SHA256%% *}"
      ;;
    openssl)
      ACTUAL_SHA256="$(openssl dgst -sha256 "$1")" || return 1
      ACTUAL_SHA256="${ACTUAL_SHA256##* }"
      ;;
  esac
  [ "$ACTUAL_SHA256" = "$EXPECTED_SHA256" ]
}

download_binary() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --proto '=https' --proto-redir '=https' \
      --connect-timeout 15 --max-time 180 "$1" -o "$DOWNLOAD_FILE"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --https-only --timeout=30 --tries=2 "$1" -O "$DOWNLOAD_FILE"
  else
    printf '%s\n' "Need curl or wget" >&2
    return 1
  fi
}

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

install_binary() {
  prepare_checksum
  if { [ -e "${INSTALL_DIR}/fabric-cell" ] || [ -L "${INSTALL_DIR}/fabric-cell" ]; } && [ "${FABRIC_FORCE_INSTALL:-0}" != "1" ]; then
    verify_binary "${INSTALL_DIR}/fabric-cell" || fail "Existing fabric-cell failed checksum verification; preserved. Use FABRIC_FORCE_INSTALL=1 with a trusted FABRIC_SHA256 to replace it"
    [ -x "${INSTALL_DIR}/fabric-cell" ] || fail "Existing fabric-cell is not executable; preserved. Use FABRIC_FORCE_INSTALL=1 to reinstall"
    printf 'Verified existing fabric-cell at %s/fabric-cell\n' "$INSTALL_DIR"
    return 0
  fi

  [ ! -d "${INSTALL_DIR}/fabric-cell" ] || fail "Install target is a directory; preserved"
  BINARY="$(detect_binary)"
  URL="https://raw.githubusercontent.com/${REPO}/${BRANCH}/packages/fabric-cell/bin/${BINARY}"
  echo "Downloading Fabric Cell sentry agent..."
  mkdir -p "$INSTALL_DIR" || return $?
  DOWNLOAD_FILE="$(mktemp "${INSTALL_DIR}/.fabric-cell.XXXXXX")" || return $?
  trap cleanup 0
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM

  if ! download_binary "$URL"; then
    echo "Download failed. Trying GitHub release fallback..." >&2
    download_binary "https://github.com/${REPO}/releases/download/v3.0.0/${BINARY}" || return $?
  fi

  # Both sources must match the same operator-trusted digest. Never execute a
  # response or replace an installed binary until verification has succeeded.
  verify_binary "$DOWNLOAD_FILE" || fail "Downloaded fabric-cell failed checksum verification; existing installation preserved"
  chmod 755 "$DOWNLOAD_FILE" || return $?
  [ ! -d "${INSTALL_DIR}/fabric-cell" ] || fail "Install target is a directory; preserved"
  mv -f "$DOWNLOAD_FILE" "${INSTALL_DIR}/fabric-cell" || return $?
  DOWNLOAD_FILE=""
  printf 'Installed verified fabric-cell to %s/fabric-cell\n' "$INSTALL_DIR"
}

CMD="${1:-help}"
case "$CMD" in
  install)
    install_binary
    ;;
  connect)
    CORE="${2:-${FABRIC_CORE:-}}"
    TOKEN="${3:-${FABRIC_TOKEN:-}}"
    [ -n "$CORE" ] || { echo "Usage: install-fabric-cell.sh connect <core-host:443> <token> [node-id]"; exit 1; }
    [ -n "$TOKEN" ] || { echo "Token required"; exit 1; }
    NODE="${4:-${FABRIC_NODE_ID:-cell-$(hostname 2>/dev/null || echo node)-$(date +%s)}}"
    install_binary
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
    echo "    FABRIC_SHA256=<trusted-sha256> sh install-fabric-cell.sh connect <core:443> <token> [node-id]"
    echo ""
    echo "  Install only:"
    echo "    FABRIC_SHA256=<trusted-sha256> sh install-fabric-cell.sh install"
    echo ""
    echo "  Reconnect through this installer with the same trusted checksum."
    echo ""
    echo "Env:"
    echo "  FABRIC_SHA256=<64 hex characters>    Required trusted digest for this platform"
    echo "  FABRIC_BRANCH=master                Primary download ref (digest still required)"
    echo "  FABRIC_INSTALL_DIR=/usr/local/bin    Install location"
    echo "  FABRIC_FORCE_INSTALL=1               Force reinstall"
    echo "  FABRIC_NODE_ID=my-cell               Node identifier"
    ;;
esac
