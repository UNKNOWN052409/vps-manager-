'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

// Run the actual CLI and shared modules with a compiled, source-extracted Go
// resolver in the native binary slot. The fixture never connects to a server.
const root = path.resolve(__dirname, '..', '..');
const resolver = process.env.NPM42_RESOLVER;
assert.ok(resolver && fs.statSync(resolver).isFile(), 'NPM42_RESOLVER must be the extracted Go fixture');
const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'npm42-contract-'));
const bin = path.join(temporary, 'bin');
fs.mkdirSync(bin);
for (const name of ['fabric', 'artifacts', 'child', 'connect', 'server', 'agent', 'download']) {
  fs.copyFileSync(path.join(root, 'npm-package/bin', name + '.js'), path.join(bin, name + '.js'));
}
const native = path.join(bin, 'fabric-sentry-linux-amd64');
fs.copyFileSync(resolver, native);
fs.chmodSync(native, 0o755);
test.after(() => fs.rmSync(temporary, { recursive: true, force: true }));

function cleanEnv(extra = {}) {
  const env = { ...process.env };
  for (const key of Object.keys(env)) {
    if (/^(SENTRY_|NEXUS_|FABRIC_|NODE_OPTIONS$|NODE_PATH$)/.test(key)) delete env[key];
  }
  return { ...env, ...extra };
}

function invoke(command, destination, extra = {}, token = 'npm42-synthetic-token') {
  const argv = command === 'agent'
    ? ['agent', '--name', 'npm42-node', ...(destination === undefined ? [] : ['--server', destination]),
       ...(token === undefined ? [] : ['--token', token])]
    : ['connect-computer', destination, token, '--name', 'npm42-node', '--group', 'npm42-group'];
  const run = spawnSync(process.execPath, [path.join(bin, 'fabric.js'), ...argv],
    { env: cleanEnv(extra), encoding: 'utf8', timeout: 5000 });
  assert.ifError(run.error);
  assert.equal(run.signal, null);
  const line = run.stdout.split('\n').find(value => value.startsWith('NPM42_RESOLVED '));
  return { ...run, resolved: line ? JSON.parse(line.slice('NPM42_RESOLVED '.length)) : undefined };
}

test('native control ignores SENTRY_CORE_URL and defaults NEXUS_ADDR', () => {
  const run = spawnSync(resolver, [], { env: cleanEnv({ SENTRY_CORE_URL: 'https://ignored.invalid:8443/ws' }), encoding: 'utf8' });
  assert.equal(run.status, 0);
  const actual = JSON.parse(run.stdout.trim().slice('NPM42_RESOLVED '.length));
  assert.equal(actual.url, 'ws://localhost:9090/ws');
  assert.equal(actual.tlsInsecure, false);
});

