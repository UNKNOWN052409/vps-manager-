#!/usr/bin/env node
'use strict';
// R35 deterministic fixtures. No real child binary or public network is used.
const fs = require('fs');
const fsp = fs.promises;
const path = require('path');
const os = require('os');
const vm = require('vm');
const crypto = require('crypto');
const { EventEmitter } = require('events');
const { PassThrough, Writable } = require('stream');
const assert = require('assert/strict');
const root = path.resolve(__dirname, '../..');
const raw = path.join(root, 'audit/reality/raw/download35');
const targets = ['bridge-pkg/bin/download-and-run.js', 'transfer/bin/download-and-run.js'];
const digest = data => crypto.createHash('sha256').update(data).digest('hex');
const good = Buffer.from('abc');
const pin = 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad';
const poison = Buffer.alloc(100100, 'X');
class Exit extends Error { constructor(code) { super('exit ' + code); this.code = code; } }

async function harness(source, options = {}) {
  const home = await fsp.mkdtemp(path.join(os.tmpdir(), 'download35-'));
  const proc = new EventEmitter();
  proc.env = { HOME: home, ...(options.pin === null ? {} : { FABRIC_BRIDGE_SHA256: options.pin || pin }) };
  proc.argv = ['node', 'launcher', ...(options.args || ['status'])];
  proc.platform = options.platform || 'linux';
  proc.exitCode = null;
  proc.exit = code => { proc.exitCode = code; throw new Exit(code); };
  const logs = [], requests = [], spawned = [], streams = [], timers = new Set();
  let published = false, sawPartial = false, activeRequests = 0;
  const later = (fn, ms = 1) => { const id = setTimeout(() => { timers.delete(id); fn(); }, ms); timers.add(id); return id; };
  const clear = id => { timers.delete(id); clearTimeout(id); };
  const legacy = path.join(home, '.fabric-bridge/bin/fabric-bridge' + (proc.platform === 'win32' ? '.exe' : ''));
  const tag = ({ linux: 'linux', darwin: 'darwin', win32: 'windows' }[proc.platform] || proc.platform) + '-' + (options.arch === 'arm64' ? 'arm64' : 'amd64');
  const cache = path.join(home, '.fabric-bridge/bin/1.0.0', tag, (options.pin || pin).toLowerCase(), 'fabric-bridge' + (proc.platform === 'win32' ? '.exe' : ''));
  const seed = async (file, data) => { await fsp.mkdir(path.dirname(file), { recursive: true }); await fsp.writeFile(file, data, { mode: 0o700 }); };
  if (options.cached) { await seed(legacy, options.cached); await seed(cache, options.cached); }
  if (options.otherVersion) await seed(cache.replace('/1.0.0/', '/0.9.0/'), poison);
  if (options.otherPlatform) await seed(cache.replace(tag, 'darwin-arm64'), poison);
  const realPromises = Object.create(fsp);
  realPromises.rename = async (from, to) => {
    if (options.renameError) throw Object.assign(new Error('fixture rename denied'), { code: 'EACCES' });
    if (!options.allowUnverifiedPublish) assert.equal(digest(await fsp.readFile(from)), pin, 'only verified bytes may be published');
    assert.equal(path.dirname(path.dirname(from)), path.dirname(to), 'same-filesystem staging');
    assert.equal((await fsp.stat(from)).mode & 0o777, 0o500, 'executable only after verification');
    if (options.beforeRename) await options.beforeRename({ from, to });
    await fsp.rename(from, to); published = true;
    if (options.interruptAfterRename) proc.emit('SIGTERM');
    if (options.tamperAfterRename) { await fsp.chmod(to, 0o700); await fsp.writeFile(to, poison); }
  };
  realPromises.unlink = async filename => {
    if (options.cleanupError && filename.endsWith('binary.part')) throw Object.assign(new Error('fixture cleanup denied'), { code: 'EACCES' });
    return fsp.unlink(filename);
  };
  realPromises.rmdir = async directory => {
    if (options.rmdirError) throw Object.assign(new Error('fixture directory cleanup denied'), { code: 'EACCES' });
    return fsp.rmdir(directory);
  };
  const fakeFs = Object.create(fs);
  Object.defineProperty(fakeFs, 'promises', { value: realPromises });
  fakeFs.createWriteStream = (file, config) => {
    if (file === cache || file === legacy) sawPartial = true;
    const stream = options.writeError ? new Writable({ write(chunk, encoding, callback) { callback(Object.assign(new Error('fixture disk full'), { code: 'ENOSPC' })); } }) : fs.createWriteStream(file, config); streams.push(stream);
    return stream;
  };
  const https = { get(value, config, callback) {
    if (typeof config === 'function') { callback = config; config = {}; }
    const url = String(value); requests.push({ url, signal: !!config.signal, unsafeTLS: config.rejectUnauthorized === false });
    const req = new EventEmitter(); let response; let stopped = false;
    activeRequests++;
    req.setTimeout = (ms, handler) => { assert.ok(ms > 0 && ms <= 10000); if (options.idle) later(handler, 10); return req; };
    req.destroy = error => { if (!stopped) { stopped = true; activeRequests--; response?.destroy(error); later(() => req.emit('error', error || new Error('destroyed'))); } return req; };
    const abort = () => req.destroy(Object.assign(new Error('fixture aborted'), { name: 'AbortError' }));
    config.signal?.addEventListener('abort', abort, { once: true });
    req.once('error', () => config.signal?.removeEventListener('abort', abort));
    later(() => {
      if (stopped) return;
      if (config.signal?.aborted) { abort(); return; }
      const route = options.route ? options.route(url, requests.length) : (url.endsWith('.sha256') ? { error: 'checksum unavailable' } : { body: good });
      if (route.error) { req.destroy(new Error(route.error)); return; }
      if (route.connectHang) return;
      response = new PassThrough(); response.statusCode = route.status || 200;
      response.headers = route.headers || {}; response.complete = false;
      response.on('error', () => {});
      response.once('close', () => { if (!stopped) { activeRequests--; stopped = true; } config.signal?.removeEventListener('abort', abort); });
      callback(response);
      if (options.interrupt) later(() => proc.emit(options.interrupt), 5);
      if (route.hang) return;
      later(() => {
        if (response.destroyed) return;
        if (route.streamError) { response.destroy(new Error('fixture body reset')); return; }
        response.complete = !route.incomplete;
        response.end(route.body === undefined ? good : route.body);
      });
    });
    return req;
  } };
  const child = new EventEmitter();
  const modules = { crypto, child_process: { spawn(file, args, config) { spawned.push({ file, args, config, sha256: digest(fs.readFileSync(file)) }); return child; } }, fs: fakeFs, https, path, os: { arch: () => options.arch || 'x64', homedir: () => home }, stream: require('stream'), 'stream/promises': require('stream/promises') };
  const context = { require(name) { if (!(name in modules)) throw new Error('unexpected require: ' + name); return modules[name]; }, process: proc, console: { log: x => logs.push(String(x)), error: x => logs.push(String(x)) }, URL, AbortController, Buffer, setTimeout: (fn, ms) => later(fn, options.fastDeadline && ms === 30000 ? 25 : ms), clearTimeout: clear };
  const code = source.replace(/\bmain\(\);\s*$/, '') + '\n;({main, ensureBinary, platform, cachedPath, verifyBinary: typeof verifyBinary === "function" ? verifyBinary : null});';
  const api = vm.runInNewContext(code, context, { timeout: 1000, filename: 'R35-launcher.js' });
  let failure;
  async function run() {
    let watchdog;
    try { await Promise.race([options.concurrent ? Promise.all([api.main(), api.main()]) : api.main(), new Promise((_, reject) => { watchdog = later(() => reject(new Error('fixture watchdog: launcher did not settle')), 2000); })]); }
    catch (err) { failure = err; }
    finally { clear(watchdog); }
    return { spawned, requests, logs, exitCode: proc.exitCode, error: failure?.message, published, sawPartial, activeRequests, cache, legacy, home };
  }
  async function close() {
    for (const id of timers) clearTimeout(id); timers.clear();
    await Promise.all(streams.map(stream => new Promise(resolve => { if (stream.closed) return resolve(); stream.once('close', resolve); stream.destroy(); })));
    // Remove exactly this mkdtemp fixture root, never user or repository paths.
    assert.equal(path.dirname(home), os.tmpdir()); assert.ok(path.basename(home).startsWith('download35-'));
    await fsp.rm(home, { recursive: true, force: true });
    assert.equal(fs.existsSync(home), false, 'fixture cleanup must succeed');
  }
  return { run, close, api, child, proc, seed, cache, legacy, home, requests, spawned, get published() { return published; } };
}

