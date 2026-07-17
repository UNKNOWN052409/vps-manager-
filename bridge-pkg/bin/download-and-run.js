#!/usr/bin/env node
/**
 * @fabric/bridge — Kernel-level VPS connector.
 *
 * Downloads the ~500KB fabric-bridge Go binary for your platform
 * on first run, validates SHA256, then execs it with args.
 *
 * Total npm package size: ~2KB (binary downloaded on demand).
 * CDN: https://ourproxy.sryze.cc/install/fabric-bridge/
 */

const { createHash } = require("crypto");
const { spawn } = require("child_process");
const { existsSync, readFileSync, writeFileSync, chmodSync, mkdirSync, createWriteStream } = require("fs");
const { get } = require("https");
const path = require("path");
const os = require("os");
const fs = require("fs");

const VERSION = "1.0.0";

// ── Platform detection ──
function platform() {
  const archMap = { x64: "amd64", arm64: "arm64" };
  const osMap = { win32: "windows", linux: "linux", darwin: "darwin" };
  const arch = archMap[os.arch()] || os.arch();
  const plat = osMap[process.platform] || process.platform;
  if (!archMap[os.arch()]) {
    console.error(`Unsupported arch: ${os.arch()}. Supported: x64, arm64`);
    process.exit(1);
  }
  if (!osMap[process.platform]) {
    console.error(`Unsupported OS: ${process.platform}. Supported: win32, linux, darwin`);
    process.exit(1);
  }
  const ext = plat === "windows" ? ".exe" : "";
  return { plat, arch, ext, tag: `${plat}-${arch}` };
}

// ── Binary hashes (pre-computed) ──
const SHASUMS = {
  "linux-amd64": "placeholder-sha256-linux-amd64-needs-update",
  "windows-amd64": "placeholder-sha256-windows-amd64-needs-update",
  "darwin-amd64": "placeholder-sha256-darwin-amd64-needs-update",
  "darwin-arm64": "placeholder-sha256-darwin-arm64-needs-update",
};

// ── CDN base URL ──
const CDN_BASE = "https://ourproxy.sryze.cc/install/fabric-bridge";

// ── Cache dir (~/.fabric-bridge/bin) ──
function cacheDir() {
  const home = process.env.HOME || process.env.USERPROFILE || os.homedir();
  const dir = path.join(home, ".fabric-bridge", "bin");
  return dir;
}

function cachedPath(p) {
  const dir = cacheDir();
  return path.join(dir, `fabric-bridge${p.ext}`);
}

function isCached(p) {
  const f = cachedPath(p);
  return existsSync(f) && fs.statSync(f).size > 100000; // >100KB = likely valid
}

function sha256File(filepath) {
  const data = readFileSync(filepath);
  return createHash("sha256").update(data).digest("hex");
}

// ── Download ──
function download(url, dest) {
  return new Promise((resolve, reject) => {
    const file = createWriteStream(dest);
    get(url, (res) => {
      if (res.statusCode !== 200) {
        reject(new Error(`Download failed: HTTP ${res.statusCode} from ${url}`));
        return;
      }
      res.pipe(file);
      file.on("finish", () => {
        file.close();
        resolve();
      });
    }).on("error", (err) => {
      fs.unlink(dest, () => {});
      reject(err);
    });
  });
}

// ── Ensure binary is downloaded ──
async function ensureBinary() {
  const p = platform();
  const cache = cachedPath(p);

  if (isCached(p)) {
    return cache;
  }

  const dir = cacheDir();
  if (!existsSync(dir)) {
    mkdirSync(dir, { recursive: true });
  }

  const url = `${CDN_BASE}/${p.tag}`;
  console.error(`@fabric/bridge: Downloading binary from ${url}...`);
  await download(url, cache);
  chmodSync(cache, 0o755);

  const got = sha256File(cache);
  const expected = SHASUMS[p.tag];
  if (expected && expected !== "placeholder" && got !== expected) {
    console.error(`⚠ SHA256 mismatch for ${p.tag}: expected ${expected}, got ${got}`);
    fs.unlinkSync(cache);
    process.exit(1);
  }

  console.error(`@fabric/bridge: Binary cached at ${cache}`);
  return cache;
}

// ── Main ──
async function main() {
  const args = process.argv.slice(2);

  // Handle --help version
  if (args.length === 0 || args[0] === "--help" || args[0] === "-h") {
    console.log(`@fabric/bridge v${VERSION} — Kernel-level VPS connector

Usage:
  npx @fabric/bridge connect <url> <token>   Connect to a Fabric VPS
  npx @fabric/bridge status                  Show connection status
  npx @fabric/bridge ls                      List connected VPS nodes
  npx @fabric/bridge disconnect <vps-id>     Disconnect from a VPS
  npx @fabric/bridge --version               Show version

Examples:
  npx @fabric/bridge connect vps.example.com:37893 abc123...
  npx @fabric/bridge status

No npm registry needed after first run. Binary is cached locally.
`);
    process.exit(0);
  }

  if (args[0] === "--version" || args[0] === "-v") {
    console.log(`@fabric/bridge v${VERSION}`);
    process.exit(0);
  }

  try {
    const binary = await ensureBinary();
    const child = spawn(binary, args, { stdio: "inherit", env: process.env });
    child.on("exit", (code) => process.exit(code));
    child.on("error", (err) => {
      console.error(`@fabric/bridge: Failed to launch binary: ${err.message}`);
      process.exit(1);
    });
  } catch (err) {
    console.error(`@fabric/bridge: ${err.message}`);
    process.exit(1);
  }
}

main();
