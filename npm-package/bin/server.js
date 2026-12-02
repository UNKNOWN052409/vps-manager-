#!/usr/bin/env node
// Shortcut: fabric server [--port N]
const { spawn } = require('child_process');
const path = require('path');

const jsPath = path.join(__dirname, 'fabric.js');
const args = ['server', ...process.argv.slice(2)];
const child = spawn(process.execPath, [jsPath, ...args], { stdio: 'inherit' });
child.on('exit', (code) => process.exit(code));
