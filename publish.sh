#!/bin/bash
# publish.sh — Publish @omega-vps/fabric to npm
# Run this after logging in: npm login
set -e

cd "$(dirname "$0")"

# 1. Build Go binaries
echo "=== Building Go binaries ==="
cd ../nexus
go build -o ../npm-package/nexus-fabric.exe ./cmd/fabric/
go build -o ../npm-package/nexus-server.exe ./cmd/server/
cd ../sentry
go build -o ../npm-package/sentry-agent.exe ./cmd/agent/
cd ..

# 2. Verify binaries
echo "=== Verifying binaries ==="
ls -lh npm-package/nexus-fabric.exe npm-package/nexus-server.exe npm-package/sentry-agent.exe

# 3. Test package
echo "=== Testing ==="
cd npm-package
node bin/fabric.js --help

# 4. Publish
echo "=== Publishing to npm ==="
npm publish --access public

echo "=== Done! ==="
echo "Users can now run: npm install -g @omega-vps/fabric"
