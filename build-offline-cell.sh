#!/bin/bash
set -euo pipefail
# ──────────────────────────────────────────────────────────────
#  build-offline-cell.sh — Build ARM64 binaries for offline
#  Termux deployment (0% internet scenario).
#
#  Produces:  fabric-offline-cell.tgz  (core + sentry + cli)
#             SHA256SUMS.txt
#
#  Usage:
#    ./build-offline-cell.sh [--release]
#
#  Copy the produced .tgz to Termux via:
#    scp fabric-offline-cell.tgz u0_a123@192.168.x.x:/data/data/com.termux/files/home/
#    # Or copy via USB/adb
#
# ──────────────────────────────────────────────────────────────
set -euo pipefail
PROJECT_DIR="$(cd "$(dirname "$0")" && pwd)"
cd "$PROJECT_DIR"

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo 'dev')}"
OUTDIR="${PROJECT_DIR}/dist/offline-cell"
BINDIR="${OUTDIR}/bin"
TARBALL="${OUTDIR}/fabric-offline-cell-${VERSION}.tgz"

echo "════════════════════════════════════════════════════════"
echo "  Build Offline Cell Bundle v${VERSION}"
echo "════════════════════════════════════════════════════════"
echo ""

mkdir -p "${BINDIR}"

# Detect local architecture for build machine
LOCAL_OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
LOCAL_ARCH="$(uname -m)"

# Target: Linux ARM64 (Termux / Raspberry Pi 64-bit)
TARGET_OS="linux"
TARGET_ARCH="arm64"

echo "  Target:       ${TARGET_OS}/${TARGET_ARCH}"
echo "  Bundle:       ${TARBALL}"
echo ""

build_binary() {
    local pkg="$1"
    local output="$2"
    local dir="$3"
    echo "  Building ${output}..."
    cd "${PROJECT_DIR}/${dir}" && GOOS="${TARGET_OS}" GOARCH="${TARGET_ARCH}" CGO_ENABLED=0 \
        go build -ldflags="-s -w -X main.version=${VERSION}" \
        -o "${BINDIR}/${output}" "${pkg}" 2>&1
}

build_binary "./cmd/server/" "nexus-server" "nexus"
build_binary "./cmd/fabric/" "fabric" "nexus"

cd "${PROJECT_DIR}/sentry" && GOOS="${TARGET_OS}" GOARCH="${TARGET_ARCH}" CGO_ENABLED=0 \
    go build -ldflags="-s -w -X main.version=${VERSION}" \
    -o "${BINDIR}/sentry-agent" "./cmd/agent/" 2>&1

# Also build a native (local-arch) fabric CLI for convenience
echo ""
echo "  Building native CLI for host..."
cd "${PROJECT_DIR}/nexus" && go build -ldflags="-s -w -X main.version=${VERSION}" \
    -o "${BINDIR}/fabric-native" "./cmd/fabric/" 2>&1

# Verify binaries
echo ""
echo "  Verifying binaries:"
for f in "${BINDIR}"/*; do
    if [ -f "${f}" ]; then
        size=$(du -h "${f}" 2>/dev/null | cut -f1 || stat --format=%s "${f}" 2>/dev/null || ls -lh "${f}" | awk '{print $5}')
        echo "    ✅ $(basename "${f}")  ($size)"
    fi
done

# Create checksums (cross-platform: use Go to compute if sha256sum not available)
echo ""
cd "${OUTDIR}"
rm -f SHA256SUMS.txt
if command -v sha256sum &>/dev/null; then
    sha256sum bin/* > SHA256SUMS.txt
elif command -v shasum &>/dev/null; then
    shasum -a 256 bin/* > SHA256SUMS.txt
else
    # Fallback: use Go to generate checksums
    for f in bin/*; do
        sum=$(cd "${OUTDIR}" && go run -mod=mod "${PROJECT_DIR}/nexus/cmd/fabric/checksum.go" "${f}" 2>/dev/null || echo "0000")
        echo "${sum}  ${f}" >> SHA256SUMS.txt
    done
    echo "  (checksums via Go fallback)"
fi
if [ -f SHA256SUMS.txt ]; then
    echo "  Checksums written:"
    cat SHA256SUMS.txt
fi
cd "${PROJECT_DIR}"

# Create README for offline install
cat > "${OUTDIR}/INSTALL.txt" << 'INSTEOF'
═══ Fabric Offline Cell Install for Termux ═══

Step 1: Copy this directory to your Android device:
   adb push dist/offline-cell /sdcard/fabric/
   # or:
   scp -r dist/offline-cell u0_a123@192.168.1.x:~/fabric/

Step 2: On Termux, make binaries executable:
   chmod +x ~/fabric/bin/*
   cp ~/fabric/bin/sentry-agent ~/fabric/bin/nexus-server ~/fabric/bin/fabric $PREFIX/bin/

Step 3: Connect to Core:
   export NEXUS_AUTH_TOKEN="<your-core-token>"
   export NEXUS_ADDR="<pc-lan-ip>:9090"
   sentry-agent

Step 4: Verify:
   fabric cell list
   fabric exec --node phone-$(hostname) "uname -a"
INSTEOF

# Package
echo ""
echo "  Creating tarball: ${TARBALL}"
tar -czf "${TARBALL}" -C "${OUTDIR}" bin SHA256SUMS.txt INSTALL.txt
echo ""
echo "════════════════════════════════════════════════════════"
echo "  ✅ Done: ${TARBALL}"
echo "     Size: $(ls -lh "${TARBALL}" | awk '{print $5}' 2>/dev/null || echo 'unknown')"
echo "════════════════════════════════════════════════════════"
