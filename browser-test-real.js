'use strict';

const fs = require('fs');
const path = require('path');
const https = require('https');
const http = require('http');

function requireCondition(condition, message) {
  if (!condition) throw new Error(message);
}

// Bound the whole request as well as socket inactivity. A timeout must reject,
// and JSON parsing stays in the awaited check rather than an event callback.
function readResponse(transport, address, options, timeoutMs, collectBody) {
  return new Promise((resolve, reject) => {
    let request;
    let settled = false;
    const finish = (error, result) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (error) reject(error);
      else resolve(result);
    };
    const abort = error => {
      finish(error);
      if (request) request.destroy(error);
    };
    const timer = setTimeout(() => abort(new Error('Request timed out')), timeoutMs);
    try {
      request = transport.get(address, { ...options, timeout: timeoutMs }, response => {
        const chunks = [];
        let size = 0;
        response.on('data', chunk => {
          if (settled) return;
          const bytes = Buffer.from(chunk);
          size += bytes.length;
          if (collectBody && size > 1024 * 1024) {
            abort(new Error('Health response exceeds 1 MiB'));
            return;
          }
          if (collectBody) chunks.push(bytes);
        });
        response.on('end', () => finish(null, {
          code: response.statusCode,
          size,
          text: collectBody ? Buffer.concat(chunks).toString('utf8') : '',
        }));
        response.on('error', error => finish(error));
        response.on('aborted', () => finish(new Error('Response aborted')));
        response.on('close', () => {
          if (!response.complete) finish(new Error('Response closed before completion'));
        });
      });
      request.on('error', error => finish(error));
      request.on('timeout', () => abort(new Error('Request timed out')));
    } catch (error) {
      finish(error);
    }
  });
}

