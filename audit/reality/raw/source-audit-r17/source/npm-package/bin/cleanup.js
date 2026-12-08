#!/usr/bin/env node
// Cleanup script for preuninstall
const fs = require('fs');
const path = require('path');

const BIN_DIR = path.join(__dirname, '..');
const files = fs.readdirSync(BIN_DIR).filter(f => 
  f.endsWith('.exe') || 
  f.startsWith('nexus-') || 
  f.startsWith('sentry-') || 
  f.startsWith('omega-')
);

for (const f of files) {
  try {
    fs.unlinkSync(path.join(BIN_DIR, f));
    console.log(`[fabric] Cleaned up: ${f}`);
  } catch (e) {}
}

console.log('[fabric] Uninstall complete.');
