#!/usr/bin/env node
'use strict';
const os = require('os');
const { artifacts, binaryPath, existingBinary } = require('./artifacts');
const { runChild } = require('./child');

function clientBinary() { return existingBinary('client'); }

function main() {
  const args = process.argv.slice(2);
  
  // If no args or --help, show usage
  if (args.length === 0 || args[0] === '--help' || args[0] === '-h') {
    showHelp();
    return;
  }

  const cmd = args[0];

  switch (cmd) {
    case 'connect':
      return cmdConnect(args.slice(1));
    case 'connect-computer':
      return cmdConnectComputer(args.slice(1));
    case 'server':
      return cmdServer(args.slice(1));
    case 'agent':
      return cmdAgent(args.slice(1));
    case 'download':
      return cmdDownload();
    case 'help':
      showHelp();
      return;
    default:
      // Pass through to the Go binary
      return runBinary(args);
  }
}

function showHelp() {
  console.log(`
  Fabric CLI v3.0.0 — Universal Compute OS

  USAGE:
    fabric connect <node> --core <ws://host:port> --token <T> [--port 1080] [--tune]
      SSH-replacement tunnel: local SOCKS5 listener; ALL traffic
      egresses from the VPS (its IP, its bandwidth). --tune applies
      BBR + buffer kernel tuning on the VPS first (honest per-item report).

    fabric server [--port N]
      Start Nexus Core server locally

    fabric agent --name <id> --server <url> [--token <token>]
      Start a Cell agent that connects to a Core

    fabric download
      Check packaged binary presence (does not download)

    fabric <any-fabric-command>
      Pass through to the Fabric CLI (run, blueprint, etc.)

  EXAMPLES:
    fabric connect my-vps --core ws://core.example.com:9090 --token TOK --tune
    fabric server --port 9090
    fabric agent --name cell-1 --server http://localhost:9090
    fabric run "nvidia-smi" --gpu
    fabric blueprint list
  `);
}

/**
 * fabric connect <url> <token> [port]
 * 
 * Generates a connect-kit directory with:
 * - Windows enable/disable proxy scripts
 * - Linux/Mac connect script
 * - README with instructions
 */
function cmdConnect(args) {
  // SSH replacement: fabric connect <node> --core ws://host:port --token T [--port 1080] [--tune]
  // Runs the shipped tunnel client: a local SOCKS5 listener whose every
  // connection egresses from the VPS (its IP, its bandwidth, its tuned TCP stack).
  const bin = clientBinary();
  if (!bin) {
    console.error('Tunnel client not found for ' + process.platform + '-' + process.arch + '.');
    console.error('Reinstall: npm install -g @omega-vps/fabric');
    process.exit(1);
  }
  const child = runChild(bin, ['tunnel'].concat(args), { stdio: 'inherit', env: process.env });
}

/**
 * fabric connect-computer <url> <token> [options]
 * Joins local computer to mesh sharing CPU+RAM+BW only (no storage).
 */
