#!/usr/bin/env bash
# Fabric by Fancide compatibility connector.
# Legacy entrypoint kept for old one-liners; all production logic lives in omegavps.sh.
set -euo pipefail

GITHUB_RAW="https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd || echo "")"

if [ -n "$SCRIPT_DIR" ] && [ -s "$SCRIPT_DIR/omegavps.sh" ]; then
  exec bash "$SCRIPT_DIR/omegavps.sh" "$@"
fi

if ! command -v curl >/dev/null 2>&1; then
  echo "curl is required to install Fabric" >&2
  exit 1
fi

tmp="$(mktemp 2>/dev/null || echo /tmp/fabric-install.$$)"
trap 'rm -f "$tmp"' EXIT
curl -fsSL -o "$tmp" "${GITHUB_RAW}/omegavps.sh"
chmod +x "$tmp" 2>/dev/null || true
exec bash "$tmp" "$@"
