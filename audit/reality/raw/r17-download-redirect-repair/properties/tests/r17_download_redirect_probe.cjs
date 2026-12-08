'use strict';
// Owned regression harness: evaluates each exact full script in a VM, suppressing
// only its CLI/postinstall entry point. No installer or external CDN is invoked.
const assert = require('assert').strict;
const crypto = require('crypto');
const fs = require('fs');
const fsp = require('fs').promises;
const http = require('http');
const os = require('os');
const path = require('path');
const vm = require('vm');
const {createRequire} = require('module');
const [sourceRelative, scenario] = process.argv.slice(2);
const sourcePath = path.resolve(sourceRelative);
const original = fs.readFileSync(sourcePath, 'utf8');
const digest = crypto.createHash('sha256').update(Buffer.from(original)).digest('hex');
let evaluated = original;
let suppressedEntry;
if (sourceRelative.endsWith('/install.js')) {
  const entry = '\ninstall();\n';
  assert.equal(original.split(entry).length - 1, 1, 'one exact postinstall footer');
  assert.ok(original.endsWith(entry), 'postinstall footer must be terminal');
  evaluated = original.slice(0, -entry.length) + '\n';
  suppressedEntry = 'terminal install(); only';
} else {
  assert.ok(original.includes('if(require.main===module)main();'));
  suppressedEntry = 'require.main differs from VM module';
}
const context = {
  require: createRequire(sourcePath), module: {exports: {}}, exports: {},
  __filename: sourcePath, __dirname: path.dirname(sourcePath), process,
  URL, Buffer, console, setTimeout, clearTimeout, setInterval, clearInterval
};
vm.runInNewContext(evaluated + '\n;globalThis.__r17Download = dl;\n', context,
                   {filename: sourcePath, timeout: 1000});
const download = context.__r17Download;
assert.equal(typeof download, 'function');
const helperHash = crypto.createHash('sha256').update(download.toString()).digest('hex');
console.error('R17_HELPER_READY ' + JSON.stringify({source: sourceRelative,
  sha256: digest, helper_sha256: helperHash, scenario, suppressed_entry: suppressedEntry}));
