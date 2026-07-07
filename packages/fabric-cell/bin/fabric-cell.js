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

function getBinaryPath() {
  return path.join(BIN_DIR, getBinaryName());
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
          // Atomic rename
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

async function ensureBinary() {
  const binPath = getBinaryPath();

  // If binary exists and is valid executable, use it
  if (fs.existsSync(binPath)) {
    try {
      fs.accessSync(binPath, fs.constants.X_OK);
      // Sanity check: must be at least 1MB (not a partial/corrupt file)
      const st = fs.statSync(binPath);
      if (st.size >= 1024 * 1024) {
        return binPath;
      }
      console.error(`[fabric-cell] Existing binary too small (${st.size} bytes), re-downloading...`);
      fs.unlinkSync(binPath);
    } catch (_) {
      // Not executable, fix permissions
      try { fs.chmodSync(binPath, 0o755); } catch (__) {}
      const st = fs.statSync(binPath);
      if (st.size >= 1024 * 1024) {
        return binPath;
      }
      fs.unlinkSync(binPath);
    }
  }

  const name = getBinaryName();
  const url = `${BINARY_BASE}/${name}`;

  console.error(`[fabric-cell] Downloading ${name}...`);
  fs.mkdirSync(BIN_DIR, { recursive: true });

  try {
    await downloadAtomically(url, binPath);
  } catch (err) {
    console.error(`[fabric-cell] Download failed: ${err.message}`);
    console.error(`[fabric-cell]   URL: ${url}`);
    console.error(`[fabric-cell]   If behind a proxy, set FABRIC_CELL_MIRROR to a custom binary mirror`);
    process.exit(1);
  }

  fs.chmodSync(binPath, 0o755);
  const size = (fs.statSync(binPath).size / 1024 / 1024).toFixed(1);
  console.error(`[fabric-cell] Downloaded ${name} (${size} MB)`);
  return binPath;
}

function printHelp() {
  console.log(`
Fabric Cell — connect any machine to your Fabric Compute OS

Usage:
  fabric-cell connect <core-host:port> <token> [node-id]
  fabric-cell --help

Examples:
  fabric-cell connect ourproxy.sryze.cc:443 YOUR_AUTH_TOKEN my-cell
  fabric-cell connect ourproxy.sryze.cc:443 YOUR_AUTH_TOKEN

Env:
  FABRIC_CELL_MIRROR   Binary download mirror (default: GitHub raw)
  HTTP_PROXY           HTTP proxy for binary download
  NEXUS_AUTH_TOKEN     Auth token (alternative to passing as second arg)
`);
  process.exit(0);
}

async function main() {
  const args = process.argv.slice(2);
  if (args.length === 0 || args[0] === '--help' || args[0] === '-h') {
    printHelp();
    return;
  }

  // Parse connect subcommand
  const cmd = args[0];
  let binaryArgs = [];
  let envOverrides = {};

  if (cmd === 'connect') {
    // fabric-cell connect <host:port> <token> [node-id]
    const host = args[1] || '';
    const token = args[2] || '';
    const nodeId = args[3] || ('cell-' + require('os').hostname().split('.')[0] + '-' + Math.random().toString(36).slice(2, 8));

    if (!host) {
      console.error('[fabric-cell] Missing core host. Usage: fabric-cell connect <host:port> <token> [node-id]');
      process.exit(1);
    }
    if (!token && !process.env.NEXUS_AUTH_TOKEN) {
      console.error('[fabric-cell] Missing auth token. Provide as arg 2 or set NEXUS_AUTH_TOKEN');
      process.exit(1);
    }

    // The sentry binary reads config from env vars, NOT CLI args
    envOverrides = {
      NEXUS_ADDR: host,
      NEXUS_AUTH_TOKEN: token || process.env.NEXUS_AUTH_TOKEN || '',
      SENTRY_NODE_ID: nodeId,
      SENTRY_GROUP: process.env.SENTRY_GROUP || 'default',
    };
    // Don't pass 'connect' and its args to the binary
    binaryArgs = args.slice(4); // remaining args (if any)

    console.error('[fabric-cell] Connecting as ' + nodeId + ' → ' + host);
  } else {
    // Pass through directly (install, remove, etc.)
    binaryArgs = args;
  }

  const binPath = await ensureBinary();

  const child = spawn(binPath, binaryArgs, {
    stdio: 'inherit',
    env: { ...process.env, ...envOverrides, FABRIC_SENTRY_BINARY: '1' },
  });

  child.on('exit', (code) => {
    process.exit(code || 0);
  });
  child.on('error', (err) => {
    console.error('[fabric-cell] Failed to spawn binary:', err.message);
    console.error('[fabric-cell] The sentry binary may be corrupted. Delete it and re-run:');
    console.error('[fabric-cell]   rm "' + binPath + '"');
    console.error('[fabric-cell]   fabric-cell connect ...');
    process.exit(1);
  });
}

if (require.main === module) {
  main();
}
