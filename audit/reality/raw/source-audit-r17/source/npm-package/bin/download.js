#!/usr/bin/env node
// Post-install: verify binary exists, log info
const fs = require('fs');
const path = require('path');
const os = require('os');
const { execSync } = require('child_process');

const BIN_DIR = path.join(__dirname, '..');
const platform = process.platform;
const arch = os.arch();

// Maps platform to the binaries actually shipped in bin/. These are the
// fabric-server (nexus core) and fabric-sentry (agent) builds; the CLI
// wrapper itself is bin/fabric.js which talks HTTP/WS to a running core.
const BINARY_MAP = {
  'win32-x64': ['fabric-client-win32-x64.exe'],
  'linux-x64': ['fabric-server-linux-amd64', 'fabric-sentry-linux-amd64', 'fabric-client-linux-amd64'],
  'linux-arm64': ['fabric-server-linux-arm64', 'fabric-sentry-linux-arm64', 'fabric-client-linux-arm64'],
  'darwin-x64': ['fabric-server-darwin-amd64', 'fabric-sentry-darwin-amd64', 'fabric-client-darwin-amd64'],
  'darwin-arm64': ['fabric-server-darwin-arm64', 'fabric-sentry-darwin-arm64', 'fabric-client-darwin-arm64'],
};

const key = `${platform}-${arch}`;
const expectedBinaries = BINARY_MAP[key] || [];

console.log(`[fabric] Platform: ${platform} ${arch}`);

if (expectedBinaries.length === 0) {
  console.log(`[fabric] No prebuilt binaries for ${key} — use 'go install' from source`);
} else {
  for (const expectedBinary of expectedBinaries) {
    const binPath = path.join(BIN_DIR, expectedBinary);
    if (fs.existsSync(binPath)) {
      console.log(`[fabric] Binary found: ${expectedBinary}`);
      if (platform !== 'win32') {
        try {
          fs.chmodSync(binPath, '755');
        } catch (e) {}
      }
    } else {
      console.log(`[fabric] Binary missing: ${expectedBinary} (expected at ${binPath})`);
      console.log(`[fabric] Build it: go build ./cmd/server from the vps-manager repo`);
    }
  }
}

// Create convenience copies for the platforms that ship executables.
const binLinks = []; // naming is consistent already (fabric-server-*, fabric-sentry-*)

if (platform === 'win32') {
  for (const [src, dest] of binLinks) {
    const srcPath = path.join(BIN_DIR, src);
    const destPath = path.join(BIN_DIR, dest);
    if (fs.existsSync(srcPath) && !fs.existsSync(destPath)) {
      try {
        fs.copyFileSync(srcPath, destPath);
      } catch (e) {}
    }
  }
}

console.log(`[fabric] Install complete. Run "fabric --help" to get started.`);
