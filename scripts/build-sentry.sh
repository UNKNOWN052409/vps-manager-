#!/usr/bin/env bash
set -euo pipefail
# Build the Fabric Cell sentry agent for all target platforms.
# Usage: bash scripts/build-sentry.sh [version]
# Output: packages/fabric-cell/bin/sentry-agent-{os}-{arch}[.exe]

set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${1:-3.0.0}"
OUTDIR="packages/fabric-cell/bin"
mkdir -p "$OUTDIR"

echo "=== Building Fabric Sentry v${VERSION} ==="

build() {
  local os="$1" arch="$2"
  local ext=""
  [ "$os" = "windows" ] && ext=".exe"
  local name="sentry-agent-${os}-${arch}${ext}"
  echo "  -> ${name}"

  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -C sentry \
    -ldflags="-s -w -X main.Version=${VERSION}" \
    -o "../${OUTDIR}/${name}" \
    ./cmd/agent/
}

build linux amd64
build linux arm64
build windows amd64
build darwin amd64
build darwin arm64

echo ""
echo "=== Build complete ==="
ls -lh "$OUTDIR"
