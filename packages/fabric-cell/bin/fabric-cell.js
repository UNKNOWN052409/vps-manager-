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
const net = require('net');
const tls = require('tls');
const crypto = require('crypto');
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
  fabric-cell internet <core-host:port> <share-token> [--listen 127.0.0.1:1080] [--phone]
  fabric-cell --help

Examples:
  fabric-cell connect ourproxy.sryze.cc:443 YOUR_AUTH_TOKEN my-cell
  fabric-cell internet ourproxy.sryze.cc:443 fbw_SHARE_TOKEN --phone

Env:
  FABRIC_CELL_MIRROR   Binary download mirror (default: GitHub raw)
  HTTP_PROXY           HTTP proxy for binary download
  NEXUS_AUTH_TOKEN     Auth token (alternative to passing as second arg)
`);
  process.exit(0);
}

function splitHostPort(addr) {
  const idx = addr.lastIndexOf(':');
  if (idx <= 0) return { host: addr, port: 443 };
  return { host: addr.slice(0, idx), port: parseInt(addr.slice(idx + 1), 10) || 443 };
}

function wsFrame(data) {
  const payload = Buffer.isBuffer(data) ? data : Buffer.from(data);
  const len = payload.length;
  let header;
  if (len < 126) {
    header = Buffer.alloc(6);
    header[0] = 0x82;
    header[1] = 0x80 | len;
    crypto.randomBytes(4).copy(header, 2);
    for (let i = 0; i < len; i++) payload[i] ^= header[2 + (i % 4)];
  } else if (len < 65536) {
    header = Buffer.alloc(8);
    header[0] = 0x82;
    header[1] = 0x80 | 126;
    header.writeUInt16BE(len, 2);
    crypto.randomBytes(4).copy(header, 4);
    for (let i = 0; i < len; i++) payload[i] ^= header[4 + (i % 4)];
  } else {
    header = Buffer.alloc(14);
    header[0] = 0x82;
    header[1] = 0x80 | 127;
    header.writeBigUInt64BE(BigInt(len), 2);
    crypto.randomBytes(4).copy(header, 10);
    for (let i = 0; i < len; i++) payload[i] ^= header[10 + (i % 4)];
  }
  return Buffer.concat([header, payload]);
}

function parseFrames(state, onData, onClose) {
  while (state.buf.length >= 2) {
    const b0 = state.buf[0];
    const opcode = b0 & 0x0f;
    let len = state.buf[1] & 0x7f;
    let off = 2;
    if (len === 126) {
      if (state.buf.length < 4) return;
      len = state.buf.readUInt16BE(2);
      off = 4;
    } else if (len === 127) {
      if (state.buf.length < 10) return;
      len = Number(state.buf.readBigUInt64BE(2));
      off = 10;
    }
    const masked = (state.buf[1] & 0x80) !== 0;
    let mask;
    if (masked) {
      if (state.buf.length < off + 4) return;
      mask = state.buf.slice(off, off + 4);
      off += 4;
    }
    if (state.buf.length < off + len) return;
    let payload = Buffer.from(state.buf.slice(off, off + len));
    state.buf = state.buf.slice(off + len);
    if (masked) for (let i = 0; i < payload.length; i++) payload[i] ^= mask[i % 4];
    if (opcode === 0x8) return onClose && onClose();
    if (opcode === 0x9) continue; // ping ignored; server also has keepalive
    if (opcode === 0x1 || opcode === 0x2) onData(payload);
  }
}

function connectFabricWS(core, token, target) {
  return new Promise((resolve, reject) => {
    const { host, port } = splitHostPort(core);
    const secure = port === 443 || process.env.FABRIC_TLS === 'true';
    const sock = secure ? tls.connect({ host, port, servername: host, rejectUnauthorized: process.env.FABRIC_TLS_INSECURE !== '1' }) : net.connect({ host, port });
    const key = crypto.randomBytes(16).toString('base64');
    const path = '/api/proxy/ws?target=' + encodeURIComponent(target);
    let handshake = Buffer.alloc(0);
    let ready = false;
    const state = { buf: Buffer.alloc(0) };
    const api = {
      socket: sock,
      send: (b) => { if (!sock.destroyed) sock.write(wsFrame(Buffer.from(b))); },
      close: () => { try { sock.end(); } catch (_) {} },
      onData: null,
      onClose: null,
    };
    sock.setTimeout(30000);
    sock.on('connect', () => {
      sock.write(
        `GET ${path} HTTP/1.1\r\n` +
        `Host: ${core}\r\n` +
        `Upgrade: websocket\r\n` +
        `Connection: Upgrade\r\n` +
        `Sec-WebSocket-Key: ${key}\r\n` +
        `Sec-WebSocket-Version: 13\r\n` +
        `Sec-WebSocket-Protocol: omegavps-binary\r\n` +
        `Authorization: Bearer ${token}\r\n\r\n`
      );
    });
    sock.on('data', (chunk) => {
      if (!ready) {
        handshake = Buffer.concat([handshake, chunk]);
        const idx = handshake.indexOf('\r\n\r\n');
        if (idx < 0) return;
        const head = handshake.slice(0, idx).toString('latin1');
        if (!head.startsWith('HTTP/1.1 101') && !head.startsWith('HTTP/1.0 101')) {
          sock.destroy();
          return reject(new Error(head.split('\r\n')[0] || 'websocket handshake failed'));
        }
        ready = true;
        const rest = handshake.slice(idx + 4);
        if (rest.length) {
          state.buf = Buffer.concat([state.buf, rest]);
          parseFrames(state, (b) => api.onData && api.onData(b), () => api.onClose && api.onClose());
        }
        return resolve(api);
      }
      state.buf = Buffer.concat([state.buf, chunk]);
      parseFrames(state, (b) => api.onData && api.onData(b), () => api.onClose && api.onClose());
    });
    sock.on('timeout', () => { sock.destroy(); reject(new Error('websocket timeout')); });
    sock.on('error', reject);
    sock.on('close', () => { if (api.onClose) api.onClose(); });
  });
}

function startInternetClient(core, token, opts) {
  const listen = opts.listen || '127.0.0.1:1080';
  const pacListen = opts.pac || (opts.phone ? '0.0.0.0:1081' : '127.0.0.1:1081');
  const proxyHost = listen.startsWith('0.0.0.0:') ? localAddress() : listen.split(':')[0];
  const proxyPort = listen.split(':').pop();
  const pac = `function FindProxyForURL(url, host) { return "PROXY ${proxyHost}:${proxyPort}; DIRECT"; }`;
  http.createServer((req, res) => {
    res.writeHead(501, {'content-type': 'text/plain'});
    res.end('Fabric internet client supports HTTPS CONNECT. Use PAC/proxy settings for normal phone/browser traffic.\n');
  }).on('connect', async (req, client) => {
    let ws;
    try {
      ws = await connectFabricWS(core, token, req.url);
      client.write('HTTP/1.1 200 Connection Established\r\n\r\n');
      ws.onData = (b) => client.write(b);
      ws.onClose = () => client.destroy();
      client.on('data', (b) => ws.send(b));
      client.on('close', () => ws.close());
      client.on('error', () => ws.close());
    } catch (e) {
      console.error('[fabric-cell] CONNECT ' + req.url + ' failed: ' + e.message);
      client.write('HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain\r\nContent-Length: ' + Buffer.byteLength(e.message) + '\r\n\r\n' + e.message);
      client.destroy();
    }
  }).listen(parseInt(proxyPort,10), listen.split(':')[0], () => {
    console.error(`[fabric-cell] Internet proxy listening on http://${listen}`);
  });
  const pacPort = parseInt(pacListen.split(':').pop(), 10);
  const pacHostBind = pacListen.split(':')[0];
  http.createServer((req, res) => {
    res.writeHead(200, {'content-type': 'application/x-ns-proxy-autoconfig'});
    res.end(pac);
  }).listen(pacPort, pacHostBind, () => {
    console.error(`[fabric-cell] PAC URL: http://${proxyHost}:${pacPort}/proxy.pac`);
    console.error(`[fabric-cell] Phone proxy: ${proxyHost}:${proxyPort}`);
  });
}

