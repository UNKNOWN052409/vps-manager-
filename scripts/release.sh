#!/usr/bin/env bash
set -euo pipefail
# shellcheck disable=SC2015,SC2012
# SC2015: A && B || C pattern used intentionally
# SC2012: ls | awk for file sizes in display output
# ── Fabric Release Builder ──
# Builds all binaries, generates SHA256 checksums, and optionally signs them.
#
# Usage:
#   ./scripts/release.sh              # Build + checksum all binaries
#   ./scripts/release.sh --sign       # Build + checksum + GPG sign
#   ./scripts/release.sh --publish    # Full release (build + sign + tag)
#
# Output in ./dist/:
#   fabric-linux-amd64          fabric-linux-amd64.sha256
#   fabric-linux-arm64          fabric-linux-arm64.sha256
#   fabric-darwin-amd64         fabric-darwin-amd64.sha256
#   fabric-darwin-arm64         fabric-darwin-arm64.sha256
#   fabric-windows-amd64.exe    fabric-windows-amd64.exe.sha256
#   nexus-server-linux-amd64    nexus-server-linux-amd64.sha256
#   nexus-server-windows-amd64.exe
#   sentry-agent-linux-amd64    sentry-agent-linux-amd64.sha256
#   sha256sums.txt              (all checksums in one file)
#   SHA256SUMS.txt              (signed checksum file if --sign)

set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=""
if command -v git &>/dev/null; then
  VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo "dev")
fi
BUILD_TIME=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS="-s -w -X main.Version=${VERSION} -X main.BuildTime=${BUILD_TIME}"

DIST="dist"
rm -rf "$DIST"
mkdir -p "$DIST"

echo "═══════════════════════════════════════════════"
echo "  Fabric Release Builder v${VERSION}"
echo "═══════════════════════════════════════════════"

# ── Build matrix ──
build() {
  local os=$1 arch=$2 suffix=$3 dir=$4 output=$5
  local module="." pkg="./${dir}"
  if [[ "$dir" == nexus/* ]]; then
    module="nexus"
    pkg="./${dir#nexus/}"
  elif [[ "$dir" == sentry/* ]]; then
    module="sentry"
    pkg="./${dir#sentry/}"
  elif [[ "$dir" == client/* ]]; then
    module="client"
    pkg="./${dir#client/}"
  fi
  echo "→ Building ${output} (${os}/${arch})..."
  (cd "$module" && GOOS=$os GOARCH=$arch go build -ldflags="${LDFLAGS}" -o "../${DIST}/${output}${suffix}" "$pkg")
  echo "  ✅ $(ls -lh "${DIST}/${output}${suffix}" | awk '{print $5}')"
}

# ── Binaries to build ──
# format: os arch suffix source-dir output-name

build "linux"   "amd64" ""      "nexus/cmd/fabric"   "fabric-linux-amd64"
build "linux"   "arm64" ""      "nexus/cmd/fabric"   "fabric-linux-arm64"
build "darwin"  "amd64" ""      "nexus/cmd/fabric"   "fabric-darwin-amd64"
build "darwin"  "arm64" ""      "nexus/cmd/fabric"   "fabric-darwin-arm64"
build "windows" "amd64" ".exe"  "nexus/cmd/fabric"   "fabric-windows-amd64"

build "linux"   "amd64" ""      "nexus/cmd/server"   "nexus-server-linux-amd64"
build "windows" "amd64" ".exe"  "nexus/cmd/server"   "nexus-server-windows-amd64"

build "linux"   "amd64" ""      "sentry/cmd/agent"   "sentry-agent-linux-amd64"
build "linux"   "arm64" ""      "sentry/cmd/agent"   "sentry-agent-linux-arm64"

echo ""
echo "═══════════════════════════════════════════════"
echo "  Generating checksums..."
echo "═══════════════════════════════════════════════"

# Generate individual .sha256 files + combined checksums.txt
cd "$DIST"
: > sha256sums.txt
for f in *; do
  [ -f "$f" ] || continue
  case "$f" in
    *.sha256|sha256sums.txt|SHA256SUMS.txt|*.asc) continue ;;
  esac
  sha256sum "$f" > "${f}.sha256"
  sha256sum "$f" >> sha256sums.txt
  echo "  📝 ${f}.sha256"
done

echo ""
echo "═══════════════════════════════════════════════"
echo "  Build Summary"
echo "═══════════════════════════════════════════════"
ls -lh ./*.sha256 2>/dev/null

# ── Optional GPG signing ──
if [ "${1:-}" = "--sign" ] || [ "${1:-}" = "--publish" ]; then
  echo ""
  echo "═══════════════════════════════════════════════"
  echo "  GPG Signing..."
  echo "═══════════════════════════════════════════════"

  if [ -z "${GPG_KEY_ID:-}" ]; then
    echo "⚠️  GPG_KEY_ID not set. Skipping signing."
  else
    # Sign the combined checksums file
    gpg --detach-sign --armor --default-key "${GPG_KEY_ID}" sha256sums.txt
    gpg --verify sha256sums.txt.asc sha256sums.txt 2>/dev/null && echo "  ✅ Signature verified" || echo "  ⚠️  Verification failed"
    cp sha256sums.txt SHA256SUMS.txt
    echo "  ✅ Signed: SHA256SUMS.txt.asc"
  fi
fi

# ── Optional Git tag ──
if [ "${1:-}" = "--publish" ]; then
  echo ""
  echo "═══════════════════════════════════════════════"
  echo "  Publishing..."
  echo "═══════════════════════════════════════════════"
  if [ -n "$VERSION" ] && [ "$VERSION" != "dev" ]; then
    git tag "v${VERSION}" 2>/dev/null || true
    git push origin "v${VERSION}" 2>/dev/null || echo "  ⚠️  Tag push failed (might already exist)"
  fi
  echo "  ✅ Published v${VERSION}"
fi

cd ..
echo ""
echo "═══════════════════════════════════════════════"
echo "  ✅ Release ${VERSION} ready in ./${DIST}/"
echo "═══════════════════════════════════════════════"
