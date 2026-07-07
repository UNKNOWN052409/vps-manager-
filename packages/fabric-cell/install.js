#!/usr/bin/env node
/**
 * Postinstall script — downloads the correct prebuilt sentry binary
 * for the current platform after `npm install @fancide/fabric-cell`.
 */

const { execSync } = require('child_process');
const fs = require('fs');
const path = require('path');
const https = require('https');
const { createWriteStream } = require('fs');

const PACKAGE_VERSION = require('./package.json').version;
const BINARY_DIR = path.join(__dirname, 'bin');

const GH_REPO = 'UNKNOWN052409/vps-manager-';

function getBinaryName() {
  const osMap = { win32: 'windows', linux: 'linux', darwin: 'darwin' };
  const archMap = { x64: 'amd64', arm64: 'arm64' };
  const os = osMap[process.platform] || 'linux';
  const cpu = archMap[process.arch] || 'amd64';
  const ext = process.platform === 'win32' ? '.exe' : '';
  return `fabric-sentry-${os}-${cpu}${ext}`;
}

function download(url, dest) {
  return new Promise((resolve, reject) => {
    const file = createWriteStream(dest);
    https.get(url, (response) => {
      if (response.statusCode === 302 || response.statusCode === 301) {
        file.close();
        fs.unlinkSync(dest);
        return download(response.headers.location, dest).then(resolve).catch(reject);
      }
      if (response.statusCode !== 200) {
        file.close();
        fs.unlinkSync(dest);
        reject(new Error(`HTTP ${response.statusCode}`));
        return;
      }
      response.pipe(file);
      file.on('finish', () => { file.close(); resolve(); });
    }).on('error', (err) => {
      file.close();
      fs.unlinkSync(dest, () => {});
      reject(err);
    });
  });
}

async function main() {
  const name = getBinaryName();
  const dest = path.join(BINARY_DIR, name);

  // Skip if already exists
  if (fs.existsSync(dest)) {
    console.error(`[fabric-cell] ${name} already installed`);
    return;
  }

  fs.mkdirSync(BINARY_DIR, { recursive: true });

  const urls = [
    `https://github.com/${GH_REPO}/releases/download/v${PACKAGE_VERSION}/${name}`,
    `https://raw.githubusercontent.com/${GH_REPO}/master/packages/fabric-cell/bin/${name}`,
  ];
  
  let success = false;
  for (const url of urls) {
    console.error(`[fabric-cell] Trying ${url}...`);
    try {
      await download(url, dest);
      fs.chmodSync(dest, 0o755);
      console.error(`[fabric-cell] ${name} installed at ${dest}`);
      success = true;
      break;
    } catch (err) {
      console.error(`[fabric-cell] Failed: ${err.message}`);
    }
  }
  
  if (!success) {
    console.error(`[fabric-cell] Download failed from all sources.`);
    console.error(`[fabric-cell] Build the sentry agent manually:`);
    console.error(`  cd sentry && go build -o "${dest}" ./cmd/agent/`);
  }
}

main().catch(err => {
  console.error(`[fabric-cell] Install error: ${err.message}`);
  process.exit(0); // Non-fatal: npm install still succeeds
});
