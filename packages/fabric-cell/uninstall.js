#!/usr/bin/env node
/**
 * Fabric Cell — postuninstall hook.
 * Removes downloaded sentry binaries.
 */
const path = require('path');
const fs = require('fs');

const BIN_DIR = path.join(__dirname, 'bin');

if (fs.existsSync(BIN_DIR)) {
  const files = fs.readdirSync(BIN_DIR);
  for (const f of files) {
    const fp = path.join(BIN_DIR, f);
    try { fs.unlinkSync(fp); } catch (_) {}
  }
  try { fs.rmdirSync(BIN_DIR); } catch (_) {}
  console.error(`[fabric-cell] Removed binaries from ${BIN_DIR}`);
}
