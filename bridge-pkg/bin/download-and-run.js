#!/usr/bin/env node
/**
 * @fabric/bridge: a pinned, on-demand native launcher.
 * Set FABRIC_BRIDGE_SHA256 to an independently trusted SHA-256 of the
 * VERSION/platform artifact before running commands. No network response,
 * including a checksum from the binary CDN, establishes this trust.
 */
const { createHash } = require("crypto");
const { spawn } = require("child_process");
const fs = require("fs");
const { get } = require("https");
const { Transform } = require("stream");
const { pipeline } = require("stream/promises");
const path = require("path");
const os = require("os");

const VERSION = "1.0.0";
const CDN_BASE = "https://ourproxy.sryze.cc/install/fabric-bridge";
const MAX_BYTES = 64 * 1024 * 1024;
const MAX_REDIRECTS = 3;
const IDLE_TIMEOUT_MS = 10_000;
const TOTAL_TIMEOUT_MS = 30_000;

function platform() {
  const arch = { x64: "amd64", arm64: "arm64" }[os.arch()];
  const plat = { win32: "windows", linux: "linux", darwin: "darwin" }[process.platform];
  if (!arch || !plat) throw new Error("Unsupported platform: " + process.platform + "/" + os.arch());
  return { plat, arch, ext: plat === "windows" ? ".exe" : "", tag: plat + "-" + arch };
}

function expectedSha256() {
  // Capture once per invocation; never fall back to a mutable .sha256 URL.
  const pin = process.env.FABRIC_BRIDGE_SHA256;
  if (typeof pin !== "string" || pin.length !== 64 || !/^[a-f0-9]{64}$/i.test(pin)) {
    throw new Error("Set FABRIC_BRIDGE_SHA256 to an independently trusted 64-hex SHA-256 for v" + VERSION + " and this platform; refusing unverified execution.");
  }
  return pin.toLowerCase();
}

function cachedPath(p, expected) {
  const home = process.env.HOME || process.env.USERPROFILE || os.homedir();
  return path.join(home, ".fabric-bridge", "bin", VERSION, p.tag, expected, "fabric-bridge" + p.ext);
}

async function verifyBinary(filename, expected) {
  // O_NOFOLLOW protects the last component on supporting hosts. The cache
  // and its parents must remain under the operator's control.
  const handle = await fs.promises.open(filename, fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW || 0));
  try {
    const stat = await handle.stat();
    if (!stat.isFile() || stat.size === 0 || stat.size > MAX_BYTES) return false;
    const hash = createHash("sha256");
    let bytes = 0;
    for await (const chunk of handle.createReadStream({ autoClose: false })) {
      bytes += chunk.length;
      if (bytes > MAX_BYTES) return false;
      hash.update(chunk);
    }
    return bytes === stat.size && hash.digest("hex") === expected;
  } finally {
    await handle.close();
  }
}

function secureUrl(value, base) {
  const url = new URL(value, base);
  if (url.protocol !== "https:" || url.username || url.password) {
    throw new Error("Download and redirect URLs must use HTTPS without credentials");
  }
  return url;
}

function requestResponse(url, signal) {
  return new Promise((resolve, reject) => {
    // Keep Node's normal certificate/hostname validation and connection errors.
    const request = get(url, { signal }, resolve);
    request.setTimeout(IDLE_TIMEOUT_MS, () => request.destroy(new Error("Download idle timeout")));
    request.on("error", reject);
  });
}

