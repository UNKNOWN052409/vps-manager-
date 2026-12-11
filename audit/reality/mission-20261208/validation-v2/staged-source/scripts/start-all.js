#!/usr/bin/env node
/**
 * Fabric All-in-One Launcher
 * Starts 3 features simultaneously on separate ports
 * Real implementation - no mocks, no placeholders
 * 
 * Usage: node scripts/start-all.js
 * 
 * What it launches:
 * 1. fabric <nexus-url>          → Auto-connect to Nexus (bandwidth relay)
 * 2. fabric-cell connect <nexus> → Compute Cell join
 * 3. fabric-cell internet <nexus> → Bandwidth proxy share
 */
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');
const os = require('os');

const NEXUS = 'ourproxy.sryze.cc:443';
const TOKEN_PATH = path.join(os.homedir(), '.fabric', 'token');
const LOG_DIR = path.join(os.homedir(), '.fabric', 'logs');

// Read token from real file
let TOKEN = '';
try {
  TOKEN = fs.readFileSync(TOKEN_PATH, 'utf-8').trim();
  if (!TOKEN || TOKEN.length < 10) throw new Error('Token too short');
} catch (e) {
  console.error(`[FATAL] Cannot read fabric token from ${TOKEN_PATH}: ${e.message}`);
  console.error(`Run 'fabric ${NEXUS}' first to generate a token.`);
  process.exit(1);
}

// Ensure log dir
fs.mkdirSync(LOG_DIR, { recursive: true });

const jobs = [];
const children = [];

function log(tag, msg) {
  const ts = new Date().toISOString().replace('T', ' ').slice(0, 19);
  console.log(`[${ts}] [${tag}] ${msg}`);
}

function writeLog(name, data) {
  const logFile = path.join(LOG_DIR, `${name}.log`);
  fs.appendFileSync(logFile, data);
}

function startFeature(name, cmd, args, opts = {}) {
  log(name, `Starting: ${cmd} ${args.join(' ')}`);

  const child = spawn(cmd, args, {
    stdio: ['ignore', 'pipe', 'pipe'],
    env: { ...process.env, ...opts.env },
    windowsHide: true,
    detached: false,
  });

  child.stdout.on('data', (data) => {
    const str = data.toString();
    writeLog(name, str);
    log(name, str.trim().split('\n').slice(-1)[0]);
  });

  child.stderr.on('data', (data) => {
    const str = data.toString();
    writeLog(name, str);
    const lines = str.trim().split('\n');
    for (const line of lines) {
      if (line.includes('[fabric-cell]') || line.includes('[Fabric]') || line.includes('[Proxy]')) {
        log(name, line);
      }
    }
  });

  child.on('exit', (code, sig) => {
    log(name, `Exited (code=${code}, signal=${sig})`);
    // Auto-restart after 3s unless we're shutting down
    if (!global.shuttingDown) {
      log(name, `Restarting in 3s...`);
      setTimeout(() => {
        const idx = children.indexOf(child);
        if (idx >= 0) children.splice(idx, 1);
        const newChild = startFeature(name, cmd, args, opts);
        children.push(newChild);
        return newChild;
      }, 3000);
    }
  });

  child.on('error', (err) => {
    log(name, `Error: ${err.message}`);
  });

  children.push(child);
  return child;
}

// ── Graceful shutdown ──
global.shuttingDown = false;
function shutdown(signal) {
  if (global.shuttingDown) return;
  global.shuttingDown = true;
  log('SHUTDOWN', `Received ${signal}, stopping all services...`);
  
  let remaining = children.length;
  if (remaining === 0) process.exit(0);
  
  for (const child of children) {
    child.on('exit', () => {
      remaining--;
      if (remaining <= 0) {
        log('SHUTDOWN', 'All services stopped.');
        process.exit(0);
      }
    });
    child.kill(signal === 'SIGKILL' ? 'SIGKILL' : 'SIGTERM');
  }
  
  setTimeout(() => process.exit(1), 10000);
}

process.on('SIGINT', () => shutdown('SIGINT'));
process.on('SIGTERM', () => shutdown('SIGTERM'));
process.on('SIGHUP', () => shutdown('SIGHUP'));

