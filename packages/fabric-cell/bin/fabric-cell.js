#!/usr/bin/env node
/**
 * Fabric Cell — binary runner.
 * Thin npm package: no bundled binaries. Downloads the sentry agent
 * from the Fabric Core server on first run.
 *
 * Usage: fabric-cell connect <core-host:port> <token> [node-id]
 */

const { spawn } = require('child_process');
const https = require('https');
const http = require('http');
const path = require('path');
const fs = require('fs');

const BIN_DIR = path.join(__dirname, '..', 'bin');
const CORE_DOWNLOAD_BASE = process.env.FABRIC_CELL_MIRROR || 'https://ourproxy.sryze.cc/install/fabric-cell';

function getBinaryName() {
  const platform = process.platform;
  const arch = process.arch;
  const osMap = { win32: 'windows', linux: 'linux', darwin: 'darwin' };
  const archMap = { x64: 'amd64', arm64: 'arm64' };
  const os = osMap[platform] || 'linux';
  const cpu = archMap[arch] || 'amd64';
  const ext = platform === 'win32' ? '.exe' : '';
  return `fabric-sentry-${os}-${cpu}${ext}`;
}

function getBinaryPath() {
  const name = getBinaryName();
  return path.join(BIN_DIR, name);
}

function download(url, dest) {
  return new Promise((resolve, reject) => {
    const file = fs.createWriteStream(dest);
    const proto = url.startsWith('https') ? https : http;
    proto.get(url, (res) => {
      if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
        file.close();
        fs.unlinkSync(dest);
        return download(res.headers.location, dest).then(resolve).catch(reject);
      }
      if (res.statusCode !== 200) {
        file.close();
        fs.unlinkSync(dest);
        return reject(new Error(`HTTP ${res.statusCode}`));
      }
      res.pipe(file);
      file.on('finish', () => {
        file.close();
        resolve();
      });
    }).on('error', (err) => {
      file.close();
      fs.unlinkSync(dest, () => {});
      reject(err);
    });
  });
}

async function ensureBinary() {
  const binPath = getBinaryPath();
  if (fs.existsSync(binPath)) {
    try {
      fs.accessSync(binPath, fs.constants.X_OK);
      return binPath;
    } catch (_) {
      fs.chmodSync(binPath, 0o755);
      return binPath;
    }
  }

  const name = getBinaryName();
  const url = `${CORE_DOWNLOAD_BASE}/${name}`;

  console.error(`[fabric-cell] Downloading ${name}...`);
  fs.mkdirSync(BIN_DIR, { recursive: true });

  try {
    await download(url, binPath);
  } catch (err) {
    console.error(`[fabric-cell] Download from ${url} failed: ${err.message}`);
    console.error(`[fabric-cell] Ensure the Fabric Core is reachable at ${CORE_DOWNLOAD_BASE}`);
    process.exit(1);
  }

  fs.chmodSync(binPath, 0o755);
  const size = fs.statSync(binPath).size;
  console.error(`[fabric-cell] Downloaded ${name} (${(size / 1024 / 1024).toFixed(1)} MB)`);
  return binPath;
}

async function main() {
  const args = process.argv.slice(2);
  const binPath = await ensureBinary();

  const child = spawn(binPath, args, {
    stdio: 'inherit',
    env: { ...process.env, FABRIC_SENTRY_BINARY: '1' },
  });

  child.on('exit', (code) => {
    process.exit(code || 0);
  });
  child.on('error', (err) => {
    console.error('[fabric-cell] Failed to spawn binary:', err.message);
    process.exit(1);
  });
}

if (require.main === module) {
  main();
}
