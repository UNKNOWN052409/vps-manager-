#!/usr/bin/env node
/**
 * Fabric Cell — postinstall hook.
 * Downloads the platform-specific sentry binary from the Fabric Core server.
 * The npm package itself is thin (~3KB); the binary is fetched on install.
 */

const https = require('https');
const http = require('http');
const path = require('path');
const fs = require('fs');

const BIN_DIR = path.join(__dirname, 'bin');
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

async function install() {
  const name = getBinaryName();
  const dest = path.join(BIN_DIR, name);

  // Skip if already downloaded
  if (fs.existsSync(dest)) {
    console.error(`[fabric-cell] ${name} already installed`);
    try { fs.chmodSync(dest, 0o755); } catch (_) {}
    return;
  }

  const url = `${CORE_DOWNLOAD_BASE}/${name}`;
  console.error(`[fabric-cell] Downloading ${name}...`);

  fs.mkdirSync(BIN_DIR, { recursive: true });

  try {
    await download(url, dest);
  } catch (err) {
    console.error(`[fabric-cell] Download failed: ${err.message}`);
    console.error(`[fabric-cell] You can manually place ${name} in ${BIN_DIR}`);
    console.error(`[fabric-cell] Or set FABRIC_CELL_MIRROR to a custom binary mirror`);
    process.exitCode = 1;
    return;
  }

  try { fs.chmodSync(dest, 0o755); } catch (_) {}

  const size = (fs.statSync(dest).size / 1024 / 1024).toFixed(1);
  console.error(`[fabric-cell] Installed ${name} (${size} MB)`);
}

install();
