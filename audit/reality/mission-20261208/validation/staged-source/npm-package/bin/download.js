#!/usr/bin/env node
'use strict';

// Check package closure; this does not download or authenticate binaries.
const fs = require('fs');
const { artifacts, binaryPath, existingBinary } = require('./artifacts');
const entry = artifacts();
console.log(`[fabric] Platform: ${process.platform} ${process.arch}`);
if (!entry) {
  console.error('[fabric] Unsupported prebuilt platform; build from source for this OS/architecture.');
  process.exitCode = 1;
} else {
  for (const [role, name] of Object.entries(entry)) {
    const target = existingBinary(role);
    if (!target) {
      console.error(`[fabric] Missing ${role}: ${binaryPath(role)}`);
      process.exitCode = 1;
      continue;
    }
    try {
      if (process.platform !== 'win32') fs.chmodSync(target, 0o755);
      console.log(`[fabric] Packaged ${role} present: ${name}`);
    } catch (error) {
      console.error(`[fabric] Cannot prepare ${name}: ${error.message}`);
      process.exitCode = 1;
    }
  }
  if (!process.exitCode) console.log('[fabric] Package presence check complete. Run "fabric --help".');
}