async function download(url, dest, signal) {
  const controller = new AbortController();
  const abort = () => controller.abort();
  signal.addEventListener("abort", abort, { once: true });
  if (signal.aborted) abort();
  // One deadline covers DNS, connection, every redirect, and the body.
  const timer = setTimeout(() => controller.abort(), TOTAL_TIMEOUT_MS);
  try {
    let current = secureUrl(url);
    for (let redirects = 0; ; redirects++) {
      const response = await requestResponse(current, controller.signal);
      if ([301, 302, 303, 307, 308].includes(response.statusCode)) {
        const location = response.headers.location;
        response.destroy();
        if (!location || redirects >= MAX_REDIRECTS) throw new Error("Download redirect limit or missing Location");
        current = secureUrl(location, current);
        continue;
      }
      if (response.statusCode !== 200) {
        response.destroy();
        throw new Error("Download failed: HTTP " + response.statusCode);
      }
      const declared = response.headers["content-length"];
      if (declared !== undefined && (!/^\d+$/.test(declared) || Number(declared) > MAX_BYTES)) {
        response.destroy();
        throw new Error("Invalid or oversized download Content-Length");
      }
      let received = 0;
      const limit = new Transform({
        transform(chunk, encoding, callback) {
          received += chunk.length;
          callback(received > MAX_BYTES ? new Error("Download exceeds byte limit") : null, chunk);
        }
      });
      await pipeline(response, limit, fs.createWriteStream(dest, { flags: "wx", mode: 0o600 }));
      if (!response.complete || received === 0 || (declared !== undefined && received !== Number(declared))) {
        throw new Error("Incomplete download");
      }
      return;
    }
  } finally {
    clearTimeout(timer);
    signal.removeEventListener("abort", abort);
  }
}

async function cleanupStage(stage, temporary) {
  try { await fs.promises.unlink(temporary); } catch (err) { if (err.code !== "ENOENT") throw err; }
  await fs.promises.rmdir(stage);
}

async function ensureBinary(p, expected) {
  const cache = cachedPath(p, expected);
  try {
    if (await verifyBinary(cache, expected)) return cache;
  } catch (err) {
    if (err.code !== "ENOENT") throw err;
  }
  const dir = path.dirname(cache);
  await fs.promises.mkdir(dir, { recursive: true, mode: 0o700 });
  // Unique private staging directory is on the final cache filesystem.
  const stage = await fs.promises.mkdtemp(path.join(dir, ".download-"));
  const temporary = path.join(stage, "binary.part");
  const controller = new AbortController();
  const interrupt = () => controller.abort();
  process.once("SIGINT", interrupt);
  process.once("SIGTERM", interrupt);
  let failure;
  try {
    await download(CDN_BASE + "/" + p.tag, temporary, controller.signal);
    if (!(await verifyBinary(temporary, expected))) throw new Error("SHA256 mismatch for " + p.tag);
    const handle = await fs.promises.open(temporary, fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW || 0));
    try { await handle.chmod(0o500); await handle.sync(); } finally { await handle.close(); }
    if (controller.signal.aborted) throw new Error("Download interrupted");
    // Never truncate/delete the old executable on a failed download or rename.
    await fs.promises.rename(temporary, cache);
  } catch (err) {
    failure = err;
  } finally {
    try {
      await cleanupStage(stage, temporary);
    } catch (err) {
      failure = new Error((failure ? failure.message + "; " : "") + "Download cleanup failed: " + err.message);
    }
    process.removeListener("SIGINT", interrupt);
    process.removeListener("SIGTERM", interrupt);
  }
  if (failure) throw failure;
  if (controller.signal.aborted) throw new Error("Download interrupted");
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

Required trust contract:
  FABRIC_BRIDGE_SHA256 must be an independently trusted 64-hex SHA-256
  for v${VERSION} and this platform. Cached bytes are verified on every run.
`);
    process.exit(0);
  }

  if (args[0] === "--version" || args[0] === "-v") {
    console.log(`@fabric/bridge v${VERSION}`);
    process.exit(0);
  }

  try {
    const p = platform();
    const expected = expectedSha256();
    const binary = await ensureBinary(p, expected);
    if (!(await verifyBinary(binary, expected))) throw new Error("SHA256 mismatch before execution");
    const child = spawn(binary, args, { stdio: "inherit", env: process.env });
    child.on("exit", (code, signal) => process.exit(code === null ? (signal === "SIGINT" ? 130 : signal === "SIGTERM" ? 143 : 1) : code));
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