function cmdConnectComputer(args) {
  const url = args[0];
  const token = args[1];
  if (!url || !token) {
    console.error('Usage: fabric connect-computer <url> <token> [--name <id>] [--group <g>]');
    console.error('  ✅ Shares CPU power');
    console.error('  ✅ Shares RAM for workload execution');
    console.error('  Bandwidth capacity is not measured by this launcher.');
    console.error('  ❌ Does NOT share local storage');
    process.exit(1);
  }
  const nameIdx = args.indexOf('--name');
  const groupIdx = args.indexOf('--group');
  const name = nameIdx >= 0 ? args[nameIdx + 1] : os.hostname().toLowerCase().replace(/[^a-z0-9_-]/g, '-');
  const group = groupIdx >= 0 ? args[groupIdx + 1] : 'desktop';
  const cpuCores = os.cpus().length;
  const totalRAM = Math.round(os.totalmem() / (1024 * 1024 * 1024));
  console.log('');
  console.log('  ╔══════════════════════════════════════════╗');
  console.log('  ║   🔌 Connecting Computer to Mesh...    ║');
  console.log('  ╚══════════════════════════════════════════╝');
  console.log('');
  console.log('  📡 Server: ' + url);
  console.log('  🆔 Node:   ' + name);
  console.log('  OS-reported logical CPUs: ' + cpuCores);
  console.log('  OS-reported total RAM: ' + totalRAM + ' GB');
  console.log('  Mode: compute; native admission determines eligible capacity (no storage)');
  console.log('  📦 Group:  ' + group);
  console.log('');
  const agentBin = existingBinary('sentry');
  if (!agentBin) {
    console.error('❌ Agent binary not found: ' + agentBin);
    console.error('   Reinstall: npm install -g @omega-vps/fabric');
    process.exit(1);
  }
  const offering = 'type=cpu,cpu=' + cpuCores + ',ram=' + totalRAM;
  const child = runChild(agentBin, [], {
    stdio: 'inherit',
    env: Object.assign({}, process.env, {
      SENTRY_NODE_ID: name,
      ...(() => {
        // Native Sentry takes host:port and always dials /ws, not a base URL.
        const endpoint = /^(?:([a-zA-Z]+):\/\/)?(\[[0-9A-Za-z:.%_-]+\]|[^\s:/?#@\\\[\]]+)(?::(\d+))?(\/(?:ws\/?)?)?$/.exec(url);
        const scheme = endpoint && endpoint[1] && endpoint[1].toLowerCase();
        const port = endpoint && Number(endpoint[3] || (scheme ? (scheme === 'https' || scheme === 'wss' ? 443 : 80) : 9090));
        if (!endpoint || /\s/.test(url) || (scheme && !['http', 'https', 'ws', 'wss'].includes(scheme)) ||
            !Number.isInteger(port) || port < 1 || port > 65535) {
          console.error('Invalid agent destination: use host[:port] or an http(s)/ws(s) URL with / or /ws and no credentials, query or fragment.');
          process.exit(1);
        }
        const destination = { SENTRY_CORE_URL: url, NEXUS_ADDR: endpoint[2] + ':' + port };
        if (scheme) destination.SENTRY_WS_SCHEME = scheme === 'https' || scheme === 'wss' ? 'wss' : 'ws';
        return destination;
      })(),
      NEXUS_AUTH_TOKEN: token,
      SENTRY_GROUP: group,
      SENTRY_OFFERING: offering,
      SENTRY_DISABLE_STORAGE: 'true',
    })
  });
}

/**
 * fabric server [--port N]
 */
function cmdServer(args) {
  const portIdx = args.indexOf('--port');
  const port = portIdx >= 0 ? args[portIdx + 1] : '9090';
  
  console.log(`Starting Nexus Core server on port ${port}...`);
  const serverBin = existingBinary('server');
  
  if (!serverBin) {
    console.error('Nexus server binary not found. Run fabric download to inspect package contents; reinstall if missing');
    process.exit(1);
  }

  const child = runChild(serverBin, [`--port`, port], {
    stdio: 'inherit',
    env: { ...process.env }
  });

}

/**
 * fabric agent --name <id> --server <url> [--token <token>]
 */
function cmdAgent(args) {
  const nameIdx = args.indexOf('--name');
  const serverIdx = args.indexOf('--server');
  const tokenIdx = args.indexOf('--token');
  
  const name = nameIdx >= 0 ? args[nameIdx + 1] : 'cell-' + Math.random().toString(36).slice(2, 6);
  const server = serverIdx >= 0 ? args[serverIdx + 1] : 'http://localhost:9090';
  const token = tokenIdx >= 0 ? args[tokenIdx + 1] : process.env.NEXUS_AUTH_TOKEN;

  if (!name || !server || !token) {
    console.error('Usage: fabric agent --name <id> --server <url> [--token <token>]');
    process.exit(1);
  }

  console.log(`Starting Cell agent: ${name} → ${server}`);
  const agentBin = existingBinary('sentry');
  
  if (!agentBin) {
    console.error('Agent binary not found. Run fabric download to inspect package contents; reinstall if missing');
    process.exit(1);
  }

  const child = runChild(agentBin, [], {
    stdio: 'inherit',
    env: {
      ...process.env,
      SENTRY_NODE_ID: name,
      ...(() => {
        // Native Sentry takes host:port and always dials /ws, not a base URL.
        const endpoint = /^(?:([a-zA-Z]+):\/\/)?(\[[0-9A-Za-z:.%_-]+\]|[^\s:/?#@\\\[\]]+)(?::(\d+))?(\/(?:ws\/?)?)?$/.exec(server);
        const scheme = endpoint && endpoint[1] && endpoint[1].toLowerCase();
        const port = endpoint && Number(endpoint[3] || (scheme ? (scheme === 'https' || scheme === 'wss' ? 443 : 80) : 9090));
        if (!endpoint || /\s/.test(server) || (scheme && !['http', 'https', 'ws', 'wss'].includes(scheme)) ||
            !Number.isInteger(port) || port < 1 || port > 65535) {
          console.error('Invalid agent destination: use host[:port] or an http(s)/ws(s) URL with / or /ws and no credentials, query or fragment.');
          process.exit(1);
        }
        const destination = { SENTRY_CORE_URL: server, NEXUS_ADDR: endpoint[2] + ':' + port };
        if (scheme) destination.SENTRY_WS_SCHEME = scheme === 'https' || scheme === 'wss' ? 'wss' : 'ws';
        return destination;
      })(),
      NEXUS_AUTH_TOKEN: token
    }
  });

}

/**
 * Check packaged binaries for current platform
 */
function cmdDownload() {
  console.log('Checking packaged binaries in bin/; no download or repair is performed.');
  const entry = artifacts();
  if (!entry) {
    console.error('Unsupported prebuilt platform: ' + process.platform + '-' + process.arch);
    process.exitCode = 1;
    return;
  }
  for (const [role, name] of Object.entries(entry)) {
    if (existingBinary(role)) console.log('Present: ' + name);
    else {
      console.error('Missing: ' + binaryPath(role));
      process.exitCode = 1;
    }
  }
}

function runBinary(args) {
  // Pass-through runs the tunnel client CLI (omegavps): term, status, ...
  const bin = clientBinary();
  if (!bin) {
    console.error('Fabric client binary not found for ' + process.platform + '-' + process.arch + '.');
    console.error('Reinstall: npm install -g @omega-vps/fabric');
    process.exit(1);
  }
  const BINARY_PATH = bin;

  // Pass through auth tokens from env
  const env = { ...process.env };
  // If FABRIC_AUTH_TOKEN or OMEGAVPS_TOKEN is set, ensure it's passed
  // The Go binary reads these env vars

  const child = runChild(BINARY_PATH, args, {
    stdio: 'inherit',
    env,
  });

}

main();
