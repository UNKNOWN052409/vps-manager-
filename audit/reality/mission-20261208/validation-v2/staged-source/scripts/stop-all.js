#!/usr/bin/env node
/**
 * Fabric Stop All — kills all fabric processes gracefully
 */
const { execSync } = require('child_process');
const os = require('os');

const procs = ['fabric-sentry', 'fabric-server', 'node'];

console.log('╔════════════════════════════════════════╗');
console.log('║  Stopping all Fabric services...      ║');
console.log('╚════════════════════════════════════════╝');

for (const name of procs) {
  try {
    if (os.platform() === 'win32') {
      execSync(`taskkill /F /IM "${name}*" /T 2>nul`, { stdio: 'pipe' });
    } else {
      execSync(`pkill -f "${name}" 2>/dev/null`, { stdio: 'pipe' });
    }
    console.log(`  ✓ Killed ${name}*`);
  } catch (e) {
    // Ignore if none found
  }
}

// Also kill by port if tools available
try {
  const ports = ['9090','9091','1080','1081','8081'];
  for (const port of ports) {
    if (os.platform() === 'win32') {
      const result = execSync(`netstat -ano | findstr ":${port} "`, { encoding: 'utf8', stdio: ['pipe','pipe','pipe'] });
      const lines = result.trim().split('\n');
      for (const line of lines) {
        const parts = line.trim().split(/\s+/);
        const pid = parts[parts.length - 1];
        if (pid && pid !== '0') {
          try { execSync(`taskkill /F /PID ${pid} 2>nul`, { stdio: 'pipe' }); } catch(e) {}
        }
      }
    }
  }
} catch(e) {}

console.log('');
console.log('  ✅ All Fabric services stopped.');
