#!/usr/bin/env node
/**
 * Fabric Status — check what's running
 */
const { execSync } = require('child_process');
const os = require('os');
const fs = require('fs');
const path = require('path');

console.log('╔════════════════════════════════════════╗');
console.log('║  Fabric Service Status                ║');
console.log('╚════════════════════════════════════════╝');
console.log('');

// Check ports
const checks = [
  { port: 9090, name: 'Nexus Core' },
  { port: 9091, name: 'Nexus (alt)' },
  { port: 1080, name: 'Bandwidth Proxy' },
  { port: 1081, name: 'PAC server' },
  { port: 3128, name: 'HTTP Proxy' },
];

for (const check of checks) {
  try {
    let found = false;
    if (os.platform() === 'win32') {
      const out = execSync(`netstat -ano | findstr ":${check.port} "`, { encoding: 'utf8', stdio: ['pipe','pipe','pipe'] });
      found = out.includes('LISTENING');
    } else {
      const out = execSync(`ss -tlnp | grep ":${check.port} "`, { encoding: 'utf8', stdio: ['pipe','pipe','pipe'] });
      found = out.trim().length > 0;
    }
    console.log(`  ${found ? '✅' : '❌'} Port ${check.port} — ${check.name}`);
  } catch(e) {
    console.log(`  ❌ Port ${check.port} — ${check.name} (not detected)`);
  }
}

// Check token
const tokenPath = path.join(os.homedir(), '.fabric', 'token');
try {
  const token = fs.readFileSync(tokenPath, 'utf-8').trim();
  console.log(`  ✅ Fabric Token: ${token.slice(0, 16)}...`);
} catch(e) {
  console.log(`  ❌ No fabric token found`);
}

// Check .fabric state
const stateDir = path.join(os.homedir(), '.fabric');
try {
  const dirs = fs.readdirSync(stateDir);
  const coreDirs = dirs.filter(d => d.startsWith('nexus-') || d.startsWith('fault-') || d.startsWith('final-'));
  if (coreDirs.length > 0) {
    console.log(`  ✅ Core state: ${coreDirs.length} directory(ies)`);
    for (const d of coreDirs.slice(0, 5)) {
      const passiveFile = path.join(stateDir, 'core', d, 'passive-state.json');
      if (fs.existsSync(passiveFile)) {
        try {
          const state = JSON.parse(fs.readFileSync(passiveFile, 'utf-8'));
          const count = state.nodes ? state.nodes.length : 0;
          console.log(`     └─ ${d}: ${count} nodes`);
        } catch(e) { console.log(`     └─ ${d}: (passive state exists)`); }
      }
    }
  } else {
    console.log(`  ⚠️  Core state directory found but no nexus dirs yet`);
    console.log(`     Files: ${dirs.join(', ')}`);
  }
} catch(e) {
  console.log(`  ❌ No .fabric state directory`);
}

console.log('');
