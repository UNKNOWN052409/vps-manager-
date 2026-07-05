#!/usr/bin/env bash
# Build Watchdog for Linux (0.1 core VPS compatible)
set -e
cd "$(dirname "$0")/sentry"

echo "Building watchdog for Linux amd64..."
GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o "../watchdog-linux" ./cmd/watchdog/
command -v strip &>/dev/null && strip "../watchdog-linux" 2>/dev/null || true
echo "✅ Built: $(ls -lh ../watchdog-linux | awk '{print $5}')"

echo "Building for Linux arm64..."
GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o "../watchdog-linux-arm64" ./cmd/watchdog/
echo "✅ Built: $(ls -lh ../watchdog-linux-arm64 | awk '{print $5}')"

echo ""
echo "Done! Binary sizes:"
ls -lh ../watchdog-linux* 2>/dev/null
