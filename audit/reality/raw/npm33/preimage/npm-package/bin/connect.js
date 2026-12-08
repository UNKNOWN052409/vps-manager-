#!/usr/bin/env node
// fabric-connect — shortcut: fabric connect <url> <token> [port]
const { spawn } = require('child_process');
const path = require('path');

const jsPath = path.join(__dirname, 'fabric.js');
const args = ['connect', ...process.argv.slice(2)];
const child = spawn(process.execPath, [jsPath, ...args], { stdio: 'inherit' });
child.on('exit', (code) => process.exit(code));
