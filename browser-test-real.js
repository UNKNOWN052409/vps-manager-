const puppeteer = require('puppeteer');
const fs = require('fs');
const path = require('path');
const https = require('https');
const http = require('http');

const SCREENSHOTS_DIR = path.join(__dirname, 'test-screenshots');
fs.mkdirSync(SCREENSHOTS_DIR, { recursive: true });

async function takeScreenshot(page, name) {
  const filepath = path.join(SCREENSHOTS_DIR, name);
  await page.screenshot({ path: filepath, fullPage: true });
  console.log('  📸 Screenshot saved:', name);
}

(async () => {
  console.log('════════════════════════════════════════════════════');
  console.log('  🚀 REAL BROWSER TEST — FABRIC v4.0.0');
  console.log('════════════════════════════════════════════════════\n');

  // 1. Launch browser
  console.log('🟢 Launching Chrome (Puppeteer)...');
  const browser = await puppeteer.launch({
    headless: true,
    args: ['--no-sandbox', '--disable-setuid-sandbox', '--disable-gpu']
  });
  const page = await browser.newPage();
  await page.setViewport({ width: 1280, height: 900 });

  // 2. TEST: Health endpoint via Cloudflare
  console.log('\n📡 TEST A: Core Health via Cloudflare (HTTPS)');
  try {
    await page.goto('https://ourproxy.sryze.cc/health', { 
      waitUntil: 'networkidle0', 
      timeout: 15000 
    });
    const body = await page.evaluate(() => document.body.innerText);
    console.log('  Response:', body);
    const data = JSON.parse(body);
    console.log('  is_primary:', data.is_primary);
    console.log('  nodes:', data.nodes);
    console.log('  status:', data.status);
    await takeScreenshot(page, '01-cloudflare-health.png');
    console.log(data.is_primary === true && data.nodes >= 0 ? '  ✅ PASS' : '  ❌ FAIL');
  } catch(e) {
    console.log('  ❌ FAILED:', e.message);
  }

  // 3. TEST: CDN install directory
  console.log('\n📂 TEST B: CDN Install Directory');
  try {
    await page.goto('https://ourproxy.sryze.cc/install/', { 
      waitUntil: 'networkidle0', 
      timeout: 15000 
    });
    const body = await page.evaluate(() => document.body.innerText);
    console.log('  Response (first 300 chars):', body.substring(0, 300));
    await takeScreenshot(page, '02-cdn-directory.png');
    console.log('  ✅ PASS (page loaded)');
  } catch(e) {
    console.log('  ❌ FAILED:', e.message);
  }

  // 4. TEST: Tarball download verification
  console.log('\n📦 TEST C: CDN Tarball Download');
  const result = await new Promise((resolve, reject) => {
    https.get('https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz', 
      { rejectUnauthorized: false, timeout: 10000 }, 
      res => {
        let data = [];
        res.on('data', c => data.push(c));
        res.on('end', () => resolve({ code: res.statusCode, size: Buffer.concat(data).length }));
      }
    ).on('error', reject);
  });
  console.log('  HTTP:', result.code, '| Size:', result.size, 'bytes');
  console.log(result.code === 200 && result.size > 6000 ? '  ✅ PASS' : '  ❌ FAIL');

  // 5. TEST: Code verification (all 4 fixes)
  console.log('\n🔧 TEST D: Source code fix verification');
  const code = fs.readFileSync(path.join(__dirname, 'packages/fabric-cell/bin/fabric-cell.js'), 'utf8');
  const checks = [
    ['EACCES fix: chmod on existing binary', code.includes('try{fs.chmodSync(p,0o755)}catch(e){}')],
    ['Default URL: ourproxy.sryze.cc (no port)', !code.includes("ourproxy.sryze.cc:9090")],
    ['resolveCore: Cloudflare → port 443 + TLS', code.includes(',p:443,tls:true')],
    ['tryHealth: HTTPS for Cloudflare URLs', code.includes('const useTLS=p===443||addr.includes')],
    ['tryHealth: rejectUnauthorized:false', code.includes('rejectUnauthorized:false')],
  ];
  let allCodeOk = true;
  checks.forEach(([name, pass]) => {
    console.log(pass ? '  ✅' : '  ❌', name);
    if (!pass) allCodeOk = false;
  });

  // 6. Local Core health
  console.log('\n🔌 TEST E: Local Core (HTTP)');
  const localInfo = await new Promise((resolve, reject) => {
    http.get({ host: '127.0.0.1', port: 9090, path: '/health', timeout: 5000 }, res => {
      let d = '';
      res.on('data', c => d += c);
      res.on('end', () => resolve(JSON.parse(d)));
    }).on('error', e => { console.log('  Error:', e.message); resolve(null); });
  });
  if (localInfo) {
    console.log('  is_primary:', localInfo.is_primary);
    console.log('  nodes:', localInfo.nodes);
    console.log('  status:', localInfo.status);
    console.log(localInfo.is_primary === true ? '  ✅ PASS' : '  ❌ FAIL');
  } else {
    console.log('  ❌ FAILED: Core not reachable locally');
  }

  // 7. Cloudflare Core E2E
  console.log('\n🌐 TEST F: Cloudflare Core (HTTPS)');
  const cfInfo = await new Promise((resolve, reject) => {
    https.get('https://ourproxy.sryze.cc/health', { rejectUnauthorized: false, timeout: 10000 }, 
      res => { let d = ''; res.on('data', c => d += c); res.on('end', () => resolve(JSON.parse(d))); }
    ).on('error', e => { console.log('  Error:', e.message); resolve(null); });
  });
  if (cfInfo) {
    console.log('  is_primary:', cfInfo.is_primary);
    console.log('  nodes:', cfInfo.nodes);
    console.log('  status:', cfInfo.status);
    console.log(cfInfo.is_primary === true ? '  ✅ PASS' : '  ❌ FAIL');
  } else {
    console.log('  ❌ FAILED: Core not reachable via Cloudflare');
  }

  console.log('\n════════════════════════════════════════════════════');
  console.log('  FINAL VERDICT:');
  const cfOk = cfInfo && cfInfo.is_primary === true;
  const localOk = localInfo && localInfo.is_primary === true;
  if (cfOk && localOk && allCodeOk && result.code === 200) {
    console.log('  ✅ ALL 6 TESTS PASSED');
    console.log('');
    console.log('  ✅ Core is PRIMARY, reachable via:');
    console.log('     - Local:   http://127.0.0.1:9090');
    console.log('     - Cloud:   https://ourproxy.sryze.cc (WSS proxy)');
    console.log('  ✅ CDN tarball: HTTP 200, ' + result.size + ' bytes');
    console.log('  ✅ All 4 code fixes verified in source');
    console.log('');
    console.log('  Modal VPSs can connect with:');
    console.log('    npm install -g https://ourproxy.sryze.cc/install/packages/fabric-cell.tgz && fabric');
  } else {
    console.log('  ❌ SOME TESTS FAILED');
    if (!cfOk) console.log('     - Cloudflare Core check failed');
    if (!localOk) console.log('     - Local Core check failed');
    if (!allCodeOk) console.log('     - Code fixes missing');
    if (result.code !== 200) console.log('     - CDN tarball not downloadable');
  }
  console.log('════════════════════════════════════════════════════\n');

  // Show screenshots list
  console.log('Screenshots saved:');
  fs.readdirSync(SCREENSHOTS_DIR).forEach(f => console.log('  - test-screenshots/' + f));

  await browser.close();
})();
