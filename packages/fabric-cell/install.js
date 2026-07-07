#!/usr/bin/env node
/**
 * Fabric Cell — postinstall hook.
 * Downloads the platform-specific sentry binary from the Fabric Core server.
 * Uses atomic download (temp file → rename) to prevent partial/corrupt files.
 */
const https = require('https');
const http = require('http');
const path = require('path');
const fs = require('fs');

const BIN_DIR = path.join(__dirname, 'bin');
// Binary download mirror: GitHub raw (reliable, fast) or user-override via FABRIC_CELL_MIRROR
const BINARY_BASE = process.env.FABRIC_CELL_MIRROR || 'https://raw.githubusercontent.com/UNKNOWN052409/vps-manager-/master/packages/fabric-cell/bin';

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

/** Atomic download: write to .tmp, then rename. Never leaves partial file. */
function downloadAtomically(url, finalPath) {
  const tmpPath = finalPath + '.tmp.' + process.pid;
  return new Promise((resolve, reject) => {
    const file = fs.createWriteStream(tmpPath);
    const proto = url.startsWith('https') ? https : http;

    const cleanup = () => {
      try { fs.unlinkSync(tmpPath); } catch (_) {}
    };

    const doRequest = (targetUrl) => {
      proto.get(targetUrl, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          file.close();
          cleanup();
          return doRequest(res.headers.location).then(resolve).catch(reject);
        }
        if (res.statusCode !== 200) {
          file.close();
          cleanup();
          return reject(new Error(`HTTP ${res.statusCode}`));
        }
        res.pipe(file);
        file.on('finish', () => {
          file.close();
          try {
            fs.renameSync(tmpPath, finalPath);
          } catch (e) {
            cleanup();
            return reject(new Error(`rename: ${e.message}`));
          }
          resolve();
        });
        res.on('error', (err) => {
          file.close();
          cleanup();
          reject(err);
        });
      }).on('error', (err) => {
        file.close();
        cleanup();
        reject(err);
      });
    };

    doRequest(url);
  });
}

async function install() {
  const name = getBinaryName();
  const dest = path.join(BIN_DIR, name);

  // Skip if valid binary already exists
  if (fs.existsSync(dest)) {
    try { fs.chmodSync(dest, 0o755); } catch (_) {}
    const st = fs.statSync(dest);
    if (st.size >= 1024 * 1024) {
      console.error(`[fabric-cell] ${name} already installed (${(st.size / 1024 / 1024).toFixed(1)} MB)`);
      return;
    }
    // Corrupt/partial — remove and re-download
    try { fs.unlinkSync(dest); } catch (_) {}
  }

  const url = `${BINARY_BASE}/${name}`;
  console.error(`[fabric-cell] Downloading ${name}...`);

  fs.mkdirSync(BIN_DIR, { recursive: true });

  try {
    await downloadAtomically(url, dest);
  } catch (err) {
    console.error(`[fabric-cell] Download failed: ${err.message}`);
    console.error(`[fabric-cell]   URL: ${url}`);
    console.error(`[fabric-cell]   The agent will try again on first 'fabric-cell' run.`);
    return; // Don't fail the install — retry on first connect
  }

  try { fs.chmodSync(dest, 0o755); } catch (_) {}

  const size = (fs.statSync(dest).size / 1024 / 1024).toFixed(1);
  console.error(`[fabric-cell] Installed ${name} (${size} MB)`);
}

install();
