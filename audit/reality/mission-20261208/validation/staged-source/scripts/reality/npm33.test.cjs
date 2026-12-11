'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { EventEmitter } = require('node:events');
const os = require('node:os');
const { spawnSync } = require('node:child_process');

const repository = path.resolve(__dirname, '..', '..');
const candidate = path.join(repository, 'npm-package', 'bin');
const source = process.env.NPM33_PREIMAGE === '1'
  ? path.join(repository, 'audit/reality/raw/npm33/preimage/npm-package/bin') : candidate;
const matrix = {
  'linux-x64': ['fabric-client-linux-amd64', 'fabric-server-linux-amd64', 'fabric-sentry-linux-amd64'],
  'linux-arm64': ['fabric-client-linux-arm64', 'fabric-server-linux-arm64', 'fabric-sentry-linux-arm64'],
  'darwin-x64': ['fabric-client-darwin-amd64', 'fabric-server-darwin-amd64', 'fabric-sentry-darwin-amd64'],
  'darwin-arm64': ['fabric-client-darwin-arm64', 'fabric-server-darwin-arm64', 'fabric-sentry-darwin-arm64'],
  'win32-x64': ['fabric-client-win32-x64.exe'],
};

// Cross-platform process and filesystem boundaries exist only in this test.
// Every CLI entry point executes its actual source, including shared modules.
function invoke({ key = 'linux-x64', args = [], entry = 'fabric.js', files, legacy = false, chmodError = false } = {}) {
  const [platform, arch] = key.split('-');
  const present = new Set(files || (matrix[key] || []).map(name => '/package/bin/' + name));
  if (legacy) for (const name of matrix[key] || []) present.add('/package/' + name);
  const logs = [], errors = [], children = [], modes = [];
  const proc = Object.assign(new EventEmitter(), {
    platform, arch, argv: ['/node', '/package/bin/' + entry, ...args], env: {}, execPath: '/node',
    exitCode: 0, exit(code = 0) { const error = new Error('fixture process exit'); error.fixtureExit = code; throw error; },
  });
  const missing = () => Object.assign(new Error('fixture file missing'), { code: 'ENOENT' });
  const fakeFs = {
    existsSync(target) { return present.has(target); },
    statSync(target) { if (!present.has(target)) throw missing(); return { isFile: () => true }; },
    chmodSync(target, mode) { if (chmodError) throw new Error('fixture chmod denied'); modes.push({ target, mode }); },
  };
  const fakeOs = { arch: () => arch, cpus: () => Array(4).fill({}), totalmem: () => 8 * 1024 ** 3,
    hostname: () => 'fixture-host', constants: os.constants };
  const cache = new Map();
  function load(name) {
    if (cache.has(name)) return cache.get(name).exports;
    let filename = path.join(source, name);
    if (!fs.existsSync(filename)) filename = path.join(candidate, name);
    const module = { exports: {} };
    cache.set(name, module);
    const sandbox = { module, exports: module.exports, process: proc, __dirname: '/package/bin',
      __filename: '/package/bin/' + name,
      console: { log: (...values) => logs.push(values.join(' ')), error: (...values) => errors.push(values.join(' ')) },
      require(id) {
        if (id === 'fs') return fakeFs;
        if (id === 'path') return path;
        if (id === 'os') return fakeOs;
        if (id === 'child_process') return { spawn(binary, argv, options) {
          const child = new EventEmitter(); child.kills = [];
          child.kill = signal => { child.kills.push(signal); return true; };
          children.push({ binary, argv, options, child }); return child;
        } };
        if (id.startsWith('./')) return load(id.slice(2) + (id.endsWith('.js') ? '' : '.js'));
        throw new Error('unexpected fixture import: ' + id);
      },
    };
    vm.runInNewContext(fs.readFileSync(filename, 'utf8'), sandbox, { filename, timeout: 2000 });
    return module.exports;
  }
  let exited;
  try { load(entry); } catch (error) {
    if (Object.hasOwn(error, 'fixtureExit')) exited = error.fixtureExit;
    else throw error;
  }
  return { proc, logs, errors, children, modes, exited, status: () => exited ?? proc.exitCode };
}

for (const [key, names] of Object.entries(matrix)) {
  test(`${key}: tunnel and pass-through use packaged client`, () => {
    for (const args of [['connect', 'worker', '--token', 'synthetic'], ['status']]) {
      const result = invoke({ key, args });
      assert.equal(result.children.length, 1, result.errors.join('\n'));
      assert.equal(result.children[0].binary, '/package/bin/' + names[0]);
      assert.equal(result.children[0].argv.join(','), args[0] === 'connect' ? 'tunnel,worker,--token,synthetic' : 'status');
    }
  });
  test(`${key}: postinstall checks exactly the packaged roles`, () => {
    const result = invoke({ key, entry: 'download.js' });
    assert.equal(result.status(), 0, result.errors.join('\n'));
    assert.equal(result.logs.filter(line => line.includes('present:')).length, names.length);
    assert.equal(result.modes.length, key.startsWith('win32') ? 0 : names.length);
  });
  if (names.length === 3) {
    test(`${key}: server resolves bin directory and preserves port`, () => {
      const result = invoke({ key, args: ['server', '--port', '2345'] });
      assert.equal(result.children.length, 1, result.errors.join('\n'));
      assert.equal(result.children[0].binary, '/package/bin/' + names[1]);
      assert.equal(result.children[0].argv.join(','), '--port,2345');
    });
    test(`${key}: agent resolves bin directory and preserves credentials`, () => {
      const result = invoke({ key, args: ['agent', '--name', 'node-a', '--server', 'https://fixture.invalid', '--token', 'synthetic'] });
      assert.equal(result.children.length, 1, result.errors.join('\n'));
      assert.equal(result.children[0].binary, '/package/bin/' + names[2]);
      assert.equal(result.children[0].options.env.NEXUS_AUTH_TOKEN, 'synthetic');
      assert.equal(result.children[0].options.env.SENTRY_CORE_URL, 'https://fixture.invalid');
    });
    test(`${key}: computer enrollment uses same agent without invented bandwidth`, () => {
      const result = invoke({ key, args: ['connect-computer', 'https://fixture.invalid', 'synthetic'] });
      assert.equal(result.children.length, 1, result.errors.join('\n'));
      assert.equal(result.children[0].binary, '/package/bin/' + names[2]);
      assert.equal(result.children[0].options.env.SENTRY_DISABLE_STORAGE, 'true');
      assert.doesNotMatch(result.children[0].options.env.SENTRY_OFFERING, /bw=|bandwidth=/);
    });
  }
}

