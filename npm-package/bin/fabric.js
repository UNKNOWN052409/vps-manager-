const { execSync, spawn } = require('child_process');
const path = require('path');
const fs = require('fs');
const os = require('os');

const BINARY_NAME = process.platform === 'win32' ? 'nexus-fabric.exe' : 'nexus-fabric';
const BIN_DIR = path.join(__dirname, '..');
const BIN_BIN_DIR = path.join(__dirname); // same as bin/BINARY_PATH
const BINARY_PATH = path.join(BIN_DIR, BINARY_NAME);

// Platform-specific binary names
const BIN_MAP = {
  'win32-x64': { sentry: 'fabric-sentry-windows-amd64.exe', server: 'fabric-server-windows-amd64.exe' },
  'win32-arm64': { sentry: 'fabric-sentry-windows-arm64.exe', server: 'fabric-server-windows-arm64.exe' },
  'linux-x64': { sentry: 'fabric-sentry-linux-amd64', server: 'fabric-server-linux-amd64' },
  'linux-arm64': { sentry: 'fabric-sentry-linux-arm64', server: 'fabric-server-linux-arm64' },
  'darwin-x64': { sentry: 'fabric-sentry-darwin-amd64', server: 'fabric-server-darwin-amd64' },
  'darwin-arm64': { sentry: 'fabric-sentry-darwin-arm64', server: 'fabric-server-darwin-arm64' },
};

// Tunnel client (SSH replacement): platform → the omegavps CLI binary
// shipped in bin/. `fabric connect` runs it with the tunnel subcommand.
const CLIENT_MAP = {
  'win32-x64': 'fabric-client-win32-x64.exe',
  'linux-x64': 'fabric-client-linux-amd64',
  'linux-arm64': 'fabric-client-linux-arm64',
  'darwin-x64': 'fabric-client-darwin-amd64',
  'darwin-arm64': 'fabric-client-darwin-arm64',
};

function clientBinary() {
  const name = CLIENT_MAP[process.platform + '-' + process.arch];
  if (!name) return null;
  const p = path.join(__dirname, '..', 'bin', name);
  return fs.existsSync(p) ? p : null;
}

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
      Download/repair the Go binary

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
  const child = spawn(bin, ['tunnel'].concat(args), { stdio: 'inherit', env: process.env });
  child.on('error', function(err) {
    console.error('Failed to start tunnel client: ' + err.message);
    process.exit(1);
  });
  child.on('exit', function(code) { process.exit(code || 0); });
  process.on('SIGINT', function() { child.kill('SIGTERM'); });
  process.on('SIGTERM', function() { child.kill('SIGTERM'); });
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
    console.error('  ✅ Pools internet bandwidth');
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
  console.log('  💻 CPU:    ' + cpuCores + ' cores');
  console.log('  🧠 RAM:    ' + totalRAM + ' GB');
  console.log('  🌐 Mode:   compute + bandwidth (no storage)');
  console.log('  📦 Group:  ' + group);
  console.log('');
  var agentBin = path.join(BIN_BIN_DIR, 'fabric-sentry-' + process.platform + '-' + os.arch());
  if (process.platform === 'win32') {
    agentBin = path.join(BIN_BIN_DIR, 'fabric-sentry-windows-amd64.exe');
  }
  if (!fs.existsSync(agentBin)) {
    console.error('❌ Agent binary not found: ' + agentBin);
    console.error('   Reinstall: npm install -g @omega-vps/fabric');
    process.exit(1);
  }
  const offering = 'type=cpu,cpu=' + cpuCores + ',ram=' + totalRAM + ',bw=1000';
  const child = spawn(agentBin, [], {
    stdio: 'inherit',
    env: Object.assign({}, process.env, {
      SENTRY_NODE_ID: name,
      SENTRY_CORE_URL: url,
      NEXUS_AUTH_TOKEN: token,
      SENTRY_GROUP: group,
      SENTRY_OFFERING: offering,
      SENTRY_DISABLE_STORAGE: 'true',
    })
  });
  child.on('error', function(err) {
    console.error('\n❌ Failed to start agent: ' + err.message);
    process.exit(1);
  });
  child.on('exit', function(code) {
    console.log('\n   Agent exited (code ' + code + ')');
    process.exit(code);
  });
  process.on('SIGINT', function() { child.kill('SIGTERM'); });
  process.on('SIGTERM', function() { child.kill('SIGTERM'); });
}

/**
 * fabric server [--port N]
 */
function cmdServer(args) {
  const portIdx = args.indexOf('--port');
  const port = portIdx >= 0 ? args[portIdx + 1] : '9090';
  
  console.log(`Starting Nexus Core server on port ${port}...`);
  const srvEntry = BIN_MAP[process.platform + '-' + process.arch];
  const serverBin = srvEntry ? path.join(BIN_DIR, srvEntry.server) : null;
  
  if (!fs.existsSync(serverBin)) {
    console.error('Nexus server binary not found. Run: fabric download');
    process.exit(1);
  }

  const child = spawn(serverBin, [`--port`, port], {
    stdio: 'inherit',
    env: { ...process.env }
  });

  child.on('exit', (code) => {
    process.exit(code);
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
  const token = tokenIdx >= 0 ? args[tokenIdx + 1] : process.env.NEXUS_AUTH_TOKEN || 'dev-token-123';

  if (!name || !server) {
    console.error('Usage: fabric agent --name <id> --server <url> [--token <token>]');
    process.exit(1);
  }

  console.log(`Starting Cell agent: ${name} → ${server}`);
  const agEntry = BIN_MAP[process.platform + '-' + process.arch];
  const agentBin = agEntry ? path.join(BIN_DIR, agEntry.sentry) : null;
  
  if (!fs.existsSync(agentBin)) {
    console.error('Agent binary not found. Run: fabric download');
    process.exit(1);
  }

  const child = spawn(agentBin, [], {
    stdio: 'inherit',
    env: {
      ...process.env,
      SENTRY_NODE_ID: name,
      SENTRY_CORE_URL: server,
      NEXUS_AUTH_TOKEN: token
    }
  });

  child.on('exit', (code) => {
    process.exit(code);
  });
}

/**
 * Download/repair Go binary for current platform
 */
function cmdDownload() {
  console.log('Fabric ships prebuilt binaries inside the npm package (bin/).');
  const bin = clientBinary();
  if (bin) {
    console.log('✅ Tunnel client present: ' + bin);
  } else {
    console.log('⚠️  No tunnel client for ' + process.platform + '-' + process.arch);
    console.log('   Reinstall package: npm install -g @omega-vps/fabric');
  }
  const entry = BIN_MAP[process.platform + '-' + process.arch];
  if (entry) {
    for (const name of [entry.server, entry.sentry]) {
      const p2 = path.join(BIN_DIR, name);
      console.log(fs.existsSync(p2) ? '✅ ' + name : '⚠️  ' + name + ' missing');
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

  const child = spawn(BINARY_PATH, args, {
    stdio: 'inherit',
    env,
  });

  child.on('exit', (code) => {
    process.exit(code);
  });
}

main();