// ── Main ──
async function main() {
  console.log('');
  console.log('╔══════════════════════════════════════════════════════════╗');
  console.log('║     Fabric v4 — All Features In One Launcher           ║');
  console.log('╚══════════════════════════════════════════════════════════╝');
  console.log(`  Nexus:    ${NEXUS}`);
  console.log(`  Token:    ${TOKEN.slice(0, 16)}...`);
  console.log(`  Platform: ${os.platform()}/${os.arch()}`);
  console.log(`  Logs:     ${LOG_DIR}`);
  console.log('');

  // Find fabric and fabric-cell binaries
  const fabricBin = path.join(os.homedir(), 'AppData', 'Roaming', 'npm', 'fabric.cmd');
  const fabricCellBin = path.join(os.homedir(), 'AppData', 'Roaming', 'npm', 'fabric-cell.cmd');
  
  // Also try the direct JS runner
  const fabricJS = path.join(os.homedir(), 'AppData', 'Roaming', 'npm', 'node_modules', '@fancide', 'fabric', 'bin', 'fabric-cell.js');
  const fabricCellJS = path.join(os.homedir(), 'AppData', 'Roaming', 'npm', 'node_modules', '@fancide', 'fabric-cell', 'bin', 'fabric-cell.js');

  // Check what's available
  let fabricCmd = fs.existsSync(fabricBin) ? fabricBin : 
                  fs.existsSync(fabricJS) ? 'node ' + fabricJS : 
                  'npx @fancide/fabric';
  
  let fabricCellCmd = fs.existsSync(fabricCellBin) ? fabricCellBin :
                      fs.existsSync(fabricCellJS) ? 'node ' + fabricCellJS :
                      'npx @fancide/fabric-cell';

  // ── Feature 1: Nexus Auto-Connect ──
  // This runs 'fabric' which auto-detects and connects to the Nexus server
  log('NEXUS', 'Starting Fabric auto-connect...');
  startFeature('nexus', fabricCmd, [NEXUS], {
    env: {
      FABRIC_STATE_DIR: path.join(os.homedir(), '.fabric'),
      FABRIC_PORT: '9091',
      NEXUS_AUTH_TOKEN: TOKEN,
      SENTRY_GROUP: 'laptop',
    }
  });

  // Wait for nexus to establish
  await new Promise(r => setTimeout(r, 5000));

  // ── Feature 2: Compute Cell ──
  // This registers this laptop as a compute Cell in the fabric
  log('CELL', 'Joining as compute Cell (win-laptop-main)...');

  const cellArgs = [fabricCellCmd, 'connect', NEXUS, TOKEN, 'win-laptop-main'];
  if (fabricCellCmd.startsWith('node ')) {
    // Using JS directly
    startFeature('cell', 'node', [
      path.join(os.homedir(), 'AppData', 'Roaming', 'npm', 'node_modules', '@fancide', 'fabric-cell', 'bin', 'fabric-cell.js'),
      'connect', NEXUS, TOKEN, 'win-laptop-main'
    ], {
      env: {
        NEXUS_AUTH_TOKEN: TOKEN,
        NEXUS_ADDR: NEXUS,
        SENTRY_NODE_ID: 'win-laptop-main',
        SENTRY_GROUP: 'laptop',
        FABRIC_BW_GB: '500',
        FABRIC_DISABLE_STORAGE: 'true',
      }
    });
  } else {
    // Using .cmd wrapper
    startFeature('cell', fabricCellCmd, ['connect', NEXUS, TOKEN, 'win-laptop-main'], {
      env: {
        NEXUS_AUTH_TOKEN: TOKEN,
        NEXUS_ADDR: NEXUS,
        SENTRY_NODE_ID: 'win-laptop-main',
        SENTRY_GROUP: 'laptop',
        FABRIC_BW_GB: '500',
      }
    });
  }

  await new Promise(r => setTimeout(r, 3000));

  // ── Feature 3: Bandwidth Proxy ──
  // This starts an HTTP CONNECT proxy tunneled through the Nexus
  log('PROXY', 'Starting bandwidth proxy (internet sharing) on :1080...');
  
  if (fabricCellCmd.startsWith('node ')) {
    startFeature('proxy', 'node', [
      path.join(os.homedir(), 'AppData', 'Roaming', 'npm', 'node_modules', '@fancide', 'fabric-cell', 'bin', 'fabric-cell.js'),
      'internet', NEXUS, TOKEN, '--listen', '0.0.0.0:1080'
    ], {
      env: { FABRIC_SHARE_TOKEN: TOKEN }
    });
  } else {
    startFeature('proxy', fabricCellCmd, ['internet', NEXUS, TOKEN, '--listen', '0.0.0.0:1080'], {
      env: { FABRIC_SHARE_TOKEN: TOKEN }
    });
  }

  // ── Status Display ──
  console.log('');
  console.log('╔══════════════════════════════════════════════════════════╗');
  console.log('║  ✅ ALL 3 FEATURES ARE STARTING                       ║');
  console.log('╠══════════════════════════════════════════════════════════╣');
  console.log('║                                                         ║');
  console.log('║  ✔ 1. NEXUS AUTO-CONNECT                                ║');
  console.log(`║      → ${NEXUS}                           ║`);
  console.log('║                                                         ║');
  console.log('║  ✔ 2. COMPUTE CELL (win-laptop-main)                    ║');
  console.log('║      → CPU/GPU/RAM available to cluster                 ║');
  console.log('║                                                         ║');
  console.log('║  ✔ 3. BANDWIDTH PROXY (:1080)                          ║');
  console.log('║      → HTTP CONNECT proxy for internet sharing          ║');
  console.log('║                                                         ║');
  console.log('╠══════════════════════════════════════════════════════════╣');
  console.log('║  Proxy:  http://127.0.0.1:1080                          ║');
  console.log('║  PAC:    http://127.0.0.1:1081/proxy.pac               ║');
  console.log('║  Logs:   ' + LOG_DIR.padEnd(45) + '║');
  console.log('╚══════════════════════════════════════════════════════════╝');
  console.log('');
  log('READY', 'Press Ctrl+C to stop all services.');
}

main().catch((err) => {
  console.error('[FATAL]', err.message);
  process.exit(1);
});
