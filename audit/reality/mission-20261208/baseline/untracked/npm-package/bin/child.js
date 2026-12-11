'use strict';

const { spawn } = require('child_process');
const os = require('os');

function runChild(binary, args, options = {}) {
  const child = spawn(binary, args, { stdio: 'inherit', ...options });
  const interrupt = () => child.kill('SIGINT');
  const terminate = () => child.kill('SIGTERM');
  const detach = () => {
    process.removeListener('SIGINT', interrupt);
    process.removeListener('SIGTERM', terminate);
  };
  process.on('SIGINT', interrupt);
  process.on('SIGTERM', terminate);
  child.once('error', error => {
    detach();
    console.error(`Failed to start ${binary}: ${error.message}`);
    process.exitCode = 1;
  });
  child.once('exit', (code, signal) => {
    detach();
    process.exitCode = Number.isInteger(code) ? code : 128 + ((os.constants.signals || {})[signal] || 1);
  });
  return child;
}

module.exports = { runChild };
