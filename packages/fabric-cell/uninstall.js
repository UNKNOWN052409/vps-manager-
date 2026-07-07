#!/usr/bin/env node
/**
 * Preuninstall script — removes the downloaded binary.
 */
const fs = require('fs');
const path = require('path');

const BINARY_DIR = path.join(__dirname, 'bin');

function getBinaryName() {
  const osMap = { win32: 'windows', linux: 'linux', darwin: 'darwin' };
  const archMap = { x64: 'amd64', arm64: 'arm64' };
  const os = osMap[process.platform] || 'linux';
  const cpu = archMap[process.arch] || 'amd64';
  const ext = process.platform === 'win32' ? '.exe' : '';
  return `fabric-sentry-${os}-${cpu}${ext}`;
}

const binPath = path.join(BINARY_DIR, getBinaryName());
if (fs.existsSync(binPath)) {
  fs.unlinkSync(binPath);
  console.error(`[fabric-cell] Removed ${binPath}`);
}