const shard = Number(process.argv[4] || 0);
const shardCount = Number(process.argv[5] || 1);
if (!Number.isInteger(shard) || !Number.isInteger(shardCount) || shard < 0 || shard >= shardCount || shardCount > 20) throw new Error('invalid shard');
const results = [];
async function check(name, source, options, verify, meta = {}) {
  const h = await harness(source, options);
  let result, observation;
  try { observation = await h.run(); await verify(observation, h); result = { name, pass: true, observation: { spawned: observation.spawned.length, requests: observation.requests.map(x => x.url), exitCode: observation.exitCode, error: observation.error, logs: observation.logs, published: observation.published, directFinalWrite: observation.sawPartial } }; }
  catch (error) { result = { name, pass: false, error: error.stack, observation: observation ? { logs: observation.logs, exitCode: observation.exitCode, error: observation.error, spawned: observation.spawned.length, requests: observation.requests.map(x => x.url) } : null }; }
  finally { try { await h.close(); } catch (error) { result = { ...(result || { name }), pass: false, cleanupError: error.stack }; } }
  results.push({ ...meta, ...result });
  return result;
}
function refused(r) { assert.equal(r.spawned.length, 0, 'untrusted bytes must never spawn'); assert.equal(r.exitCode, 1, 'failure must be nonzero'); assert.doesNotMatch(r.error || '', /watchdog/); }
function launched(r) { assert.equal(r.spawned.length, 1); assert.equal(r.spawned[0].sha256, pin); assert.ok(r.requests.every(x => !x.unsafeTLS)); }
const security = [
  ['poisoned-cache', { cached: poison, route: () => ({ error: 'offline fixture' }) }, refused],
  ['missing-pin', { pin: null, cached: poison }, r => { refused(r); assert.equal(r.requests.length, 0); }],
  ['checksum-unavailable', { route: url => url.endsWith('.sha256') ? { error: 'checksum offline' } : { body: poison } }, refused],
  ['mutable-cdn-self-attestation', { route: url => url.endsWith('.sha256') ? { body: Buffer.from(digest(poison)) } : { body: poison } }, refused],
  ['direct-final-write', { route: () => ({ body: poison, incomplete: true }) }, r => { refused(r); assert.equal(r.sawPartial, false); }],
  ['connection-deadline', { fastDeadline: true, route: () => ({ connectHang: true }) }, refused]
];