const destinations = [
  ['https://mesh.invalid', 'wss://mesh.invalid:443/ws'],
  ['https://mesh.invalid:8443/ws', 'wss://mesh.invalid:8443/ws'],
  ['http://mesh.invalid:8080/ws', 'ws://mesh.invalid:8080/ws'],
  ['wss://mesh.invalid:9443/ws/', 'wss://mesh.invalid:9443/ws'],
  ['ws://mesh.invalid/', 'ws://mesh.invalid:80/ws'],
  ['http://mesh.invalid', 'ws://mesh.invalid:80/ws'],
  ['mesh.invalid', 'ws://mesh.invalid:9090/ws'],
  ['mesh.invalid:9191', 'ws://mesh.invalid:9191/ws'],
  ['mesh.invalid:443', 'wss://mesh.invalid:443/ws'],
  ['https://[2001:db8::42]:8443/ws', 'wss://[2001:db8::42]:8443/ws'],
  ['[::1]:9191', 'ws://[::1]:9191/ws'],
  ['ws://mesh.invalid:443/ws', 'ws://mesh.invalid:443/ws'],
];
for (const command of ['agent', 'connect-computer']) {
  for (const [input, expected] of destinations) {
    test(`${command}: native resolver receives ${input}`, () => {
      const run = invoke(command, input, { NEXUS_ADDR: 'stale.invalid:7777', SENTRY_WS_SCHEME: 'ws' });
      assert.equal(run.status, 0, run.stderr);
      // Raw addresses preserve an explicit inherited scheme, as native does.
      const target = input === 'mesh.invalid:443' ? 'ws://mesh.invalid:443/ws' : expected;
      assert.equal(run.resolved?.url, target);
      assert.equal(run.resolved?.legacy, input);
      assert.equal(run.resolved?.token, 'npm42-synthetic-token');
      assert.equal(run.resolved?.tlsInsecure, false);
      assert.equal(run.resolved?.node, 'npm42-node');
      assert.deepEqual(run.resolved?.args, []);
      if (command === 'connect-computer') {
        assert.equal(run.resolved?.group, 'npm42-group');
        assert.equal(run.resolved?.storage, 'true');
        assert.match(run.resolved?.offering, /^type=cpu,cpu=\d+,ram=\d+$/);
      }
    });
  }
  test(`${command}: raw 443 retains native WSS default`, () => {
    const run = invoke(command, 'mesh.invalid:443');
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.resolved?.url, 'wss://mesh.invalid:443/ws');
  });
  test(`${command}: raw address preserves explicit inherited WSS`, () => {
    const run = invoke(command, 'mesh.invalid:9443', { SENTRY_WS_SCHEME: 'wss' });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.resolved?.url, 'wss://mesh.invalid:9443/ws');
  });
  test(`${command}: explicit HTTP overrides inherited WSS`, () => {
    const run = invoke(command, 'http://mesh.invalid:443/ws', { SENTRY_WS_SCHEME: 'wss' });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.resolved?.url, 'ws://mesh.invalid:443/ws');
  });
  for (const [env, insecure] of [
    [{ FABRIC_TLS_INSECURE: '1' }, true],
    [{ SENTRY_TLS_INSECURE: '1', FABRIC_TLS_INSECURE: '0' }, true],
    [{ SENTRY_TLS_INSECURE: '0', FABRIC_TLS_INSECURE: '1' }, false],
  ]) {
    test(`${command}: native TLS verification selection ${JSON.stringify(env)}`, () => {
      const run = invoke(command, 'https://mesh.invalid:8443/ws', env);
      assert.equal(run.status, 0, run.stderr);
      assert.equal(run.resolved?.url, 'wss://mesh.invalid:8443/ws');
      assert.equal(run.resolved?.tlsInsecure, insecure);
    });
  }
  for (const invalid of ['https://mesh.invalid/custom', 'wss://mesh.invalid/ws?token=synthetic',
    'https://mesh.invalid/#fragment', 'https://user:synthetic@mesh.invalid/ws',
    'ftp://mesh.invalid', 'mesh.invalid:0', 'mesh.invalid:65536', 'mesh.invalid:abc',
    'https://mesh.invalid:99999999999999999999', 'mesh.invalid\n', 'https:///ws']) {
    test(`${command}: refuses unsupported destination ${JSON.stringify(invalid)}`, () => {
      const run = invoke(command, invalid);
      assert.equal(run.status, 1, run.stderr);
      assert.equal(run.resolved, undefined, 'invalid destination must not launch the native child');
      assert.match(run.stderr, /destination/i);
    });
  }
}
test('agent: default server remains localhost:9090', () => {
  const run = invoke('agent', undefined);
  assert.equal(run.status, 0, run.stderr);
  assert.equal(run.resolved?.url, 'ws://localhost:9090/ws');
});
test('agent: environment token is preserved without a token flag', () => {
  // Call directly to omit --token rather than invoke()'s synthetic default.
  const run = spawnSync(process.execPath, [path.join(bin, 'fabric.js'), 'agent', '--name', 'npm42-node',
    '--server', 'https://mesh.invalid:8443/ws'],
    { env: cleanEnv({ NEXUS_AUTH_TOKEN: 'npm42-env-token' }), encoding: 'utf8', timeout: 5000 });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  const line = run.stdout.split('\n').find(value => value.startsWith('NPM42_RESOLVED '));
  assert.equal(JSON.parse(line.slice('NPM42_RESOLVED '.length)).token, 'npm42-env-token');
});