const payload = Buffer.from('r17 bounded redirect regression payload\n'.repeat(1024));
const oldBytes = Buffer.from('existing destination must survive a rejected download\n');
const requests = [];
const sockets = new Set();
let origin;
const statuses = [301, 302, 303, 307, 308];
const server = http.createServer((req, res) => {
  requests.push(req.url);
  if (req.url === '/asset') {
    res.writeHead(200, {'Content-Length': payload.length});
    res.write(payload.subarray(0, 37));
    setImmediate(() => res.end(payload.subarray(37)));
  } else if (req.url === '/absolute') {
    res.writeHead(302, {Location: origin + '/asset'}); res.end('redirect body');
  } else if (req.url === '/relative/start') {
    res.writeHead(302, {Location: '../asset'}); res.end('redirect body');
  } else if (/^\/chain\/[0-4]$/.test(req.url)) {
    const index = Number(req.url.split('/').pop());
    res.writeHead(statuses[index], {Location: index === 4 ? '../asset' : './' + (index + 1)});
    res.end('redirect body');
  } else if (req.url === '/scheme-relative') {
    res.writeHead(302, {Location: origin.replace('http:', '') + '/asset'}); res.end();
  } else if (req.url === '/loop') {
    res.writeHead(302, {Location: origin + '/loop'}); res.end();
  } else if (req.url === '/redirect-fail') {
    res.writeHead(302, {Location: origin + '/missing'}); res.end();
  } else if (req.url === '/truncated') {
    res.writeHead(200, {'Content-Length': payload.length + 4096});
    res.write(payload.subarray(0, 97));
    setTimeout(() => res.destroy(), 10);
  } else if (req.url === '/no-location') {
    res.writeHead(302); res.end('no redirect target');
  } else if (req.url === '/unsupported') {
    res.writeHead(302, {Location: 'file:///r17-regression-must-not-open'}); res.end();
  } else {
    res.writeHead(404); res.end('missing fixture');
  }
});
server.on('connection', socket => {sockets.add(socket); socket.on('close', () => sockets.delete(socket));});
(async () => {
  const temporary = await fsp.mkdtemp(path.join(os.tmpdir(), 'r17-download-property-'));
  const destination = path.join(temporary, 'retained-artifact.bin');
  let result;
  try {
    await new Promise((resolve, reject) => {server.once('error', reject); server.listen(0, '127.0.0.1', resolve);});
    origin = 'http://127.0.0.1:' + server.address().port;
    await fsp.writeFile(destination, oldBytes);
    const successes = {
      direct_success: '/asset', absolute_redirect: '/absolute',
      relative_redirect: '/relative/start', mixed_redirect_chain: '/chain/0',
      scheme_relative_redirect: '/scheme-relative'
    };
    const failures = {
      redirect_loop_rejected: ['/loop', /redirect/i],
      redirect_http_error_preserves_existing: ['/redirect-fail', /HTTP 404/],
      truncated_body_preserves_existing: ['/truncated', /aborted|premature|reset/i],
      direct_http_error_preserves_existing: ['/missing', /HTTP 404/],
      missing_location_rejected: ['/no-location', /HTTP 302/],
      unsupported_redirect_protocol_rejected: ['/unsupported', /protocol/i]
    };
    let observedError = null;
    if (Object.prototype.hasOwnProperty.call(successes, scenario)) {
      await download(origin + successes[scenario], destination);
      assert.deepEqual(await fsp.readFile(destination), payload, 'final payload replaces old file exactly');
      assert.equal(requests.filter(x => x === '/asset').length, 1);
      if (scenario === 'mixed_redirect_chain') assert.deepEqual(requests,
        ['/chain/0', '/chain/1', '/chain/2', '/chain/3', '/chain/4', '/asset']);
    } else if (scenario === 'write_error_rejects_and_cleans') {
      const missingParent = path.join(temporary, 'missing-parent', 'artifact.bin');
      await assert.rejects(download(origin + '/asset', missingParent), error => {
        observedError = String(error.message); return error.code === 'ENOENT';
      });
      assert.deepEqual(await fsp.readFile(destination), oldBytes);
      assert.equal(fs.existsSync(path.dirname(missingParent)), false);
    } else {
      assert.ok(Object.prototype.hasOwnProperty.call(failures, scenario), 'selected scenario exists');
      const [route, expected] = failures[scenario];
      await assert.rejects(download(origin + route, destination), error => {
        observedError = String(error.message); return expected.test(observedError);
      });
      assert.deepEqual(await fsp.readFile(destination), oldBytes, 'existing artifact survives rejection');
      if (scenario === 'redirect_loop_rejected') assert.equal(requests.length, 11, 'ten redirects, then refusal');
      if (scenario === 'redirect_http_error_preserves_existing') assert.deepEqual(requests, ['/redirect-fail', '/missing']);
    }
    assert.deepEqual((await fsp.readdir(temporary)).sort(), ['retained-artifact.bin'], 'no temporary download survives settlement');
    assert.equal(crypto.createHash('sha256').update(await fsp.readFile(sourcePath)).digest('hex'), digest);
    result = {schema: 1, scenario, source: sourceRelative, source_sha256: digest,
      helper_sha256: helperHash, suppressed_entry: suppressedEntry, status: 'PASS',
      requests, output_sha256: crypto.createHash('sha256').update(await fsp.readFile(destination)).digest('hex'),
      rejected_error: observedError, scope: 'exact helper in full-script VM; loopback HTTP only'};
  } finally {
    for (const socket of sockets) socket.destroy();
    await new Promise(resolve => server.close(resolve));
    await fsp.rm(temporary, {recursive: true, force: true});
  }
  console.log('R17_PROPERTY_PASS ' + JSON.stringify(result));
})().catch(error => {console.error(error.stack || error); process.exitCode = 1;});
