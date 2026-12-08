#!/usr/bin/env bash
set -euo pipefail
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
#   SHA256SUMS.txt              (canonical checksum manifest)
#   sha256sums.txt              (compatibility copy of SHA256SUMS.txt)
#   SHA256SUMS.txt.asc          (verified detached signature if --sign/--publish)

cd "$(dirname "$0")/.."

fail() {
  printf 'ERROR: %s\n' "$*" >&2
  exit 1
}

require_artifact() {
  [[ -f "$1" && ! -L "$1" && -s "$1" ]] || fail "Missing, empty or non-regular artifact: $1"
}

MODE=${1:-}
[[ $# -le 1 ]] || fail "Usage: $0 [--sign|--publish]"
case "$MODE" in
  ""|--sign|--publish) ;;
  *) fail "Unknown release mode: $MODE" ;;
esac

if [[ "$MODE" == --sign || "$MODE" == --publish ]]; then
  [[ -n "${GPG_KEY_ID:-}" ]] || fail "GPG_KEY_ID is required for $MODE"
  command -v gpg >/dev/null 2>&1 || fail "gpg is required for $MODE"
fi

VERSION="dev"
if command -v git &>/dev/null; then
  VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo "dev")
fi

if [[ "$MODE" == --publish ]]; then
  command -v git >/dev/null 2>&1 || fail "git is required for --publish"
  [[ "$VERSION" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]] || fail "Not a release version: $VERSION"
  case "$VERSION" in
    *-dirty|*-[0-9]*-g[0-9a-f]*) fail "Cannot publish a dirty or untagged revision: $VERSION" ;;
  esac
  TAG="v${VERSION#v}"
  TAG_REF="refs/tags/${TAG}"
  RELEASE_COMMIT=$(git rev-parse --verify 'HEAD^{commit}') || fail "Cannot resolve release commit"
fi

BUILD_TIME=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS="-s -w -X main.Version=${VERSION} -X main.BuildTime=${BUILD_TIME}"

DIST="dist"
rm -rf "$DIST"
mkdir -p "$DIST"

echo "═══════════════════════════════════════════════"
echo "  Fabric Release Builder ${VERSION}"
echo "═══════════════════════════════════════════════"

# ── Build matrix ──
ARTIFACTS=()
build() {
  local os=$1 arch=$2 suffix=$3 dir=$4 output=$5
  local artifact="${output}${suffix}"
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
  if ! (cd "$module" && GOOS=$os GOARCH=$arch go build -ldflags="${LDFLAGS}" -o "../${DIST}/${artifact}" "$pkg"); then
    fail "Build failed: ${artifact}"
  fi
  require_artifact "${DIST}/${artifact}"
  ARTIFACTS+=("$artifact")
  echo "  ✅ ${artifact}"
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

# Generate checksums only for the expected, validated build outputs.
cd "$DIST"
CHECKSUMS="SHA256SUMS.txt"
: > "$CHECKSUMS"
for f in "${ARTIFACTS[@]}"; do
  require_artifact "$f"
  sha256sum "$f" > "${f}.sha256"
  require_artifact "${f}.sha256"
  sha256sum --check --strict "${f}.sha256" || fail "Checksum validation failed: $f"
  cat "${f}.sha256" >> "$CHECKSUMS"
  echo "  📝 ${f}.sha256"
done
require_artifact "$CHECKSUMS"
sha256sum --check --strict "$CHECKSUMS" || fail "Combined checksum validation failed"
cp "$CHECKSUMS" sha256sums.txt
require_artifact sha256sums.txt
cmp "$CHECKSUMS" sha256sums.txt || fail "Checksum compatibility copy differs"

echo ""
echo "═══════════════════════════════════════════════"
echo "  Build Summary"
echo "═══════════════════════════════════════════════"
ls -lh ./*.sha256 2>/dev/null

# ── Optional GPG signing ──
if [[ "$MODE" == --sign || "$MODE" == --publish ]]; then
  echo ""
  echo "═══════════════════════════════════════════════"
  echo "  GPG Signing..."
  echo "═══════════════════════════════════════════════"

  gpg --batch --yes --detach-sign --armor --default-key "${GPG_KEY_ID}" \
    --output "${CHECKSUMS}.asc" "$CHECKSUMS" || fail "Checksum signing failed"
  require_artifact "${CHECKSUMS}.asc"
  gpg --verify "${CHECKSUMS}.asc" "$CHECKSUMS" || fail "Signature verification failed"
  echo "  ✅ Signed and verified: ${CHECKSUMS}.asc"
fi

# ── Optional Git tag ──
if [[ "$MODE" == --publish ]]; then
  echo ""
  echo "═══════════════════════════════════════════════"
  echo "  Publishing..."
  echo "═══════════════════════════════════════════════"
  CURRENT_COMMIT=$(git rev-parse --verify 'HEAD^{commit}') || fail "Cannot resolve current commit"
  [[ "$CURRENT_COMMIT" == "$RELEASE_COMMIT" ]] || fail "Release commit changed during the build"
  if git show-ref --verify --quiet "$TAG_REF"; then
    TAG_COMMIT=$(git rev-parse --verify "${TAG_REF}^{commit}") || fail "Cannot resolve existing tag: $TAG"
    [[ "$TAG_COMMIT" == "$RELEASE_COMMIT" ]] || fail "Existing tag points to a different commit: $TAG"
  else
    tag_status=$?
    [[ "$tag_status" -eq 1 ]] || fail "Cannot inspect local tag: $TAG"
    git tag "$TAG" "$RELEASE_COMMIT" || fail "Tag creation failed: $TAG"
  fi
  TAG_OBJECT=$(git rev-parse --verify "$TAG_REF") || fail "Cannot resolve tag object: $TAG"
  git push origin "${TAG_REF}:${TAG_REF}" || fail "Tag push failed: $TAG"
  REMOTE_TAG=$(git ls-remote --exit-code --refs origin "$TAG_REF") || fail "Cannot verify remote tag: $TAG"
  [[ "$REMOTE_TAG" == "$TAG_OBJECT"$'\t'"$TAG_REF" ]] || fail "Remote tag does not match the release tag: $TAG"
  echo "  ✅ Published ${TAG} (remote tag verified)"
fi

cd ..
echo ""
echo "═══════════════════════════════════════════════"
echo "  ✅ Release ${VERSION} ready in ./${DIST}/"
echo "═══════════════════════════════════════════════"
