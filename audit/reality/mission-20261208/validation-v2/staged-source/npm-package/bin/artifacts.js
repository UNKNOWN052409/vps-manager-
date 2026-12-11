'use strict';

const fs = require('fs');
const path = require('path');

// These names describe the package's bin/ layout, not downloaded artifacts.
// Windows currently ships a client only. Do not imply a native server or
// arm64 Windows build exists by constructing an unverified filename.
const PLATFORMS = Object.freeze({
  'win32-x64': Object.freeze({ client: 'fabric-client-win32-x64.exe' }),
  'linux-x64': Object.freeze({ client: 'fabric-client-linux-amd64', server: 'fabric-server-linux-amd64', sentry: 'fabric-sentry-linux-amd64' }),
  'linux-arm64': Object.freeze({ client: 'fabric-client-linux-arm64', server: 'fabric-server-linux-arm64', sentry: 'fabric-sentry-linux-arm64' }),
  'darwin-x64': Object.freeze({ client: 'fabric-client-darwin-amd64', server: 'fabric-server-darwin-amd64', sentry: 'fabric-sentry-darwin-amd64' }),
  'darwin-arm64': Object.freeze({ client: 'fabric-client-darwin-arm64', server: 'fabric-server-darwin-arm64', sentry: 'fabric-sentry-darwin-arm64' }),
});

function artifacts(platform = process.platform, arch = process.arch) {
  return PLATFORMS[`${platform}-${arch}`] || null;
}

function binaryPath(role, platform = process.platform, arch = process.arch) {
  const entry = artifacts(platform, arch);
  return entry && entry[role] ? path.join(__dirname, entry[role]) : null;
}

function existingBinary(role, platform = process.platform, arch = process.arch) {
  const target = binaryPath(role, platform, arch);
  if (!target) return null;
  try {
    return fs.statSync(target).isFile() ? target : null;
  } catch (error) {
    if (error.code === 'ENOENT' || error.code === 'ENOTDIR') return null;
    throw error;
  }
}

module.exports = { PLATFORMS, artifacts, binaryPath, existingBinary };