async function runSmokeTests(options = {}) {
  let browserDriver = options.puppeteer;
  const fileSystem = options.fs || fs;
  const httpTransport = options.http || http;
  const httpsTransport = options.https || https;
  const baseDir = options.baseDir || __dirname;
  const logger = options.logger || console;
  const screenshotsDir = path.join(baseDir, 'test-screenshots');
  const results = [];
  let browser;
  let page;
  let setupError;
  let cleanupError = null;

  const check = async (id, name, action) => {
    logger.log('\nTEST ' + id + ': ' + name);
    let result;
    try {
      const details = await action();
      result = { id, name, passed: true, details };
    } catch (error) {
      result = { id, name, passed: false, details: String(error.message || error) };
    }
    results.push(result);
    logger.log('  ' + (result.passed ? 'PASS: ' : 'FAIL: ') + result.details);
  };
  const screenshot = async name => {
    const filename = path.join(screenshotsDir, name);
    fileSystem.rmSync(filename, { force: true });
    await page.screenshot({ path: filename, fullPage: true });
    const artifact = fileSystem.statSync(filename);
    requireCondition(artifact.isFile() && artifact.size > 0, 'Screenshot missing or empty: ' + name);
    logger.log('  Screenshot saved: ' + name);
  };
  const navigate = async url => {
    requireCondition(!setupError, 'Browser setup failed: ' + setupError);
    const response = await page.goto(url, { waitUntil: 'networkidle0', timeout: 15000 });
    requireCondition(response && response.ok(), 'Navigation failed HTTP status: ' + (response ? response.status() : 'no response'));
    return page.evaluate(() => document.body.innerText);
  };
  const primaryHealth = async (transport, address, requestOptions, timeoutMs) => {
    const response = await readResponse(transport, address, requestOptions, timeoutMs, true);
    requireCondition(response.code === 200, 'Health HTTP status: ' + response.code);
    const info = JSON.parse(response.text);
    requireCondition(info && info.is_primary === true, 'Core is not PRIMARY');
    return 'HTTP 200; core is PRIMARY';
  };

  logger.log('REAL BROWSER SMOKE — six required checks');
  try {
    try {
      if (!browserDriver) browserDriver = require('puppeteer');
      fileSystem.mkdirSync(screenshotsDir, { recursive: true });
      browser = await browserDriver.launch({
        headless: true,
        args: ['--no-sandbox', '--disable-setuid-sandbox', '--disable-gpu'],
      });
      page = await browser.newPage();
      await page.setViewport({ width: 1280, height: 900 });
    } catch (error) {
      setupError = String(error.message || error);
    }

    await check('A', 'Core Health via Cloudflare (browser HTTPS)', async () => {
      const body = await navigate('https://ourproxy.sryze.cc/health');
      const data = JSON.parse(body);
      requireCondition(data && data.is_primary === true && Number.isInteger(data.nodes) && data.nodes >= 0,
        'Expected PRIMARY health with a nonnegative integer node count');
      await screenshot('01-cloudflare-health.png');
      return 'Successful navigation; PRIMARY; nodes=' + data.nodes;
    });

    await check('B', 'CDN Install Directory (browser HTTPS)', async () => {
      await navigate('https://ourproxy.sryze.cc/install/');
      await screenshot('02-cdn-directory.png');
      return 'Successful navigation and screenshot';
    });

    await check('C', 'CDN Tarball Download', async () => {
      const response = await readResponse(httpsTransport,
        'https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz',
        { rejectUnauthorized: false }, 10000, false);
      requireCondition(response.code === 200 && response.size > 6000,
        'Expected HTTP 200 and more than 6000 bytes; got HTTP ' + response.code + ', ' + response.size + ' bytes');
      return 'HTTP 200; ' + response.size + ' bytes';
    });

    await check('D', 'Source regression markers (static inspection)', async () => {
      const code = fileSystem.readFileSync(path.join(baseDir, 'packages/fabric-cell/bin/fabric-cell.js'), 'utf8');
      const checks = [
        ['chmod on existing binary', code.includes('try{fs.chmodSync(p,0o755)}catch(e){}')],
        ['default Cloudflare URL without port 9090', !code.includes('ourproxy.sryze.cc:9090')],
        ['resolveCore uses port 443 and TLS', code.includes(',p:443,tls:true')],
        ['tryHealth uses HTTPS for Cloudflare', code.includes('const useTLS=p===443||addr.includes')],
        ['tryHealth TLS option marker', code.includes('rejectUnauthorized:false')],
      ];
      const missing = checks.filter(([, passed]) => !passed).map(([name]) => name);
      requireCondition(missing.length === 0, 'Missing source markers: ' + missing.join(', '));
      return 'All five source markers present (runtime behavior not asserted)';
    });

    await check('E', 'Local Core (HTTP)', () => primaryHealth(httpTransport,
      'http://127.0.0.1:9090/health', {}, 5000));

    await check('F', 'Cloudflare Core (HTTPS)', () => primaryHealth(httpsTransport,
      'https://ourproxy.sryze.cc/health', { rejectUnauthorized: false }, 10000));
  } finally {
    if (browser) {
      try {
        await browser.close();
      } catch (error) {
        cleanupError = String(error.message || error);
      }
    }
  }

  const passed = results.length === 6 && results.every(result => result.passed) && !cleanupError;
  logger.log('\nFINAL VERDICT:');
  logger.log(passed ? 'ALL 6 TESTS PASSED' : 'SOME TESTS FAILED');
  for (const result of results) {
    if (!result.passed) logger.log('  - TEST ' + result.id + ': ' + result.details);
  }
  if (cleanupError) logger.log('  - Browser cleanup failed: ' + cleanupError);
  return { passed, results, cleanupError };
}

module.exports = { runSmokeTests };

if (require.main === module) {
  runSmokeTests().then(report => {
    process.exitCode = report.passed ? 0 : 1;
  }).catch(error => {
    console.error('Browser smoke runner failed:', error.message || error);
    process.exitCode = 1;
  });
}
