#!/usr/bin/env node
// Post-install: verify binary exists, log info
const fs = require('fs');
const path = require('path');
const os = require('os');
const { execSync } = require('child_process');

const BIN_DIR = path.join(__dirname, '..');
const platform = process.platform;
const arch = os.arch();

const BINARY_MAP = {
  'win32-x64': 'nexus-fabric.exe',
  'win32-arm64': 'nexus-fabric-arm64.exe',
  'linux-x64': 'nexus-fabric-linux-amd64',
  'linux-arm64': 'nexus-fabric-linux-arm64',
  'darwin-x64': 'nexus-fabric-darwin-amd64',
  'darwin-arm64': 'nexus-fabric-darwin-arm64',
};

const key = `${platform}-${arch}`;
const expectedBinary = BINARY_MAP[key];

console.log(`[fabric] Platform: ${platform} ${arch}`);

if (expectedBinary) {
  const binPath = path.join(BIN_DIR, expectedBinary);
  if (fs.existsSync(binPath)) {
    console.log(`[fabric] Binary found: ${expectedBinary}`);
    // Make executable on Unix
    if (platform !== 'win32') {
      try {
        fs.chmodSync(binPath, '755');
      } catch (e) {}
    }
  } else {
    console.log(`[fabric] Binary not found: ${expectedBinary}`);
    console.log(`[fabric] Binary loc: ${binPath}`);
    console.log(`[fabric] Falling back to compiled-from-source mode`);
  }
} else {
  console.log(`[fabric] Unsupported platform: ${platform} ${arch}`);
}

// Create symlinks for easier access
const binLinks = [
  ['nexus-fabric.exe', 'fabric.exe'],
  ['nexus-server.exe', 'fabric-server.exe'],
  ['sentry-agent.exe', 'fabric-agent.exe'],
];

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
