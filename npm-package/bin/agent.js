#!/usr/bin/env node
// Shortcut: fabric agent --name <id> --server <url>
const { spawn } = require('child_process');
const path = require('path');

const jsPath = path.join(__dirname, 'fabric.js');
const args = ['agent', ...process.argv.slice(2)];
const child = spawn(process.execPath, [jsPath, ...args], { stdio: 'inherit' });
child.on('exit', (code) => process.exit(code));
