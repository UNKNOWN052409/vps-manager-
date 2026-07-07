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
  const urls = [
    `https://github.com/UNKNOWN052409/vps-manager-/releases/download/v${PACKAGE_VERSION}/${name}`,
    `https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin/${name}`,
  ];

  for (const url of urls) {
    console.error(`[fabric-cell] Trying ${url}...`);
    try {
      execSync(`curl -fsSL "${url}" -o "${binPath}"`, { stdio: 'pipe' });
      fs.chmodSync(binPath, 0o755);
      console.error(`[fabric-cell] Downloaded ${name}`);
      return binPath;
    } catch (e) {
      console.error(`[fabric-cell] Failed`);
    }
  }

  console.error(`[fabric-cell] Download failed from all sources.`);
  console.error(`[fabric-cell] Use the install script instead:`);
  console.error(`  curl -fsSL https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/install-fabric-cell.sh | sh -s install`);
  process.exit(1);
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