function localAddress() {
  const os = require('os');
  for (const list of Object.values(os.networkInterfaces())) {
    for (const n of list || []) if (n.family === 'IPv4' && !n.internal) return n.address;
  }
  return '127.0.0.1';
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

  if (cmd === 'internet' || cmd === 'proxy' || cmd === 'bandwidth') {
    const host = args[1] || '';
    const token = args[2] || process.env.FABRIC_SHARE_TOKEN || '';
    const opts = { listen: '127.0.0.1:1080', pac: '', phone: false };
    for (let i = 3; i < args.length; i++) {
      if ((args[i] === '--listen' || args[i] === '-l') && args[i+1]) { opts.listen = args[++i]; continue; }
      if (args[i] === '--pac' && args[i+1]) { opts.pac = args[++i]; continue; }
      if (args[i] === '--phone' || args[i] === '--share') { opts.phone = true; opts.listen = '0.0.0.0:1080'; continue; }
      console.error('[fabric-cell] Unknown internet flag: ' + args[i]);
      process.exit(1);
    }
    if (!host || !token) {
      console.error('[fabric-cell] Usage: fabric-cell internet <core-host:port> <share-token> [--listen 127.0.0.1:1080] [--phone]');
      process.exit(1);
    }
    console.error('[fabric-cell] Starting internet client → ' + host);
    startInternetClient(host, token, opts);
    return;
  }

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