test('missing packaged artifact makes presence command fail', () => {
  const result = invoke({ args: ['download'], files: [] });
  assert.equal(result.status(), 1);
  assert.equal(result.children.length, 0);
  assert.match(result.logs.join('\n'), /no download or repair/);
});
test('postinstall missing artifact fails without success announcement', () => {
  const result = invoke({ entry: 'download.js', files: [] });
  assert.equal(result.status(), 1);
  assert.doesNotMatch(result.logs.join('\n'), /Install complete|check complete/);
});
test('postinstall permission error is visible and fails', () => {
  const result = invoke({ entry: 'download.js', chmodError: true });
  assert.equal(result.status(), 1);
  assert.match(result.errors.join('\n'), /chmod denied/);
});
test('unsupported Windows arm64 is explicit failure', () => {
  for (const entry of ['download.js', 'fabric.js']) {
    const result = invoke({ key: 'win32-arm64', entry, args: ['download'] });
    assert.equal(result.status(), 1);
    assert.equal(result.children.length, 0);
  }
});
test('Windows client package does not invent server or agent support', () => {
  for (const args of [['server'], ['agent', '--token', 'synthetic']]) {
    const result = invoke({ key: 'win32-x64', args });
    assert.equal(result.status(), 1);
    assert.equal(result.children.length, 0);
  }
});
test('agent requires actual credentials even with a legacy artifact present', () => {
  const result = invoke({ args: ['agent'], legacy: true });
  assert.equal(result.status(), 1);
  assert.equal(result.children.length, 0);
});
test('native nonzero exit propagates', () => {
  const result = invoke({ args: ['status'] });
  result.children[0].child.emit('exit', 23, null);
  assert.equal(result.status(), 23);
});
test('native signal termination cannot become successful exit', () => {
  const result = invoke({ args: ['status'] });
  result.children[0].child.emit('exit', null, 'SIGTERM');
  assert.equal(result.status(), 143);
  assert.equal(result.proc.listenerCount('SIGTERM'), 0);
});
test('spawn failure becomes a nonzero terminal result', () => {
  const result = invoke({ args: ['status'] });
  result.children[0].child.emit('error', new Error('fixture exec denied'));
  assert.equal(result.status(), 1);
  assert.match(result.errors.join('\n'), /exec denied/);
  assert.equal(result.proc.listenerCount('SIGINT'), 0);
});
test('termination forwards once and removes forwarding after child exit', () => {
  const result = invoke({ args: ['status'] });
  result.proc.emit('SIGTERM');
  assert.equal(result.children[0].child.kills.join(','), 'SIGTERM');
  result.children[0].child.emit('exit', 0, null);
  assert.equal(result.proc.listenerCount('SIGTERM'), 0);
});
for (const command of ['connect', 'server', 'agent']) {
  test(`${command} shortcut preserves arguments and nonzero signal result`, () => {
    const result = invoke({ entry: command + '.js', args: ['one argument', '--flag'] });
    assert.equal(result.children.length, 1);
    assert.equal(result.children[0].binary, '/node');
    assert.equal(result.children[0].argv.join(','), '/package/bin/fabric.js,' + command + ',one argument,--flag');
    result.children[0].child.emit('exit', null, 'SIGINT');
    assert.equal(result.status(), 130);
  });
}

for (const [command, exit] of [['status', 23], ['server', 19], ['agent', 17]]) {
  test(`${command}: real child exit propagates through packaged files`, () => {
    const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'npm33-process-'));
    try {
      const bin = path.join(temporary, 'bin');
      fs.mkdirSync(bin);
      for (const name of ['fabric.js', 'artifacts.js', 'child.js', 'server.js', 'agent.js']) {
        let input = path.join(source, name);
        if (!fs.existsSync(input)) input = path.join(candidate, name);
        fs.copyFileSync(input, path.join(bin, name));
      }
      const names = matrix[process.platform + '-' + process.arch];
      assert.ok(names && names.length === 3, 'real process fixture requires supported Unix host');
      const native = names[command === 'status' ? 0 : command === 'server' ? 1 : 2];
      fs.writeFileSync(path.join(bin, native), '#!/bin/sh\nexit ' + exit + '\n', { mode: 0o755 });
      const args = command === 'agent' ? ['agent', '--token', 'synthetic'] : [command];
      const result = spawnSync(process.execPath, [path.join(bin, 'fabric.js'), ...args], {
        encoding: 'utf8', timeout: 5000, env: { ...process.env, NEXUS_AUTH_TOKEN: '' },
      });
      assert.ifError(result.error);
      assert.equal(result.status, exit, result.stdout + result.stderr);
      assert.equal(result.signal, null);
    } finally {
      fs.rmSync(temporary, { recursive: true, force: true });
    }
  });
}
