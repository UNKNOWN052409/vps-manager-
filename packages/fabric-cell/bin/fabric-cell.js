#!/usr/bin/env node
/**
 * Fabric Cell — binary runner.
 * Invoked when `npx @fancide/fabric-cell connect <core> <token>` is called.
 * Locates the prebuilt sentry binary and spawns it with the given args.
 */

const { spawn, execSync } = require('child_process');
const path = require('path');
const fs = require('fs');

const BINARY_DIR = path.join(__dirname, '..', 'bin');
const PACKAGE_VERSION = require('../package.json').version;

function getBinaryName() {
  const platform = process.platform;  // 'win32', 'linux', 'darwin'
  const arch = process.arch;          // 'x64', 'arm64'
  const osMap = { win32: 'windows', linux: 'linux', darwin: 'darwin' };
  const archMap = { x64: 'amd64', arm64: 'arm64' };
  const os = osMap[platform] || 'linux';
  const cpu = archMap[arch] || 'amd64';
  const ext = platform === 'win32' ? '.exe' : '';
  return `fabric-sentry-${os}-${cpu}${ext}`;
}

function getBinaryPath() {
  const name = getBinaryName();
  return path.join(BINARY_DIR, name);
}

function ensureBinary() {
  const binPath = getBinaryPath();
  if (fs.existsSync(binPath)) return binPath;

  // Binary not found — try to download
  const name = getBinaryName();
  const url = `https://github.com/UNKNOWN052409/vps-manager-/releases/download/v${PACKAGE_VERSION}/${name}`;
  console.error(`[fabric-cell] Binary not found at ${binPath}`);
  console.error(`[fabric-cell] Downloading from ${url}...`);

  try {
    execSync(`curl -fsSL "${url}" -o "${binPath}"`, { stdio: 'inherit' });
    fs.chmodSync(binPath, 0o755);
    console.error(`[fabric-cell] Downloaded ${name}`);
  } catch (e) {
    console.error(`[fabric-cell] Download failed. Build it yourself:`);
    console.error(`  cd sentry && go build -o "${binPath}" ./cmd/agent/`);
    process.exit(1);
  }
  return binPath;
}

function main() {
  const args = process.argv.slice(2);
  const binPath = ensureBinary();

  const child = spawn(binPath, args, {
    stdio: 'inherit',
    env: { ...process.env, FABRIC_SENTRY_BINARY: '1' },
  });

  child.on('exit', (code) => {
    process.exit(code || 0);
  });
}

if (require.main === module) {
  main();
}