async function causal(target, source) {
  const pre = fs.readFileSync(path.join(raw, 'preimages', target.replaceAll('/', '__')), 'utf8');
  for (const [name, options, verify] of security) {
    const old = await check(name, pre, options, verify, { target, revision: 'original', expectedPass: false });
    const current = await check(name, source, options, verify, { target, revision: 'candidate', expectedPass: true });
    if (old.pass || !current.pass) process.exitCode = 1;
  }
}

async function robustness(target, source) {
  const cases = [
    ['verified-download', {}, async (r, h) => { launched(r); assert.equal(r.published, true); assert.equal(r.sawPartial, false); assert.equal(r.requests.length, 1); assert.equal(r.spawned[0].file, h.cache); assert.equal(fs.existsSync(h.legacy), false); assert.deepEqual(fs.readdirSync(path.dirname(h.cache)), ['fabric-bridge']); }],
    ['verified-cache-offline', { cached: good, route: () => ({ error: 'offline' }) }, r => { launched(r); assert.equal(r.requests.length, 0); }],
    ['cache-rehash-after-tamper', { cached: poison }, r => { launched(r); assert.equal(r.published, true); }],
    ['uppercase-pin', { pin: pin.toUpperCase() }, launched],
    ['malformed-pin', { pin: pin + ' file' }, r => { refused(r); assert.equal(r.requests.length, 0); }],
    ['trailing-newline-pin', { pin: pin + '\n' }, r => { refused(r); assert.equal(r.requests.length, 0); }],
    ['wrong-pin', { pin: '0'.repeat(64) }, refused],
    ['old-version-not-reused', { otherVersion: true }, r => { launched(r); assert.equal(r.requests.length, 1); }],
    ['other-platform-not-reused', { otherPlatform: true }, r => { launched(r); assert.equal(r.requests.length, 1); }],
    ['windows-arm64-key', { platform: 'win32', arch: 'arm64' }, r => { launched(r); assert.match(r.spawned[0].file, /1\.0\.0[/\\]windows-arm64[/\\][a-f0-9]{64}[/\\]fabric-bridge\.exe$/); }],
    ['unsupported-platform', { platform: 'freebsd' }, refused],
    ['https-redirect', { route: (url, n) => n === 1 ? { status: 302, headers: { location: 'https://fixture.invalid/binary' } } : { body: good } }, r => { launched(r); assert.equal(r.requests.length, 2); }],
    ['relative-redirect', { route: (url, n) => n === 1 ? { status: 307, headers: { location: '/relative-binary' } } : { body: good } }, launched],
    ['http-downgrade-refused', { route: () => ({ status: 302, headers: { location: 'http://fixture.invalid/unsafe' } }) }, r => { refused(r); assert.equal(r.requests.length, 1); }],
    ['redirect-credentials-refused', { route: () => ({ status: 302, headers: { location: 'https://operator:secret@fixture.invalid/binary' } }) }, refused],
    ['redirect-loop-bounded', { route: () => ({ status: 302, headers: { location: '/loop' } }) }, r => { refused(r); assert.equal(r.requests.length, 4); }],
    ['missing-location', { route: () => ({ status: 302 }) }, refused],
    ['http-error-cleanup', { route: () => ({ status: 503 }) }, async (r, h) => { refused(r); assert.deepEqual(fs.readdirSync(path.dirname(h.cache)), []); }],
    ['tls-error-no-fallback', { route: () => ({ error: 'CERT_HAS_EXPIRED' }) }, r => { refused(r); assert.equal(r.requests.length, 1); }],
    ['declared-size-limit', { route: () => ({ headers: { 'content-length': String(64 * 1024 * 1024 + 1) } }) }, refused],
    ['streaming-size-limit', { route: () => ({ body: Buffer.alloc(64 * 1024 * 1024 + 1) }) }, refused],
    ['concurrent-downloads', { concurrent: true }, (r, h) => { assert.equal(r.spawned.length, 2); assert.ok(r.spawned.every(x => x.sha256 === pin)); assert.equal(r.sawPartial, false); assert.equal(r.requests.length, 2); assert.deepEqual(fs.readdirSync(path.dirname(h.cache)), ['fabric-bridge']); }],
    ['malformed-length', { route: () => ({ headers: { 'content-length': 'abc' } }) }, refused],
    ['truncated-response', { route: () => ({ body: good, incomplete: true }) }, refused],
    ['wrong-content-length', { route: () => ({ body: good, headers: { 'content-length': '5' } }) }, refused],
    ['empty-body', { route: () => ({ body: Buffer.alloc(0) }) }, refused],
    ['response-error', { route: () => ({ streamError: true }) }, refused],
    ['idle-timeout', { idle: true, route: () => ({ hang: true }) }, refused],
    ['total-body-deadline', { fastDeadline: true, route: () => ({ hang: true }) }, refused],
    ['disk-error', { writeError: true }, r => { refused(r); assert.match(r.logs.join('\n'), /fixture disk full/); }],
    ['atomic-rename-error-preserves-old', { cached: poison, renameError: true }, async (r, h) => { refused(r); assert.deepEqual(await fsp.readFile(h.cache), poison); assert.deepEqual(fs.readdirSync(path.dirname(h.cache)), ['fabric-bridge']); }],
    ['cleanup-error-reported', { cleanupError: true, route: () => ({ body: poison }) }, r => { refused(r); assert.match(r.logs.join('\n'), /cleanup failed.*cleanup denied/); }],
    ['directory-cleanup-error-reported', { rmdirError: true }, r => { refused(r); assert.match(r.logs.join('\n'), /cleanup failed/); }],
    ['sigterm-aborts-and-cleans', { interrupt: 'SIGTERM', route: () => ({ hang: true }) }, async (r, h) => { refused(r); assert.deepEqual(fs.readdirSync(path.dirname(h.cache)), []); assert.equal(h.proc.listenerCount('SIGTERM'), 0); }],
    ['sigint-aborts-and-cleans', { interrupt: 'SIGINT', route: () => ({ hang: true }) }, refused],
    ['signal-at-publication-refused', { interruptAfterRename: true }, r => { refused(r); assert.equal(r.published, true); assert.match(r.logs.join('\n'), /Download interrupted/); }],
    ['reverify-published-path', { tamperAfterRename: true }, r => { refused(r); assert.match(r.logs.join('\n'), /SHA256 mismatch before execution/); }],
    ['no-partial-observer', { beforeRename: async ({ from, to }) => { assert.equal(fs.existsSync(to), false); assert.equal(digest(await fsp.readFile(from)), pin); } }, launched],
    ['child-spawn-error', {}, (r, h) => { launched(r); try { h.child.emit('error', new Error('fixture spawn denied')); } catch (err) { assert.ok(err instanceof Exit); } assert.equal(h.proc.exitCode, 1); }],
    ['child-signal-nonzero', {}, (r, h) => { launched(r); try { h.child.emit('exit', null, 'SIGTERM'); } catch (err) { assert.ok(err instanceof Exit); } assert.equal(h.proc.exitCode, 143); }]
  ];
  for (const [caseIndex, [name, options, verify]] of cases.entries()) {
    if (caseIndex % shardCount !== shard) continue;
    const result = await check(name, source, options, verify, { target, revision: 'candidate', expectedPass: true });
    if (!result.pass) process.exitCode = 1;
  }
}
async function controls(target, source) {
  // Independent test controls: unsafe variants must be caught by behavior,
  // while a fixed known SHA vector establishes the fixture's expected bytes.
  assert.equal(digest(good), pin);
  const mutants = [
    ['control-cache-verification-bypassed', source.replace('if (await verifyBinary(cache, expected)) return cache;', 'return cache;').replace('if (!(await verifyBinary(binary, expected)))', 'if (false)'), { cached: poison }, refused],
    ['control-pin-verification-bypassed', source.replace('if (!(await verifyBinary(temporary, expected)))', 'if (false)').replace('if (!(await verifyBinary(binary, expected)))', 'if (false)'), { route: () => ({ body: poison }), allowUnverifiedPublish: true }, refused],
    ['control-https-policy-bypassed', source.replace('url.protocol !== "https:"', 'false'), { route: (url, n) => n === 1 ? { status: 302, headers: { location: 'http://fixture.invalid/unsafe' } } : { body: good } }, refused]
  ];
  for (const [name, mutant, options, verify] of mutants) {
    const result = await check(name, mutant, options, verify, { target, revision: 'negative-control', expectedPass: false });
    if (result.pass) process.exitCode = 1;
  }
}
(async () => {
  const mode = process.argv[2] || 'all';
  const index = process.argv[3] === undefined ? null : Number(process.argv[3]);
  const selected = index === null ? targets : [targets[index]];
  for (const target of selected) {
    if (!target) throw new Error('invalid target index');
    const source = fs.readFileSync(path.join(root, target), 'utf8');
    if (mode === 'causal' || mode === 'all') await causal(target, source);
    if (mode === 'robustness' || mode === 'all') await robustness(target, source);
    if (mode === 'controls' || mode === 'all') await controls(target, source);
  }
  if (!['causal', 'robustness', 'controls', 'all'].includes(mode)) throw new Error('invalid mode');
  const summary = { schema: 1, mode, shard, shardCount, targetIndex: index, sourceBinding: selected.map(target => ({ target, sha256: digest(fs.readFileSync(path.join(root, target))) })), fixtureSha256: digest(fs.readFileSync(__filename)), environment: { node: process.version, platform: process.platform, arch: process.arch, cpusAllowed: process.env.R35_CPU_BOUND || 'caller controlled' }, fixture: { publicNetwork: false, realBinaryExec: false, knownSha256: pin }, passedExpectations: results.filter(r => r.pass === r.expectedPass).length, unexpected: results.filter(r => r.pass !== r.expectedPass).length, results };
  fs.mkdirSync(path.join(raw, 'results'), { recursive: true });
  const output = path.join(raw, 'results', mode + '-' + (index === null ? 'both' : index) + '-shard' + shard + '.json');
  fs.writeFileSync(output, JSON.stringify(summary, null, 2) + '\n');
  console.log('R35_RECEIPT_JSON:' + JSON.stringify({ ...summary, output: path.relative(root, output) }));
  if (summary.unexpected) process.exitCode = 1;
})().catch(error => { console.error(error.stack); process.exitCode = 1; });
