'use strict';

// Execute the shipped functions against isolated files and request fixtures.
// This is a regression contract, not evidence of a live Core or TLS handshake.
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const vm = require('node:vm');
const { EventEmitter } = require('node:events');
const { builtinModules } = require('node:module');

const builtins = new Set(builtinModules.map(name => name.replace(/^node:/, '')));

function loadFunctions(filename, directory, environment, dependencies, names) {
  const fixtureModule = { exports: {} };
  const fixtureRequire = name => {
    const plain = name.replace(/^node:/, '');
    if (Object.prototype.hasOwnProperty.call(dependencies, plain)) return dependencies[plain];
    if (!builtins.has(plain)) throw new Error('Unexpected packaged dependency: ' + name);
    return require(name);
  };
  const context = vm.createContext({
    require: fixtureRequire,
    module: fixtureModule,
    exports: fixtureModule.exports,
    __filename: path.join(directory, path.basename(filename)),
    __dirname: directory,
    process: {
      env: environment, platform: 'linux', arch: 'x64', pid: process.pid, argv: ['node', filename],
      nextTick: process.nextTick.bind(process),
      exit: code => { throw new Error('Unexpected packaged exit: ' + code); },
    },
    console: { log() {}, error() {}, warn() {} },
    Buffer, URL, AbortController, setTimeout, clearTimeout, setInterval, clearInterval,
  });
  vm.runInContext(fs.readFileSync(filename, 'utf8') + '\nmodule.exports = {' + names.join(',') + '};',
    context, { filename, timeout: 1000 });
  return fixtureModule.exports;
}

async function checkPackagedCLI(baseDir) {
  const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'fabric-source-contract-'));
  try {
    const packageDir = path.join(temporary, 'fabric-cell');
    const binDir = path.join(packageDir, 'bin');
    fs.mkdirSync(binDir, { recursive: true });
    const environment = { FABRIC_STATE_DIR: path.join(temporary, 'state') };
    const chmods = [];
    const fixtureFS = Object.create(fs);
    fixtureFS.chmodSync = (filename, mode) => {
      chmods.push({ filename, mode });
      fs.chmodSync(filename, mode);
    };
    const noNetwork = { get() { throw new Error('External network is forbidden in offline check D'); } };
    const installer = loadFunctions(path.join(baseDir, 'packages/fabric-cell/install.js'), packageDir,
      environment, { fs: fixtureFS, https: noNetwork }, ['binName', 'ensureBinary']);
    const cached = path.join(binDir, installer.binName('fabric-sentry'));
    const binary = Buffer.alloc(128, 1);
    binary.set([0x7f, 0x45, 0x4c, 0x46]);
    environment.FABRIC_SHA256 = crypto.createHash('sha256').update(binary).digest('hex');
    fs.writeFileSync(cached, binary, { mode: 0o600 });
    assert.equal(await installer.ensureBinary('fabric-sentry', 0), cached,
      'A verified cached binary must be reused');
    assert(chmods.some(call => call.filename === cached && call.mode === 0o755),
      'A verified cached binary must be made executable');
    assert.deepEqual(fs.readFileSync(cached), binary, 'Cache reuse must preserve the verified bytes');
    if (process.platform !== 'win32') assert.equal(fs.statSync(cached).mode & 0o777, 0o755);

    chmods.length = 0;
    environment.FABRIC_SHA256 = '0'.repeat(64);
    await assert.rejects(() => installer.ensureBinary('fabric-sentry', 0),
      'A cache whose bytes disagree with the independent digest must not be accepted');
    assert.equal(chmods.length, 0, 'An unverified cache must not be made executable');
    environment.FABRIC_SHA256 = crypto.createHash('sha256').update(binary).digest('hex');

    const requests = [];
    let reply = {};
    const transport = kind => ({
      get(options, callback) {
        requests.push({ kind, options });
        const request = new EventEmitter();
        request.destroy = () => {};
        const current = reply;
        process.nextTick(() => {
          if (current.error) { request.emit('error', new Error(current.error)); return; }
          const response = new EventEmitter();
          response.statusCode = current.status === undefined ? 200 : current.status;
          response.destroy = () => response.emit('aborted');
          callback(response);
          response.emit('data', current.body === undefined ? '{"status":"ok","nexus_id":"fixture-core"}' : current.body);
          response.emit('end');
        });
        return request;
      },
    });
    const cli = loadFunctions(path.join(baseDir, 'packages/fabric-cell/bin/fabric-cell.js'), binDir,
      environment, {
        '../install': installer, fs: fixtureFS, http: transport('http'), https: transport('https'),
        net: {}, tls: {}, child_process: { spawn() { throw new Error('Native execution is forbidden in offline check D'); } },
      }, ['resolveCore', 'tryHealth']);

    for (const [address, hostname, port, secure] of [
      ['ourproxy.sryze.cc', 'ourproxy.sryze.cc', 443, true],
      ['https://ourproxy.sryze.cc', 'ourproxy.sryze.cc', 443, true],
      ['https://example.invalid:8443', 'example.invalid', 8443, true],
      ['http://127.0.0.1:9090', '127.0.0.1', 9090, false],
    ]) {
      const resolved = cli.resolveCore(address);
      assert.equal(resolved.h, hostname, 'Core hostname: ' + address);
      assert.equal(resolved.p, port, 'Core port: ' + address);
      assert.equal(resolved.tls, secure, 'Core TLS selection: ' + address);
      assert.equal(await cli.tryHealth(address, { expectedId: 'fixture-core' }), true,
        'A successful matching health response must be accepted');
      const request = requests.at(-1);
      assert.equal(request.kind, secure ? 'https' : 'http');
      assert.equal(request.options.hostname, hostname);
      assert.equal(request.options.port, port);
      assert.equal(request.options.path, '/health');
      if (secure) {
        assert.equal(request.options.servername, hostname);
        assert.equal(request.options.rejectUnauthorized, true, 'Packaged health must verify TLS certificates');
      }
    }

    const caFile = path.join(temporary, 'fixture-ca.pem');
    fs.writeFileSync(caFile, 'offline CA option fixture');
    assert.equal(await cli.tryHealth('ourproxy.sryze.cc', { caFile, local: true }), true);
    const localRequest = requests.at(-1).options;
    assert.equal(localRequest.hostname, '127.0.0.1');
    assert.equal(localRequest.servername, 'ourproxy.sryze.cc');
    assert.equal(String(localRequest.ca), 'offline CA option fixture');
    assert.equal(localRequest.rejectUnauthorized, true);

    for (const failure of [
      { status: 503 }, { body: '{' }, { body: '{"status":"bad"}' },
      { body: '{"status":"ok","nexus_id":"different-core"}' }, { error: 'certificate rejected' },
    ]) {
      reply = failure;
      assert.equal(await cli.tryHealth('ourproxy.sryze.cc', { expectedId: 'fixture-core' }), false,
        'Failed, malformed or mismatched health must not count as reachable');
    }
    return 'Offline fixtures: verified cache reuse/chmod; digest rejection; HTTPS/HTTP resolution; strict TLS/CA and health failure handling (no live resource proof)';
  } finally {
    fs.rmSync(temporary, { recursive: true, force: true });
  }
}

module.exports = { checkPackagedCLI };
